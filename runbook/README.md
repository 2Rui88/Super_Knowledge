# Super_Knowledge 运行与链路测试

## 使用 Docker 启动并生成知识库

在项目根目录运行以下命令。Compose 会构建应用镜像，并启动 ParadeDB 和 Redis。应用镜像包含 Go 服务、Python DocReader、LibreOffice 和中文字体。

```powershell
docker compose up -d --build --wait
docker compose run --rm app seed
```

打开 [本地智能推理页面](http://127.0.0.1:8090/)，在「资料范围与连接」中填写访问令牌。默认仅映射本机地址，令牌为 `super-knowledge-local`，可以通过环境变量或本地 `.env` 的 `SK_API_TOKEN` 修改。示例语料由 `seed` 显式导入。应用、PostgreSQL 和 Redis 的宿主机端口分别可由 `SK_APP_PORT`、`SK_POSTGRES_PORT` 和 `SK_REDIS_PORT` 覆盖，容器之间使用 Compose 的服务名和容器端口。PostgreSQL 使用命名卷存储索引、原始上传文档和引用记录。

## 使用宿主机运行 Go 服务

只启动 Compose 的数据库和缓存，再在宿主机运行 Go 服务。需要 Go 1.25 或更新版本。若 Docker 版应用已占用 8090，先运行 `docker compose stop app`。

```powershell
docker compose up -d --wait postgres redis
go run ./cmd/super-knowledge seed
go run ./cmd/super-knowledge serve
```

打开 [本地智能推理页面](http://127.0.0.1:8090/)。先问「报销上限是多少？」，再问「只看上海出差」和「那住宿呢？」。回答中的编号可以打开对应的文档标题、章节、行号和原文。

`seed` 从 [测试语料清单](../testdata/knowledge/manifest.json) 读取 6 份合成 Markdown，生成 16 块正文和 17 条索引记录。多出的一条是同一片段的生成问题索引。再次导入相同内容会复用原片段标识。文档有更新时，事务会切换当前版本，旧引用仍可定位授权范围内保存的原文。

## 导入 Excel 并检查原表引用

Docker 版应用自带 DocReader。使用宿主机版时，先在应用使用的 Python 中安装依赖。

```powershell
python -m pip install -r docreader/requirements.txt
go run ./cmd/super-knowledge serve
```

在页面展开「导入 Excel」，选择同时启用了关键词和向量索引的知识库，以及 [订单样例工作簿](../testdata/workbooks/订单样例.xlsx)，表头行号填 1。问「O003 的金额和状态是什么」，点击引用可核对「7月」工作表第 5 行，并下载该版本的原文件。同一知识库中重新上传同名文件会更新该文档。Excel 按工作表和完整记录切块，默认字符预算沿用 `knowledge.chunk_runes`。

通过 API 导入时，使用 `PUT /api/knowledge-bases/{library}/workbooks/{document}`，提交 multipart 字段 `file` 和可选的 `header_row`。用同一文档 ID 重新上传可发布新版本。设置了 `SK_API_TOKEN` 时继续使用 Bearer 令牌。语料清单也接受 `.xlsx`、`.xls` 和可选 `header_row`。可用 `SK_DOCREADER_PYTHON` 指定 Python 可执行文件，从项目根目录以外运行时用 `SK_DOCREADER_DIR` 指向存有 `docreader/` 的目录。

## 导入 Word 并检查引用

在页面展开「导入 Word」，选择知识库并上传 `.docx` 或 `.doc`。也可通过 `PUT /api/knowledge-bases/{library}/word/{document}` 上传 multipart 字段 `file`。Docker 版应用已配置 LibreOffice。宿主机解析旧版 `.doc` 时，可用 `SK_DOCREADER_SOFFICE` 指定 `soffice` 的路径。

表格结论的引用可打开原表并高亮原行，图片引用可打开对应的嵌入图片。启用普通图片描述时，配置 `SK_VISION_BASE_URL`、`SK_VISION_MODEL` 和 `SK_VISION_API_KEY`，使用支持图片输入的 OpenAI 兼容模型。视觉模型未配置时仍可导入正文和表格。Visio 结构从可读的 `.vsdx` 源部件解析，结果包含在导入报告中。接入流程图存储时，应用可实现 `kb.FlowSink`。

Word 的字符预算可通过 `knowledge.word_chunk_runes`、`knowledge.word_overlap_runes` 和 `knowledge.word_index_runes` 调整。最后一项包含标题和章节前缀，部署时应按实际嵌入模型的输入限制调整。

## 单独检查检索工具

```powershell
go run ./cmd/super-knowledge search -libraries finance -mode hybrid -query '境内差旅 餐费 报销上限 计算口径'
go run ./cmd/super-knowledge search -libraries finance -mode semantic -query '伙食费用封顶'
go run ./cmd/super-knowledge search -libraries product -mode keyword -query 'ERR_4012'
```

混合模式用 ParadeDB 的中文分词和 BM25 取关键词命中，用 pgvector 的 HNSW 余弦索引取向量命中。两路命中以 RRF 按名次融合，回表获取原文后去重，再用 MMR 优先选取相关且重复较少的片段。`branches` 字段记录每路命中数量和候选深度。授权范围外的受限草案虽然已入库，默认用户的搜索、补读和引用接口都受范围限制。

## 运行自动化链路测试

```powershell
$env:SK_TEST_DATABASE_URL = 'postgres://postgres:super-knowledge-local@127.0.0.1:5447/super_knowledge?sslmode=disable'
$env:SK_TEST_REDIS_URL = 'redis://127.0.0.1:6397/0'
go test -count=1 -v ./...
```

集成测试用独立租户导入样例语料。Excel 测试使用 220 字符预算，验证上传、Python 解析、3 个单层块、关键词和向量召回、原表引用及重新发布。Markdown 测试覆盖检索两路召回、单路降级、版本更新、越权过滤、HTTP 流式答复、事件续接、引用、同会话追问、停止及 Redis 回源和滚动摘要。报销用例检查三次模型请求的消息数为 **2、4、6**，两条引用指向相邻的金额和适用条件原文。

## 代码分层

| 位置 | 职责 |
| --- | --- |
| `cmd/super-knowledge`、`internal/bootstrap` | 解析命令并装配服务。数据库、缓存、模型和 HTTP 在启动时注入。 |
| `internal/agent` | 管理推理轮次、工具协议、上下文预算和引用校验，通过接口读取知识库和历史。 |
| `internal/kb` | 处理切块、检索编排、RRF 和 MMR。通过存储接口读写原文与索引。 |
| `internal/memory`、`internal/run` | 维护会话历史窗口、摘要规则和运行记录类型。 |
| `internal/postgres`、`internal/rediscache`、`internal/provider` | 执行 PostgreSQL 查询和事务、Redis 缓存更新以及模型 HTTP 请求。 |
| `internal/worker`、`internal/httpapp` | 调度运行和摘要任务，提供 HTTP、SSE 和页面。各自通过接口调用用例。 |
| `internal/corpus`、`internal/demo` | 导入测试语料和提供本地测试模型。真实模型使用相同的调用协议。 |

## 模型与部署配置

应用设置集中在 [config/application.yaml](../config/application.yaml)，包含 HTTP、身份授权、数据库、Redis、模型、Agent 轮数、检索和记忆预算。可从项目根目录直接修改这份文件，也可通过 `-config` 或 `SK_CONFIG` 指定覆盖文件。加载顺序为内置默认、配置文件、环境变量，后者优先。

```powershell
go run ./cmd/super-knowledge serve -config ./config/application.yaml
```

访问令牌和模型 API 密钥通过环境变量注入。使用 Compose 时，可通过宿主机环境或本地 `.env` 设置下表中的模型参数。修改环境变量后运行 `docker compose up -d app`，让容器读取更新后的配置。模型名称为空时使用本地测试聊天与向量模型，普通图片保留原图和题注。


默认运行用可重复的本地测试模型和确定性的 384 维向量生成器。模型根据实际工具结果组装示例回答，数据库、切块、召回、补读、引用和流式接口走同一套实现。测试向量使用示例语料的同义表达和文本特征，供链路验证。

| 环境变量 | 用途 |
| --- | --- |
| `SK_CHAT_MODEL` | 使用支持工具调用和流式响应的 OpenAI 兼容聊天模型。未配置时用本地测试模型。 |
| `SK_MODEL_BASE_URL`、`SK_MODEL_API_KEY` | 聊天模型的接口地址和密钥。接口地址应包含兼容服务所需的版本前缀，例如 `/v1`。 |
| `SK_EMBEDDING_MODEL` | 使用支持返回 384 维向量的兼容 Embedding 模型。 |
| `SK_EMBEDDING_BASE_URL`、`SK_EMBEDDING_API_KEY` | Embedding 接口独立配置，可沿用聊天模型的地址和密钥。 |
| `SK_VISION_MODEL`、`SK_VISION_BASE_URL`、`SK_VISION_API_KEY` | 普通图片描述使用的 OpenAI 兼容视觉模型、接口地址和密钥。 |
| `SK_CONTEXT_TOKENS`、`SK_OUTPUT_TOKENS` | 按模型能力配置窗口和输出上限。默认分别为 128,000 和 4,096。 |
| `SK_DATABASE_URL`、`SK_REDIS_URL` | 覆盖 Compose 提供的本地连接地址。 |
| `SK_TENANT`、`SK_ACTOR`、`SK_AGENT` | 服务实例绑定的租户、调用者和 Agent。 |
| `SK_ALLOWED_LIBRARIES` | 授权知识库 ID，逗号分隔。默认 `finance,product,operations`。 |
| `SK_ADDR`、`SK_API_TOKEN` | 监听地址和访问令牌。默认只监听 `127.0.0.1:8090`，绑定非回环地址时要求令牌。 |

更换 Embedding 模型时，给新的租户或知识库重新导入资料，使查询向量和索引向量处于同一模型空间。只替换聊天模型时，可以继续使用已导入的示例知识库。

## PDF 导入

在首页「导入 PDF」选择目标知识库和文件，或向 `POST /api/knowledge-bases/{library}/pdfs` 提交 multipart 字段 `file`。返回的 `document` 用于查询 `GET /api/knowledge-bases/{library}/pdfs/{document}` 和下载同路径下的 `/original`。每份文件上限 32 MiB，支持未加密 PDF。

固定解析器 `page-layout` 按页处理文字、表格和图片。正文目标块长 512 字符、重叠 80 字符。原件、图片和后台任务保存在 PostgreSQL 中。状态包含待解析页、待视觉识别图片、已完成任务、失败任务和已索引片段数。重新上传相同内容可以重试失败任务，同一知识库内相同文件名的新内容作为新版本发布。

PDF 视觉识别固定请求 `qwen4-max`。配置兼容 Chat Completions 的 `SK_VISION_BASE_URL` 及其所需的 `SK_VISION_API_KEY` 后重启服务，待识别任务会继续处理。留空服务地址时仅进行本地 PDF 解析，原件与待识别页面会保留。`SK_VISION_MODEL` 用于既有图片描述功能，PDF 请求使用固定模型名。
