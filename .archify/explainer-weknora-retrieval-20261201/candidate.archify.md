# Super_Knowledge 知识库检索方案 {#knowledge-search}

关键词和向量并行召回。系统按两张榜单的名次合并，取回原文和出处，再直接用 MMR 选出相关且少重复的证据。

@answer scope="Super_Knowledge 首版 · PostgreSQL · 普通文本知识库"
@meta locale=zh-CN
@source tool title="WeKnora 检索工具与输出" url=https://github.com/Tencent/WeKnora/blob/cbdcebabf48c5ee2d6868b370326aa8341703f62/internal/agent/tools/search_knowledge.go
@source ingest title="WeKnora 文档索引构建" url=https://github.com/Tencent/WeKnora/blob/cbdcebabf48c5ee2d6868b370326aa8341703f62/internal/application/service/knowledge_process.go#L719
@source keyword title="ParadeDB 词项匹配规则" url=https://www.paradedb.com/docs/reference/full-text/match
@source vector title="WeKnora PostgreSQL 向量与关键词查询" url=https://github.com/Tencent/WeKnora/blob/cbdcebabf48c5ee2d6868b370326aa8341703f62/internal/application/repository/retriever/postgres/repository.go
@source fusion title="WeKnora 名次融合" url=https://github.com/Tencent/WeKnora/blob/cbdcebabf48c5ee2d6868b370326aa8341703f62/internal/application/service/knowledgebase_search_fusion.go#L157
@source defaults title="WeKnora 默认配置" url=https://github.com/Tencent/WeKnora/blob/cbdcebabf48c5ee2d6868b370326aa8341703f62/config/config.yaml#L9
@source topk title="WeKnora 召回深度计算" url=https://github.com/Tencent/WeKnora/blob/cbdcebabf48c5ee2d6868b370326aa8341703f62/internal/application/service/knowledgebase_search.go#L266
@source mmr title="WeKnora MMR 选片段" url=https://github.com/Tencent/WeKnora/blob/cbdcebabf48c5ee2d6868b370326aa8341703f62/internal/reranking/mmr.go

## 文档上传时准备什么？ {#indexing}

系统先切分文档，为每个正文片段保存稳定的编号 `chunk_id`、原文和位置。然后用标题、章节路径和正文拼出可检索文本，为它建词项索引和向量索引。[](source:ingest)

一个片段可以有多个检索入口。例如额外索引一条生成的问题。用户命中这条问题时，系统沿同一个片段编号返回文档里的原文。[](source:ingest)

## 一个问题怎么走完两条路？ {#query-flow}

假设用户问「提交订单时出现 ERR_4012，怎么处理？」。

@workflow id=retrieval-flow title="从查询到可引用证据"
| role security | 范围校验 |
| role database | 候选召回 |
| role backend | 证据筛选 |
| scope | 校验检索范围 | security | source:tool |
| keyword-path | 关键词召回 | database | source:keyword |
| vector-path | 向量召回 | database | source:vector |
| combine | 按名次合并 | backend | source:fusion |
| hydrate | 取回原文与出处 | backend | source:tool |
| select | MMR 选片 | backend | source:mmr |
| output | 返回证据 | backend | source:tool |
| scope > keyword-path | |
| scope > vector-path | |
| keyword-path > combine | |
| vector-path > combine | |
| combine > hydrate | |
| hydrate > select | |
| select > output | |

@steps id=query-stages
| stage-scope | 校验检索范围 | 两路都只能查授权的库、文档或标签。用户指定的范围可以进一步缩小搜索。 | retrieval-flow | scope |
| stage-keyword | 关键词召回 | 查询分词后，有任一词项匹配就能进入候选，再用 BM25 排序。错误码能否逐字匹配要用样本文档验证。 | retrieval-flow | keyword-path |
| stage-vector | 向量召回 | 用兼容的模型把查询变成向量。即使原文只写「下单失败后重新登录」，它也有机会因意思相近入选。 | retrieval-flow | vector-path |
| stage-combine | 按名次合并 | 两路都有命中时用 RRF。每个片段在各榜取最好名次，缺席的那路贡献为零。同一片段只保留一次。 | retrieval-flow | combine |
| stage-hydrate | 取回原文与出处 | 按片段编号取回正文和文档信息，并排除禁用或无效的片段。 | retrieval-flow | hydrate |
| stage-select | MMR 选片 | 回表后汇总、去重。MMR 读入现有检索分和片段的词项，挑选相关且少重复的片段。 | retrieval-flow | select |
| stage-output | 返回证据 | 按现有检索分降序展示入选片段，附正文、标题和出处。输出预算不足时裁掉尾部结果。 | retrieval-flow | output |

两路都有结果时，MMR 使用 RRF 融合分。只有一路有结果时，使用单路召回分。第一轮挑检索分最高的一段，后续每轮按 `0.7 × 检索分 − 0.3 × 与已选片段的最大词项重合度` 选一段。重合度用 Jaccard 相似度计算。[](source:mmr)

检索请求只在向量路需要查询 Embedding。回表后的选片使用检索分和词项计算。

## 150、30 和 10 各限制什么？ {#counts}

| 阶段 | 普通单库默认 | 限制对象 |
| --- | --- | --- |
| 双路召回 | 向量最多 150，关键词最多 150 | 每路的索引候选行。多行可以指向同一段正文。[](source:topk) |
| RRF 合并 | 最多 300 | 按片段编号去重后合并两张榜单。两路完全不重复时才可能到 300。[](source:fusion) |
| 取回原文和出处 | 最多 30 | 一次服务调用返回的主命中片段，由 `MatchCount` 控制。[](source:defaults) |
| MMR 选片 | 默认最多 10，最高 30 | 按请求 `limit` 从已回表的片段中选取。[](source:tool) |
| 返回证据 | 默认最多 10，最高 30 | 按入选片段的检索分排序，再应用输出预算。[](source:tool) |

默认单库每路候选数由 `30 × 5 = 150` 得出。两个兼容的整库目标合并成一次调用时，每路默认是 `150 × 2 = 300`，这次服务仍最多返回 30 个主命中。[](source:topk)

## 双路都找到同一段时怎么排名？ {#fusion-example}

RRF 让同一片段从两张榜单分别得分。默认向量权重 0.7，关键词权重 0.3，名次从 1 起算。[](source:fusion)

| 片段 | 召回名次 | 融合分 |
| --- | --- | --- |
| A | 向量第 2、关键词第 3 | 约 0.979 |
| B | 向量第 1 | 0.700 |
| C | 关键词第 1 | 0.300 |

A 的分数是 `(0.7 ÷ 62 + 0.3 ÷ 63) ÷ (1 ÷ 61)`。这个数字表示榜单上的相对位置。只有一条路命中时，系统沿用单路分数处理并去重。[](source:fusion)

## Super_Knowledge 接入时怎么验收？ {#adoption}

首版覆盖普通文档从切片、建索引到返回出处的流程。FAQ、图片和多存储按项目数据需求接入。

- [ ] 同一片段的正文索引和生成问题索引同时命中时，只返回一份原文。
- [ ] 普通单库默认每路最多召回 150 条，最多回表 30 段，MMR 最多选 10 段。
- [ ] 回表后直接选片，检索请求只在向量路触发 Embedding 模型调用。
- [ ] 用高分近重复片段验证 MMR 会优先补入相关的新内容，最终按原有检索分展示。
- [ ] 用中文和错误码样本检验实际分词与匹配。
- [ ] 目标库外的文档即使有同样的关键词，也不会被召回。
- [ ] 混合模式下向量生成失败时，关键词继续运行并报告降级。
- [ ] 调用方能区分正常无命中、部分失败和全部失败。
