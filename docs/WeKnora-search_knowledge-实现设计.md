# WeKnora `search_knowledge` 实现设计

本文以 WeKnora 提交 `cbdcebabf48c5ee2d6868b370326aa8341703f62` 为基准。文中的默认数字对应仓库自带配置，以及单个普通文档知识库、PostgreSQL 后端、未启用图片向量扩召回的场景。

**默认数量是向量最多召回 150 条、关键词最多召回 150 条，单次检索服务融合并回表后最多交给工具 30 个主命中，工具默认最多返回 10 个普通片段。** 向量和关键词有各自的索引、命中条件和原始排序，两路有结果时按名次融合。最终结果是可以继续阅读和引用的文档证据。

## 1. 总体流程

### 1.1 文档入库与建索引

```mermaid
%%{init: {"flowchart": {"curve": "linear", "rankSpacing": 26}}}%%
flowchart LR
    A["切分并保存正文"] --> B["准备索引数据"]
    B --> C["写入并更新索引"]
```

系统将检索文本和向量写入 PostgreSQL 的 `embeddings` 表，索引行通过 `chunk_id` 指回原文。关键词路用 ParadeDB 的 BM25 索引，向量路用 pgvector 的 HNSW 索引。

### 1.2 在线检索与证据返回

下图采用 **Super_Knowledge 已确认的在线流程**，回表后汇总去重，再直接进入 MMR。图中数量以默认普通单库为例。第 7 节保留 WeKnora 原实现的可选重排说明。

```mermaid
%%{init: {"flowchart": {"curve": "linear", "nodeSpacing": 34, "rankSpacing": 25}}}%%
flowchart TB
    Q(["search_knowledge"]) --> S["校验权限与检索范围"]
    S --> V["向量召回 · 最多 150 条"]
    S --> K["关键词召回 · 最多 150 条"]
    V --> F["按片段合并候选"]
    K --> F
    F --> H["取回正文与出处<br/>最多 30 段"]
    H --> M["汇总去重并用 MMR 选片"]
    M --> O(["返回证据 · 默认最多 10 段"])
```

两路都有命中时，用 RRF 按名次合并。只有一路有命中时，按该路分数排序并去重。MMR 选出的片段按检索分展示，输出预算可以进一步减少返回条数。

三个对象贯穿流程：

| 对象 | 职责 |
| --- | --- |
| 正文片段 `chunk` | 保存用于展示和引用的正文、文档内位置、章节路径、来源等。 |
| 索引行 `IndexInfo` | 保存检索文本、可选向量、`source_id`、`source_type`、`chunk_id`、文档 ID、库 ID、标签和启用状态。多个索引行可以指向同一片段。 |
| 检索结果 `SearchResult` | 将命中分数、命中类型与回表后的正文、文档和出处组合起来，供重排与输出使用。 |

代码入口见 [search_knowledge 工具][tool]、[HybridSearch 服务][search]、[回表与结果组装][hydrate]。

## 2. 请求参数、检索范围与路由

Agent 工具的调用示例：

```json
{
  "query": "订单提交时出现 ERR_4012，怎么处理？",
  "mode": "hybrid",
  "knowledge_base_ids": ["kb://1"],
  "limit": 10
}
```

| 参数 | 行为 |
| --- | --- |
| `query` | 必填字符串，去掉首尾空白后不能为空。工具将这一条查询传给召回和重排。 |
| `mode` | `hybrid`、`semantic` 或 `keyword`，默认 `hybrid`。会忽略大小写与首尾空白。 |
| `knowledge_base_ids` | 可选。Agent 参数声明最多 10 个库句柄，仅用于收窄预先授权的搜索范围。 |
| `limit` | 普通结果默认上限 10，最大 30。工具对非正数使用默认值，对超大值截到 30。 |

服务端预先构造 `SearchTargets`，支持整库、指定文档和标签范围。组合搜索也要逐库校验调用方的权限。文档和标签约束在召回阶段生效。文档库的逻辑标签范围可能先解析成文档 ID，索引适配器只使用实际传下去的物理过滤字段。MCP 同名入口另外支持 `knowledge_ids`，允许限定已授权的文档。

| 请求模式 | 同时具备两类索引 | 只有向量索引 | 只有关键词索引 |
| --- | --- | --- | --- |
| `hybrid` | 启动两路 | 启动向量路 | 启动关键词路 |
| `semantic` | 启动向量路 | 启动向量路 | 降级到关键词 |
| `keyword` | 启动关键词路 | 降级到向量 | 启动关键词路 |

只启用 Wiki 或图谱索引的库会被跳过，所有库都缺少可检索片段索引时返回范围错误。FAQ 使用独立的向量索引，显式请求 `keyword` 时可降级到语义检索。对于 `hybrid`，库只有一条可用链路时仍可能报告模式为 `hybrid`，具体召回分支以实际索引和引擎能力为准。

工具按 Embedding 模型名称、接口地址和配置维度分组。有向量需求的模型组可复用一次查询向量。同组、同有效模式的无标签整库目标可合并成一次 `HybridSearch`，指定文档或标签的目标单独执行。服务内部再按绑定的检索存储和所属租户分组，每个引擎只收到它支持的检索参数。关键词和向量参数准备好后由组合检索器并发执行。

源码见 [模式选择与查询参数][routing]、[模型分组和目标并发][fanout-tool]、[搜索范围类型][targets]、[存储分组][stores]、[组合检索器][composite]、[MCP 入口][mcp]。

## 3. 文档入库与索引建立

### 3.1 创建数据库结构

默认 Compose 使用 PostgreSQL 检索驱动和带 ParadeDB 的 PostgreSQL 镜像。启用应用自动迁移时，版本化迁移 `000002_embeddings.up.sql` 为 PostgreSQL 检索创建表和索引。先启用 `pg_search` 和 `vector` 扩展，再在 `embeddings` 表上为文本列建立关键词索引、为向量列建立向量索引。关键词索引的核心定义为：

```sql
CREATE INDEX embeddings_search_idx ON embeddings
USING bm25 (id, knowledge_base_id, content, knowledge_id, chunk_id)
WITH (
    key_field = 'id',
    text_fields = '{"content":{"tokenizer":{"type":"chinese_lindera"}}}'
);
```

`content` 用于词项索引。`embedding` 保存向量，向量侧按维度匹配对应的 pgvector HNSW 余弦索引。索引结构建立后，应用写入或更新数据行，数据库负责维护两个索引。

### 3.2 写入普通文档

1. 解析文档并保存正文片段，先取得稳定的 `chunk_id`。常规文本入库以子片段或平铺片段作为主索引单元，父片段主要用于续读上下文。
2. 拼接可检索文本，顺序为「文档标题 → 可用的章节路径 → 片段正文」。文档自定义元数据按文档级别传给模型。
3. 默认双索引路径把可检索文本批量送去计算向量，将原始索引文本、向量和标识批量写入 `embeddings`。PostgreSQL 按 `(source_id, source_type)` 更新已有记录或插入新记录。关键词查询本身只读取文本索引。WeKnora 当前文档入口在启用向量或关键词时都会解析 Embedding 模型配置，组合索引器按具体引擎的检索类型决定是否执行向量计算。
4. ParadeDB 在维护索引时读取 `content`，用 `chinese_lindera` 分词并记录词项与索引行的对应关系。文档入库时建立这份对应关系，后续查询复用它。

以一条索引行为例。假设记录 ID 是 `101`，`chunk_id=A`，文本为「退款超时后，请联系客服」。如果分词结果包含「退款」和「超时」，索引关系可以简化成 `退款 → 101` 和 `超时 → 101`。记录 `101` 再指向正文片段 A。中文切分采用词典确定词边界，示例词项只用于说明映射。ParadeDB 文档给出的实际样例是 `Hello world! 你好!` 会分出 `hello`、`world`、`!`、`你好`、`!`。

生成问题可以写成普通片段的额外索引行。生成问题和正文使用不同的 `source_id`，共享原片段的 `chunk_id`。因此命中标题、章节路径或生成问题时，返回的仍是原片段正文。摘要、图片 OCR 和图片描述也可通过各自的处理流程写入可检索的片段。

源码见 [启动迁移][migration-entry]、[版本化索引定义][migration]、[文档索引构建][ingest]、[批量索引器][indexer]、[PostgreSQL 批量写入][repository-write]、[生成问题入库][questions]、[摘要片段][summary]、[图片文本入库][image-ingest]、[Lindera 分词说明](https://www.paradedb.com/docs/reference/tokenizers/available-tokenizers/lindera)。

## 4. 关键词链路

1. 把原始 `query` 和范围参数传给 PostgreSQL 关键词适配器。查询只使用关键词链路时，无需给查询文本生成向量。
2. 执行 `content ||| query`。ParadeDB 对查询文本分词，**任一词项匹配即可进入候选**。如果「退款超时」被切成「退款」「超时」，含「退款」的片段和含「超时」的片段都可能入选。这个操作符按词项匹配，完整短语或错误码是否原样出现在正文中需要另行验证。
3. 按库 ID、文档 ID、标签 ID 过滤。索引行的 `is_enabled=false` 会被排除，历史数据的 `NULL` 按启用处理。对已关闭生成问题的文档库，历史生成问题索引行也从候选中排除。
4. 用 `paradedb.score(id)` 打 BM25 分，兼容环境可以用 `pgsearch.score(id)`。数据库按分数降序取 `TopK`，返回索引行与其 `chunk_id`。BM25 会考虑词频、词项稀有程度和文本长度。
5. PostgreSQL 适配器接收 `keyword_threshold`，这条 SQL 实际使用匹配条件、排序和 `LIMIT`，没有应用最低 BM25 分数门槛。

等价的教学 SQL 如下，实际查询会添加范围和历史生成问题过滤条件。

```sql
SELECT chunk_id, knowledge_id, content, paradedb.score(id) AS score
FROM embeddings
WHERE content ||| :query
  AND (is_enabled IS NULL OR is_enabled = TRUE)
ORDER BY score DESC
LIMIT :top_k
```

`mode=keyword` 可以用来优先检索型号、错误码或术语。如果产品另有逐字或正则查找的需求，WeKnora 的 MCP `grep_chunks` 会先通过索引取候选，再对文本做正则校验。这个入口的召回范围仍由候选池决定。

源码见 [PostgreSQL 关键词 SQL][keyword-db]、[评分函数兼容][score-db]、[MCP grep 入口][grep]、[ParadeDB 任一词项匹配规则](https://www.paradedb.com/docs/reference/full-text/match)。

## 5. 向量链路

1. 用知识库配置的 Embedding 模型，把查询文本编码成浮点向量。向量必须与索引采用兼容的模型空间和维度。工具已预计算的向量一路传给服务，服务在需要时也能生成查询向量。
2. PostgreSQL 向量适配器按维度、库、文档、标签以及启用状态进行过滤，按 pgvector 余弦距离 `<=>` 查找近邻。将距离转为相似度 `score = 1 - distance`，再按 `vector_threshold` 过滤。
3. 向量 SQL 一般会先取一批较大的近邻候选，再完成阈值过滤和最终 `LIMIT`。当前 PostgreSQL 内部近邻数使用 `max(TopK, min(200, max(100, 2 × TopK)))`。普通单库的 `TopK=150` 时，内部先取最多 200 条，过滤后交给融合的不超过 150 条。较大的 `TopK` 仍由外层 `max` 保证，200 因此是内部扩召回公式的一部分。
4. FAQ 向量走独立索引。文档库开启生成问题时，可通过问题索引行召回其对应正文。向量搜索如未达到阈值，可以正常返回零个命中。

源码见 [查询向量生成][embedding]、[检索路由][search-params]、[PostgreSQL 向量查询][vector-db]。

## 6. Top K 与阈值

### 6.1 一次调用里的四层数量

| 阶段 | 普通单库默认 | 作用 |
| --- | ---: | --- |
| `MatchCount` | 30 | 由 `conversation.embedding_top_k` 算出，用作单次 `HybridSearch` 的主命中上限。 |
| 每条链路的索引 `TopK` | 向量 150，关键词 150 | 每个普通检索配置从底层取候选的数量。索引行可能重复指向同一个 `chunk_id`。 |
| 融合后回表 | 最多 30 个主命中 | 单次 `HybridSearch` 从融合后的顺序中选片段，并回表取正文。有失效记录时可能更少。 |
| 工具输出 `limit` | 默认最多 10，允许最高 30 | 汇总各目标后，经过可选重排、MMR、去重、裁剪和输出预算得到最终普通结果。 |

工具和服务层的计算顺序：

```text
limit = 请求未给或非正数 ? 10 : min(请求值, 30)
configuredTopK = conversation.embedding_top_k，缺失或非正数时取 30
MatchCount = max(configuredTopK, limit)
服务层将 MatchCount 正规化到最大 500，直接调用服务且未给正数时回退到 50
每路 TopK = min(500, max(MatchCount × 5, 50) × 本次 HybridSearch 的知识库数)
```

普通默认单库得到 `150 / 150 → 30 → 10`。两个整库目标被合并成一次服务调用时，每路初始上限为 300，合并后的这一次调用仍最多回 30 个主命中。如果拆成两次独立服务调用，每次各有自己的召回与 30 条上限，工具层再汇总。多存储时，各组接收这次服务调用算出的基础深度，并按自己拥有的库检索，因此 500 限制的是单个召回请求的深度参数。文档与 FAQ 拆索引、图片扩召回等会形成额外请求或改变某路的深度。

### 6.2 默认阈值与其他配置

| 配置或参数 | 当前默认 | 解读 |
| --- | ---: | --- |
| `conversation.embedding_top_k` | 30 | 进入工具逻辑的主命中基准值，服务随后扩大底层召回。 |
| `conversation.vector_threshold` | 0.2 | 仓库 YAML 值。工具遇到零值时回退到 0.6。 |
| `conversation.keyword_threshold` | 0.3 | 仓库 YAML 值。工具遇到零值时回退到 0.5，默认 PostgreSQL 关键词 SQL 未应用它。 |
| `conversation.rerank_threshold` | 0.3 | 仓库 YAML 值。工具在缺失或非正数时回退到 0.2。 |
| `rrf_k`、向量权重、关键词权重 | 60、0.7、0.3 | 来自租户检索配置或代码默认值。60 是平滑常数。 |
| 重排模型候选上限 | 200 | 多目标汇总去重后，至多选 200 个高召回分候选送给模型。 |
| MMR 的 `lambda` | 0.7 | 在相关性与内容重复度之间取舍。 |

某些明确限定文档或标签的目标可以标记 `DisableRecallThresholds`，让召回阶段使用 0 阈值，维持小范围内的候选覆盖。普通 `search_knowledge` 的最终输出数使用工具参数 `limit`。仓库配置里的 `rerank_top_k` 属于其他检索流程的配置，工具在调用重排时有各自的候选上限和最终筛选步骤。

源码见 [仓库配置][config]、[工具候选和阈值][routing]、[扩大召回上限][recall-limit]、[限定范围的阈值覆盖][targets]、[RRF 参数][rrf-config]、[重排上限和阈值回退][rerank]。

## 7. 融合、去重、重排与输出

### 7.1 检索服务做 RRF 或单路去重

每份召回榜单保留独立的顺序。在多存储场景，同一类型可能有多份榜单，片段在该链路中的名次取其在任一榜单的最好名次。位置从 1 开始。

- **两路都命中时**，使用加权倒数排名融合 RRF。每个 `chunk_id` 只输出一次。某路缺席时该路贡献为 0。
- **只有向量命中时**，按 `chunk_id` 保留最高向量分，并按分数排序。
- **只有关键词命中时**，先按需把每份列表的无上界分数除以该列表最高分，再按 `chunk_id` 保留最高分，最后排序。

```text
raw = 向量权重 / (k + 向量名次) + 关键词权重 / (k + 关键词名次)
normalized = raw / ((向量权重 + 关键词权重) / (k + 1))
```

例如片段 A 在向量榜第 2、关键词榜第 3，默认融合分约为 0.979。片段 B 只有向量榜第 1，默认融合分为 0.700。片段 C 只有关键词榜第 1，默认融合分为 0.300。按融合分选择主命中后，批量取回文档和片段，排除取消解析的文档、禁用或索引同步中或失败的片段。工具设置 `SkipContextEnrichment`，周围片段可以按需通过阅读工具获取。

### 7.2 工具层继续筛选

1. 汇总各个服务调用的候选。按召回分从高到低遍历，以片段 ID、文本片段的文档内位置和内容签名去重。图片向量和描述存在单独的去重处理。
2. 有重排模型时，用查询和候选正文评分，普通文档的重排文本可包含标题。重排阶段先用模型分筛选，再计算 `clamp(0.6 × 模型分 + 0.3 × 召回分 + 0.1 × 来源权重, 0, 1)`，普通知识库来源权重为 1。
3. 显式 `mode=keyword` 时，重排按模型分排序所需的分数仍会参与综合分，但该阶段的相关性门槛设为负无穷。混合和语义模式使用相关性门槛。全部低于门槛时，若门槛高于 0.3，则将它降到 `max(原门槛 × 0.7, 0.3)` 再筛一次。仍无候选时，默认在最高模型分达到 0.15 时保留第一条。显式限定范围且启用了阈值覆盖时，最高有效模型评分可作为兜底结果。模型调用失败则退回召回候选。
4. 用 MMR 选出相关且内容少重复的一组。每轮最大化 `0.7 × 当前分数 - 0.3 × 与已选片段的最大词项 Jaccard 相似度`。选完再去重并按现有分数降序展示。MMR 决定入选集合，展示排序使用片段分数。
5. 对普通结果应用 `limit`，再按工具输出预算减去尾部候选。输出正文、命中摘要、文档标题、知识库和文档或片段 ID、分数、命中类型和来源。命中摘要从正文提取。标题、章节路径或生成问题触发的召回，可能在正文摘要里看不到搜索词。Agent 可用 `chunk://N` 继续读取上下文。

Agent 入口可注入重排模型。当前 MCP 同名工具调用共享的检索实现，构造时传入空重排模型，仍执行召回、融合、去重和 MMR。工具返回的 `score` 会随流程变化，可能是单路召回分、RRF 分或重排综合分。新项目可以额外保存原始召回分、名次和重排分，便于对照实现。

源码见 [单路去重与 RRF][fusion]、[回表过滤][hydrate]、[工具后处理][postprocess]、[重排选项][tool-rerank]、[重排计算][rerank]、[MMR][mmr]、[Agent 注册][agent]、[MCP 入口][mcp]。

## 8. 异常、降级与可选能力

| 场景 | 当前处理 |
| --- | --- |
| 请求模式缺少对应索引 | 显式单路模式可以用该库的另一个可用索引，并在结果记录模式降级。 |
| 混合模式的查询向量预计算失败 | 对应混合目标转为关键词并记录原因，实际只能走语义的目标记作失败。 |
| 某个检索器失败，同一存储组返回了其他检索器的结果 | 保留已有结果，在这一层记录警告。 |
| 一个存储组报错且未返回结果 | 当前多存储服务调用按失败处理。工具仍可保留其他独立检索目标的成功结果。 |
| 工具层部分目标失败 | 返回可用结果并报告 `partial_failures`。 |
| 工具层所有尝试均失败 | 返回明确的失败，调用方可以据此判断本次没有完成检索。 |
| 检索成功但没有命中 | 返回成功的空结果。检索召回了候选但重排阶段全部淘汰时，工具另行报告。 |

多存储实现使用受限并发，默认最多同时 4 个存储组、每组默认 30 秒。不同引擎混合时可按适配器规范化向量分，关键词融合继续依赖榜单名次。诊断建议记录实际使用的模式、存储和检索器、每路初始 Top K、原始命中数、去重数、融合前后数量、重排淘汰数和最终返回数。

可按项目数据类型接入以下能力：

- **FAQ**。走独立向量索引。主库是 FAQ、唯一片段数不足、初始某份向量榜单已取满且还有扩展空间时，可迭代增加检索深度，最大到 500。FAQ 候选还会应用配置的否定问题规则。
- **图片证据**。启用图片向量且 Embedding 模型支持图片时，文档向量召回的池扩大为 `min(500, K + floor(K / 2))`，图片阈值为 `min(文本向量阈值, 0.2)`。随后分别按图片和文本的门槛过滤。关键词分支会丢弃图片向量行上的重复命中，独立的 OCR 或描述文本片段可以照常参与匹配。部分图片证据可以在普通结果上限之外保留。
- **其他检索后端**。共用检索接口，按后端能力路由。SQLite 的关键词实现使用 FTS5 和 BM25，中文文本以重叠双字切分。本文前面的词典分词、SQL 和阈值执行细节对应默认 PostgreSQL 适配器。

源码见 [存储并发和失败处理][store-fanout]、[工具执行与状态][tool-execution]、[FAQ 后处理][faq]、[图片召回][image]、[SQLite 关键词实现][sqlite]。

## 9. 移植到另一个项目

### 最小接口

```text
resolveAuthorizedTargets(caller, requestedScope) → SearchTargets
indexDocument(document, chunks, indexingStrategy) → persistedIndexRows
retrieveVector(queryVector, filters, recallTopK, vectorThreshold) → rankedHits
retrieveKeyword(queryText, filters, recallTopK, keywordThreshold) → rankedHits
hydrateByChunkId(rankedHits, matchCount) → passagesWithSources
searchKnowledge(request) → passages, modeFallbacks, partialFailures
```

每条召回记录应携带 `chunk_id`、所属文档与知识库、召回类型和原始分。先保存片段再写索引，索引更新和删除按稳定的来源标识定位。两条检索链路使用相同的授权范围。召回层返回候选列表，服务层负责融合与回表，工具层负责跨目标筛选和最终输出。这样可以在保留入库和搜索契约的情况下替换某个数据库适配器。

### 主流程伪代码

```text
targets = resolveAuthorizedTargets(caller, request.scope)
plan = buildSearchPlan(targets, request.mode, request.query)
for each compatible batch in plan, concurrently:
    calculate or reuse the query vector when needed
    run supported vector and keyword retrievers within the same scope
    fused = fuseOrDeduplicate(vectorLists, keywordLists)
    candidates = hydrateByChunkId(fused, batch.matchCount)
collect candidates and record failures or mode fallbacks
if all attempted searches failed: return failure
candidates = deduplicate(candidates)
if a rerank model is configured: candidates = rerank(candidates, request.mode)
selected = selectMMR(candidates, limit)
return formatWithinBudget(sortByScore(deduplicate(selected)), diagnostics)
```

建议保留每条结果的 `chunk_id`、`knowledge_id`、`knowledge_base_id`、`knowledge_title`、`content`、`match_snippet`、`match_type` 和 `score`。WeKnora 的普通向量和关键词命中类型分别为 0 和 1。同一个片段命中双路时，RRF 默认保留向量记录的元数据，因此最终的单个 `match_type` 字段表示保留下来的记录类型。请求级字段可携带 `requested_mode`、`mode_fallbacks`、`partial_failures` 和 `rerank_rejected`。参考 [结果字段][output] 和 [RRF 合并记录][fusion]。

### 验收样例

| 样例 | 预期 |
| --- | --- |
| 普通双索引单库，仓库默认配置 | 向量和关键词请求各使用 150，服务最多回 30，工具默认最多回 10。 |
| 两个整库目标合并成一次服务调用 | 向量和关键词基础深度各为 300，单次融合回表最多 30。 |
| 文档正文只有同义表述，词项与查询无交集 | 关键词路无命中，向量路有机会召回。向量有结果时按单路处理。 |
| 固定中文查询与索引文本 | 在真实 PostgreSQL/ParadeDB 环境中确认词典分词、`|||` 任一词项匹配及 BM25 排序。 |
| 同一 `chunk_id` 被正文行和生成问题行命中 | 召回可出现两条索引行，服务最终只返回一个正文片段。 |
| 同一片段同时在向量第 2、关键词第 3 | 默认 RRF 分约为 0.979，且融合后只出现一次。 |
| 纯关键词模式的错误码命中模型分很低 | 命中不会因工具的重排相关性门槛被丢弃，仍参与排序和 MMR。 |
| Embedding 请求失败，混合目标的关键词可用 | 关键词链路继续，输出记录降级原因。 |
| 搜索范围外文档含有关键词 | 范围检查或召回过滤排除该文档。 |
| 无权限、检索失败、无命中、重排全部淘汰 | 调用方能通过错误或结果状态区分这些情况。 |

[tool]: https://github.com/Tencent/WeKnora/blob/cbdcebabf48c5ee2d6868b370326aa8341703f62/internal/agent/tools/search_knowledge.go
[search]: https://github.com/Tencent/WeKnora/blob/cbdcebabf48c5ee2d6868b370326aa8341703f62/internal/application/service/knowledgebase_search.go#L183
[hydrate]: https://github.com/Tencent/WeKnora/blob/cbdcebabf48c5ee2d6868b370326aa8341703f62/internal/application/service/knowledgebase_search_results.go
[routing]: https://github.com/Tencent/WeKnora/blob/cbdcebabf48c5ee2d6868b370326aa8341703f62/internal/agent/tools/search_knowledge.go#L483
[fanout-tool]: https://github.com/Tencent/WeKnora/blob/cbdcebabf48c5ee2d6868b370326aa8341703f62/internal/agent/tools/search_knowledge.go#L577
[targets]: https://github.com/Tencent/WeKnora/blob/cbdcebabf48c5ee2d6868b370326aa8341703f62/internal/types/search.go#L24
[stores]: https://github.com/Tencent/WeKnora/blob/cbdcebabf48c5ee2d6868b370326aa8341703f62/internal/application/service/knowledgebase_search_storegroup.go#L101
[composite]: https://github.com/Tencent/WeKnora/blob/cbdcebabf48c5ee2d6868b370326aa8341703f62/internal/application/service/retriever/composite.go#L40
[mcp]: https://github.com/Tencent/WeKnora/blob/cbdcebabf48c5ee2d6868b370326aa8341703f62/internal/mcpserver/tools_retrieve.go#L155
[migration-entry]: https://github.com/Tencent/WeKnora/blob/cbdcebabf48c5ee2d6868b370326aa8341703f62/internal/container/container.go#L1118
[migration]: https://github.com/Tencent/WeKnora/blob/cbdcebabf48c5ee2d6868b370326aa8341703f62/migrations/versioned/000002_embeddings.up.sql#L15
[ingest]: https://github.com/Tencent/WeKnora/blob/cbdcebabf48c5ee2d6868b370326aa8341703f62/internal/application/service/knowledge_process.go#L719
[indexer]: https://github.com/Tencent/WeKnora/blob/cbdcebabf48c5ee2d6868b370326aa8341703f62/internal/application/service/retriever/keywords_vector_hybrid_indexer.go#L88
[repository-write]: https://github.com/Tencent/WeKnora/blob/cbdcebabf48c5ee2d6868b370326aa8341703f62/internal/application/repository/retriever/postgres/repository.go#L127
[questions]: https://github.com/Tencent/WeKnora/blob/cbdcebabf48c5ee2d6868b370326aa8341703f62/internal/application/service/knowledge_process.go#L2555
[summary]: https://github.com/Tencent/WeKnora/blob/cbdcebabf48c5ee2d6868b370326aa8341703f62/internal/application/service/knowledge_process.go#L1779
[image-ingest]: https://github.com/Tencent/WeKnora/blob/cbdcebabf48c5ee2d6868b370326aa8341703f62/internal/application/service/image_multimodal.go#L771
[keyword-db]: https://github.com/Tencent/WeKnora/blob/cbdcebabf48c5ee2d6868b370326aa8341703f62/internal/application/repository/retriever/postgres/repository.go#L241
[score-db]: https://github.com/Tencent/WeKnora/blob/cbdcebabf48c5ee2d6868b370326aa8341703f62/internal/application/repository/retriever/postgres/repository.go#L46
[grep]: https://github.com/Tencent/WeKnora/blob/cbdcebabf48c5ee2d6868b370326aa8341703f62/internal/mcpserver/tools_retrieve.go#L216
[embedding]: https://github.com/Tencent/WeKnora/blob/cbdcebabf48c5ee2d6868b370326aa8341703f62/internal/application/service/knowledgebase_search.go#L27
[search-params]: https://github.com/Tencent/WeKnora/blob/cbdcebabf48c5ee2d6868b370326aa8341703f62/internal/application/service/knowledgebase_search.go#L469
[vector-db]: https://github.com/Tencent/WeKnora/blob/cbdcebabf48c5ee2d6868b370326aa8341703f62/internal/application/repository/retriever/postgres/repository.go#L348
[config]: https://github.com/Tencent/WeKnora/blob/cbdcebabf48c5ee2d6868b370326aa8341703f62/config/config.yaml#L9
[recall-limit]: https://github.com/Tencent/WeKnora/blob/cbdcebabf48c5ee2d6868b370326aa8341703f62/internal/application/service/knowledgebase_search.go#L266
[rrf-config]: https://github.com/Tencent/WeKnora/blob/cbdcebabf48c5ee2d6868b370326aa8341703f62/internal/types/retrieval_config.go#L92
[rerank]: https://github.com/Tencent/WeKnora/blob/cbdcebabf48c5ee2d6868b370326aa8341703f62/internal/reranking/rerank.go
[fusion]: https://github.com/Tencent/WeKnora/blob/cbdcebabf48c5ee2d6868b370326aa8341703f62/internal/application/service/knowledgebase_search_fusion.go
[postprocess]: https://github.com/Tencent/WeKnora/blob/cbdcebabf48c5ee2d6868b370326aa8341703f62/internal/agent/tools/search_knowledge.go#L271
[tool-rerank]: https://github.com/Tencent/WeKnora/blob/cbdcebabf48c5ee2d6868b370326aa8341703f62/internal/agent/tools/search_knowledge.go#L822
[mmr]: https://github.com/Tencent/WeKnora/blob/cbdcebabf48c5ee2d6868b370326aa8341703f62/internal/reranking/mmr.go
[agent]: https://github.com/Tencent/WeKnora/blob/cbdcebabf48c5ee2d6868b370326aa8341703f62/internal/application/service/agent_service.go#L1484
[store-fanout]: https://github.com/Tencent/WeKnora/blob/cbdcebabf48c5ee2d6868b370326aa8341703f62/internal/application/service/knowledgebase_search_fanout.go
[tool-execution]: https://github.com/Tencent/WeKnora/blob/cbdcebabf48c5ee2d6868b370326aa8341703f62/internal/agent/tools/search_knowledge.go#L255
[faq]: https://github.com/Tencent/WeKnora/blob/cbdcebabf48c5ee2d6868b370326aa8341703f62/internal/application/service/knowledgebase_search_faq.go
[image]: https://github.com/Tencent/WeKnora/blob/cbdcebabf48c5ee2d6868b370326aa8341703f62/internal/application/service/knowledgebase_search_image.go
[sqlite]: https://github.com/Tencent/WeKnora/blob/cbdcebabf48c5ee2d6868b370326aa8341703f62/internal/application/repository/retriever/sqlite/repository.go#L561
[output]: https://github.com/Tencent/WeKnora/blob/cbdcebabf48c5ee2d6868b370326aa8341703f62/internal/agent/tools/search_knowledge.go#L1111
