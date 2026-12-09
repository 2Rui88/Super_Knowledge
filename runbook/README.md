# Super_Knowledge 运行与链路测试

## 使用 Docker 启动并生成知识库

在项目根目录运行以下命令。Compose 启动 `api`、`worker`、`docreader`、`converter`、ParadeDB 和 Redis。API 和 worker 共用 Go 镜像，解析和转换通过内部 HTTP 服务完成。LibreOffice 和中文字体安装在 `converter` 镜像中。

```powershell
docker compose up -d --build --wait
docker compose run --rm --no-deps api seed
```

打开 [本地智能推理页面](http://127.0.0.1:8090/)，在「资料范围与连接」中填写访问令牌。默认仅映射本机地址，令牌为 `super-knowledge-local`，可以通过环境变量或本地 `.env` 的 `SK_API_TOKEN` 修改。示例语料由 `seed` 显式导入。应用、PostgreSQL 和 Redis 的宿主机端口分别可由 `SK_APP_PORT`、`SK_POSTGRES_PORT` 和 `SK_REDIS_PORT` 覆盖，容器之间使用 Compose 的服务名和容器端口。PostgreSQL 使用命名卷存储索引、原始上传文档和引用记录。

构建镜像时下载 Go 模块默认走 Go 官方代理。网络访问不了时，先在项目根目录的 `.env` 里设置 `SK_BUILD_GOPROXY`，例如 `https://goproxy.cn,direct`，再执行上面的命令。

### 从单容器版本升级

1. 停止新的上传和提问，等待旧部署处理已有任务。旧库可查询 `SELECT kind,state,count(*) FROM kb_pdf_tasks GROUP BY kind,state;`。旧部署未配置视觉服务时，待识别图片可能一直排队，切换后可重新上传对应 PDF。
2. 使用 `pg_dump` 备份现有 PostgreSQL 数据。保留原 Compose 项目名和命名卷。停止旧 `app` 后，从新版本目录执行 `docker compose up -d --build --wait --remove-orphans`。
3. 用 `docker compose ps` 检查六个服务的健康状态。可用 `docker compose logs --tail=100 api worker docreader converter` 查看启动日志。已发布的 PDF 和旧引用继续读取原记录。旧队列表留在已有数据库中供核对，新 worker 消费 `sk_jobs` 账本中的任务。

PostgreSQL 命名卷保存原始上传、索引和任务账本。Redis 命名卷保存 AOF。Compose 默认使用 Redis 的 0 号库缓存历史、1 号库投递任务。

可以用 `docker compose up -d --scale worker=2 --wait` 增加 worker 副本。各副本使用相同的身份、队列、模型和依赖设置。API 和 worker 可用同一镜像分别执行 `api`、`worker` 命令。单进程部署执行 `serve`。同一宿主机直接运行两个角色时，分别设置 `SK_ADDR` 以避免端口冲突。

### 聊天追踪接入 Langfuse

默认关闭。启用时，在 Langfuse 项目中创建 API 密钥，并在本地 Compose 的 `.env` 或 worker 的部署环境中设置以下变量。宿主机直接运行 `worker` 或 `serve` 时，使用进程环境变量。

| 变量 | 设置值 |
| --- | --- |
| `SK_LANGFUSE_ENABLED` | `true` 启用，`false` 关闭 |
| `SK_LANGFUSE_HOST` | 项目所在地区的 HTTPS 地址，例如日本区为 `https://jp.cloud.langfuse.com` |
| `SK_LANGFUSE_PUBLIC_KEY` | Langfuse 项目 Public Key |
| `SK_LANGFUSE_SECRET_KEY` | Langfuse 项目 Secret Key |

部署含追踪功能的新镜像后，修改 Compose 设置时用 `docker compose up -d --no-deps worker` 重新创建 worker。每次聊天执行生成一条 trace，可按 `run_id` 对照 PostgreSQL。模型调用与重试、搜索、读取各有自己的耗时和状态。会话标识以项目密钥做哈希，原始问答、提示词、工具参数、知识库正文和上游错误正文留在本地。

追踪记录走内存队列批量发送。Langfuse 暂停或网络异常时，聊天和 PostgreSQL 业务记录继续运行，未成功上报的追踪可能丢失。关闭开关后，新聊天停止采集 Langfuse 追踪。

## 使用宿主机运行 Go 服务

只启动 Compose 的数据库和缓存，再在宿主机运行 Go 服务。需要 Go 1.25 或更新版本。若 Docker 版应用已占用 8090，先运行 `docker compose stop api worker`。

```powershell
docker compose up -d --wait postgres redis
go run ./cmd/super-knowledge seed
go run ./cmd/super-knowledge serve
```

打开 [本地智能推理页面](http://127.0.0.1:8090/)。先问「报销上限是多少？」，再问「只看上海出差」和「那住宿呢？」。回答中的编号可以打开对应的文档标题、章节、行号和原文。

`seed` 从 [测试语料清单](../testdata/knowledge/manifest.json) 读取 6 份合成 Markdown，生成 16 块正文和 17 条索引记录。多出的一条是同一片段的生成问题索引。再次导入相同内容会复用原片段标识。文档有更新时，事务会切换当前版本，旧引用仍可定位授权范围内保存的原文。

## 导入 Excel 并检查原表引用

Compose 已启动独立的 DocReader。使用宿主机版时，先在应用使用的 Python 中安装依赖。

```powershell
python -m pip install -r docreader/requirements.txt
go run ./cmd/super-knowledge serve
```

在页面展开「导入 Excel」，选择同时启用了关键词和向量索引的知识库，以及 [订单样例工作簿](../testdata/workbooks/订单样例.xlsx)，表头行号填 1。问「O003 的金额和状态是什么」，点击引用可核对「7月」工作表第 5 行，并下载该版本的原文件。同一知识库中重新上传同名文件会更新该文档。Excel 按工作表和完整记录切块，默认字符预算沿用 `knowledge.chunk_runes`。

通过 API 导入时，使用 `PUT /api/knowledge-bases/{library}/workbooks/{document}`，提交 multipart 字段 `file` 和可选的 `header_row`。用同一文档 ID 重新上传可发布新版本。设置了 `SK_API_TOKEN` 时继续使用 Bearer 令牌。语料清单也接受 `.xlsx`、`.xls` 和可选 `header_row`。可用 `SK_DOCREADER_PYTHON` 指定 Python 可执行文件，从项目根目录以外运行时用 `SK_DOCREADER_DIR` 指向存有 `docreader/` 的目录。

## 导入 Word 并检查引用

在页面展开「导入 Word」，选择知识库并上传 `.docx` 或 `.doc`。也可通过 `PUT /api/knowledge-bases/{library}/word/{document}` 上传 multipart 字段 `file`。旧版 `.doc` 由 `converter` 调用 LibreOffice 转成 `.docx` 后解析。Compose 的 converter 镜像已安装 LibreOffice。宿主机使用子进程方式时需安装 LibreOffice，可用 `CONVERTER_SOFFICE` 指定 `soffice` 路径。

表格结论的引用可打开原表并高亮原行，图片引用可打开对应的嵌入图片。启用普通图片描述时，配置 `SK_VISION_BASE_URL`、`SK_VISION_MODEL` 和 `SK_VISION_API_KEY`，使用支持图片输入的 OpenAI 兼容模型，每张图片的描述时限由 `knowledge.word_image_timeout` 控制，默认 30 秒。视觉模型未配置时仍可导入正文和表格。

内嵌 Visio 支持 `.vsdx` 源部件和含 `VisioDocument` 流的旧版 v11 `.vsd` 对象。系统从旧版 Visio 的 ShapeSheet 公式提取有明确端点的连接及其分支文字，保留图内页号和形状 ID。支持的节点和关系都会入索引，前端点击引用后高亮对应节点。旧版图未确认的连接会被省略，详见导入报告 `word.flows[].warnings`。完全无法确认连线的旧版图会保留图的引用，原图可用时提供预览。`.vsdx` 的视觉描述沿用现有配置。

Compose 的 docreader 镜像包含 EMF/WMF 预览转 PNG 的工具。宿主机使用子进程方式时，可在 PATH 中提供 `emf2svg-conv`、`rsvg-convert` 和 `wmf2gd` 以启用旧版图的原图预览。配置 `DOCREADER_LEGACY_VISIO_TIMEOUT` 控制单份文档的旧版 Visio 解析和预览总时限，默认 15 秒，设为 0 可停用。使用 `DOCREADER_LEGACY_VISIO_MB` 调整每份文档旧版 Visio 嵌入对象的累计读取预算，默认 8 MiB。

升级部署可执行 `docker compose build api docreader` 和 `docker compose up -d --no-build --wait docreader api worker`，沿用原来的数据卷。用原文档 ID 重新上传旧文件会重跑解析，并在提取结果变化后发布新版本。`GET /api/citations/{id}?view=figure` 返回该图的结构，`GET /api/citations/{id}` 的 `citation_nodes` 列出回答引用时指明的节点。

Word 的字符预算可通过 `knowledge.word_chunk_runes`、`knowledge.word_overlap_runes` 和 `knowledge.word_index_runes` 调整。最后一项包含标题和章节前缀，部署时应按实际嵌入模型的输入限制调整。

## 解析服务与转换服务

文档解析和格式转换由两个 Python 包完成：`docreader` 读取 PDF、docx 和 xlsx，`converter` 把旧版 `.doc` 转成 docx。两者有两种运行方式，由 `services` 一节的配置决定。

| 方式 | 配置 | 适用 |
| --- | --- | --- |
| 本地子进程 | `services.docreader.url` 和 `services.converter.url` 留空 | 本地开发。每次调用临时启动 `python -m docreader` 或 `python -m converter` |
| 常驻服务 | 两个 `url` 分别指向两个服务 | Compose 部署。PDF 缓存有效时按页读取 |

- 本地方式的解释器和包目录由 `services.python`、`services.dir` 指定，也可用环境变量 `SK_DOCREADER_PYTHON`、`SK_DOCREADER_DIR` 覆盖。`services.grace` 是子进程到了时限后留给自己收尾的时间。
- 服务方式用环境变量 `SK_DOCREADER_URL`、`SK_CONVERTER_URL` 设置地址，`SK_DOCREADER_TOKEN`、`SK_CONVERTER_TOKEN` 设置共享令牌。Go 服务启动时会等到两个服务就绪并核对协议版本；版本不一致时直接拒绝启动，两个程序的镜像需要一起发布。
- 单次请求的最长等待是各自的 `timeout`，启动等待是 `ready_timeout`。`services.converter.timeout` 要长于 converter 自己的转换时限（环境变量 `CONVERTER_TIMEOUT`，默认 300 秒）。
- Compose 通过内部网络访问 `docreader:8091` 和 `converter:8092`。两个服务各有健康检查、CPU 和内存上限。可用 `SK_DOCREADER_CPUS`、`SK_DOCREADER_MEMORY`、`SK_CONVERTER_CPUS`、`SK_CONVERTER_MEMORY` 和 `SK_CONVERTER_WORKERS` 调整，默认各 2 CPU、1 GiB，converter 并发默认 2。三套镜像共用 `SK_IMAGE_TAG`，默认 `local`。
- 文件无效、超过大小限制等错误不会重试；服务连接不上、忙或转换超时按“暂时不可用”处理。

转换镜像中实测了空白基线、短文本、长文本和表格四份由 LibreOffice 生成的 Word 97 测试文件。三个非空文件转换用时 2.15–5.13 秒，单进程峰值 RSS 约 213 MiB，空白文件耗时 3.43 秒。本组夹具没有超时，保留内层 300 秒、Go 请求 6 分钟、队列任务 7 分钟的部署默认值。用独立容器把内层时限降为 0.25 秒后，实际 LibreOffice 返回可重试的 HTTP 502，进程组退出。无效文件返回不可重试的 HTTP 422。这组结果可用于复核转换链路和超时处理，生产负载的吞吐与超时仍需用实际文档复测。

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

设置 `SK_TEST_PYTHON` 指向装有解析依赖的 Python 解释器后，`internal/docreader` 和 `internal/converter` 里的真实对接测试也会运行：它们让 Go 客户端对着真实的 Python 包（子进程和常驻服务两种方式）各跑一遍。没有设置时这两组测试跳过。

### 在 Docker 里构建和测试

不在宿主机安装 Go 和 Python 也能完成构建和测试。以下命令在项目根目录执行，Go 的模块和编译缓存放在命名卷里，重复执行时不用重新下载。

```powershell
docker compose up -d --build --wait
docker run --rm -v "${PWD}:/src:ro" -w /src super-knowledge-docreader:local python -m unittest discover -t . -s servicekit/tests
docker run --rm -v "${PWD}:/src:ro" -w /src super-knowledge-docreader:local python -m unittest discover -t . -s docreader/tests
docker run --rm -v "${PWD}:/src:ro" -w /src super-knowledge-converter:local python -m unittest discover -t . -s converter/tests

@'
FROM super-knowledge-docreader:local
COPY --from=golang:1.25.5 /usr/local/go /usr/local/go
ENV PATH=/usr/local/go/bin:$PATH GOPATH=/go GOTOOLCHAIN=local
USER root
'@ | docker build -t super-knowledge-tests -

docker run --rm --network super-knowledge_default `
  -v sk-go-mod:/go/pkg/mod -v sk-go-build:/root/.cache/go-build -v "${PWD}:/src" -w /src `
  -e GOPROXY=https://goproxy.cn,direct -e SK_TEST_PYTHON=python `
  -e 'SK_TEST_DATABASE_URL=postgres://postgres:super-knowledge-local@postgres:5432/super_knowledge?sslmode=disable&pool_max_conns=20' `
  -e SK_TEST_REDIS_URL=redis://redis:6379/2 -e SK_TEST_QUEUE_REDIS_URL=redis://redis:6379/3 `
  super-knowledge-tests sh -ec 'go vet ./... && go test -count=1 ./...'
```

故障恢复用例会退出一个实际 worker 进程并等待 asynq 回收租约。测试覆盖漏投、任务所在 Redis 队列的数据丢失和 worker 崩溃。如果用 `docker compose -p` 指定项目名，Docker 网络也使用对应项目名。在 Git Bash 中先设置 `MSYS_NO_PATHCONV=1`，以保留容器挂载路径。

## 代码分层

| 位置 | 职责 |
| --- | --- |
| `cmd/super-knowledge`、`internal/bootstrap` | 解析命令并装配服务。数据库、缓存、模型和 HTTP 在启动时注入。 |
| `internal/agent` | 管理推理轮次、工具协议、上下文预算和引用校验，通过接口读取知识库和历史。 |
| `internal/kb` | 处理切块、检索编排、RRF 和 MMR。通过存储接口读写原文与索引。 |
| `internal/memory`、`internal/run` | 维护会话历史窗口、摘要规则和运行记录类型。 |
| `internal/postgres`、`internal/rediscache`、`internal/provider` | 执行 PostgreSQL 查询和事务、Redis 缓存更新以及模型 HTTP 请求。 |
| `internal/pybridge` | 两个 Python 服务的访问层：走 HTTP 或启动子进程，统一处理错误码和协议版本。不含文档相关的逻辑。 |
| `internal/docreader`、`internal/converter` | 解析和转换的 Go 客户端，把两个 Python 包的结果翻译成知识库的类型。 |
| `docreader/`、`converter/`、`servicekit/`（Python） | 解析包、转换包，以及两者共用的 HTTP 底座。同一个包既能作为常驻服务启动，也能被一次性调用。 |
| `internal/jobs` | PostgreSQL 任务账本、asynq 投递、补投、对账、执行租约和死信。 |
| `internal/ingestion`、`internal/worker` | 分别处理文档入库和对话、摘要任务。 |
| `internal/httpapp` | HTTP API、SSE 和页面。 |
| `internal/corpus`、`internal/demo` | 导入测试语料和提供本地测试模型。真实模型使用相同的调用协议。 |

## 模型与部署配置

应用设置集中在 [config/application.yaml](../config/application.yaml)，包含 HTTP、身份授权、数据库、Redis、模型、Agent 轮数、检索和记忆预算。可从项目根目录直接修改这份文件，也可通过 `-config` 或 `SK_CONFIG` 指定覆盖文件。加载顺序为内置默认、配置文件、环境变量，后者优先。

```powershell
go run ./cmd/super-knowledge serve -config ./config/application.yaml
```

访问令牌和模型 API 密钥通过环境变量注入。使用 Compose 时，可通过宿主机环境或本地 `.env` 设置下表中的模型参数。修改后运行 `docker compose up -d api worker`。Compose 中的模型环境变量为空时会覆盖 YAML 中的模型名称，此时聊天和向量使用本地测试模型，普通图片保留原图和题注。


默认运行用可重复的本地测试模型和确定性的 1024 维向量生成器。模型根据实际工具结果组装示例回答，数据库、切块、召回、补读、引用和流式接口走同一套实现。测试向量使用示例语料的同义表达和文本特征，供链路验证。

| 环境变量 | 用途 |
| --- | --- |
| `SK_CHAT_MODEL` | 使用支持工具调用和流式响应的 OpenAI 兼容聊天模型。未配置时用本地测试模型。 |
| `SK_MODEL_BASE_URL`、`SK_MODEL_API_KEY` | 聊天模型的接口地址和密钥。接口地址应包含兼容服务所需的版本前缀，例如 `/v1`。未设置时默认为百炼的兼容接口。 |
| `SK_EMBEDDING_MODEL` | 使用支持返回 1024 维向量的兼容 Embedding 模型，请求会携带 `dimensions: 1024`。百炼的千问向量模型单次最多 10 条，默认的 `knowledge.embedding_batch` 已按此设置。 |
| `SK_EMBEDDING_BASE_URL`、`SK_EMBEDDING_API_KEY` | Embedding 接口独立配置，可沿用聊天模型的地址和密钥。 |
| `SK_VISION_MODEL`、`SK_VISION_BASE_URL`、`SK_VISION_API_KEY` | 普通图片描述使用的 OpenAI 兼容视觉模型、接口地址和密钥。 |
| `SK_CONTEXT_TOKENS`、`SK_OUTPUT_TOKENS` | 按模型能力配置窗口和输出上限。默认分别为 128,000 和 4,096。 |
| `SK_DATABASE_URL`、`SK_REDIS_URL` | 直接运行 Go 服务时的 PostgreSQL 和历史缓存地址。Compose 的数据库连接池用 `SK_DATABASE_POOL_MAX_CONNS` 调整，默认每个进程 20 条。 |
| `SK_QUEUE_REDIS_URL` | asynq 的 Redis 地址。为空时 Go 使用 `SK_REDIS_URL`，Compose 默认使用 1 号库。 |
| `SK_ADMIN_TOKEN` | 队列管理接口的独立 Bearer 令牌。留空时管理接口拒绝请求。 |
| `SK_TENANT`、`SK_ACTOR`、`SK_AGENT` | 服务实例绑定的租户、调用者和 Agent。 |
| `SK_ALLOWED_LIBRARIES` | 授权知识库 ID，逗号分隔。默认 `finance,product,operations`。 |
| `SK_ADDR`、`SK_API_TOKEN` | 监听地址和访问令牌。默认只监听 `127.0.0.1:8090`，绑定非回环地址时要求令牌。 |
| `SK_DOCREADER_URL`、`SK_CONVERTER_URL` | 解析服务和转换服务的地址。留空时每次调用临时启动 Python 子进程。 |
| `SK_DOCREADER_TOKEN`、`SK_CONVERTER_TOKEN` | 两个服务的共享访问令牌。 |
| `SK_DOCREADER_PYTHON`、`SK_DOCREADER_DIR` | 本地方式使用的 Python 解释器和包目录，对应 `services.python` 和 `services.dir`。 |
| `SK_BUILD_GOPROXY` | 构建镜像时下载 Go 模块所用的代理，默认是 Go 官方代理。网络访问不了时设为可用镜像，例如 `https://goproxy.cn,direct`，然后重新执行带 `--build` 的启动命令。只在构建阶段生效。 |

更换 Embedding 模型时，给新的租户或知识库重新导入资料，使查询向量和索引向量处于同一模型空间。只替换聊天模型时，可以继续使用已导入的示例知识库。

### 使用百炼的千问模型

可填写项目根目录的 `.env`。缺少该文件时，先复制 [.env.example](../.env.example)。为需要启用的用途填写模型名、兼容接口地址和 API Key，随后执行 `docker compose up -d api worker`。模型名称留空时使用本地聊天或向量模型，视觉识别保持关闭。宿主机直接运行 Go 服务时，需将同名变量设到终端环境。现有知识库使用原绑定的向量模型，暂时只接入聊天时保持 `SK_EMBEDDING_MODEL` 为空。

| 用途 | 模型 | 说明 |
| --- | --- | --- |
| `SK_CHAT_MODEL` | `qwen4-max` | 最新旗舰。它默认开启思考，配置文件用 `models.chat.extra_body` 的 `enable_thinking: false` 关闭，避免每次请求等待过久，也避免思考内容占用输出上限。 |
| `SK_EMBEDDING_MODEL` | `qwen3.7-text-embedding` | 使用 1024 维，单次请求最多 10 条。 |
| `SK_VISION_MODEL` | `qwen3-vl-plus` | Word 图片描述，默认不思考，支持图片加 JSON 输出。 |
| PDF 视觉识别 | `SK_VISION_MODEL` | 与 Word 图片使用同一视觉模型配置。 |

三个接口地址在华北2（北京）都填 `https://dashscope.aliyuncs.com/compatible-mode/v1`，使用业务空间专属域名或其他地域时换成对应地址。`models.vision.extra_body` 作用于 Word 图片描述和 PDF 识别。

任务配置位于 `queues.tasks`。对话任务默认 180 秒，摘要任务 60 秒，文档入库 10 分钟，格式转换 7 分钟。聊天和视觉请求各 120 秒，工具调用 10 秒，Word 解析 105 秒、图片描述总预算 90 秒，Excel 解析 45 秒。

向量维度是 1024。从 384 维的旧版本升级时，服务首次启动会清空已有向量并把列改为 1024 维，关键词检索不受影响。重新执行 `seed`（Markdown 语料）或重新上传 Excel 会重新写入向量；内容和图片描述结果都没变的 Word，以及内容未变的 PDF，不会重建向量，需要导入到新的知识库或租户。

## 入库状态与队列运维

Word、Excel 和 PDF 上传保存到 PostgreSQL 后返回 HTTP 202，JSON 包含入库任务 `id` 和 `state`。使用 `GET /api/knowledge-bases/{library}/ingestions/{id}` 查询状态，提交 `POST /api/knowledge-bases/{library}/ingestions/{id}/retry` 重试，或提交 `POST /api/knowledge-bases/{library}/ingestions/{id}/cancel` 取消。页面每 1.5 秒刷新状态，显示结果摘要、错误和重试按钮。`seed` 会等待所有入库完成。

PDF 上传仍使用 `POST /api/knowledge-bases/{library}/pdfs` 和 multipart 字段 `file`，文件上限 32 MiB。原件可从 `GET /api/knowledge-bases/{library}/pdfs/{id}/original` 下载。新版本全部处理后切换索引，切换前仍可检索旧版本。部分页失败时发布成功内容，在状态中列出失败页。重试复用已完成的页面。`knowledge.pdf` 配置切块长度、重叠、向量输入长度和批量大小。上传时记录配置，已排队的任务和失败页重试沿用原设置。配置 `SK_VISION_MODEL` 和对应接口后，可以重新上传此前未识别的 PDF 来补充图片识别。

通过独立的 `SK_ADMIN_TOKEN` 调用 `GET /api/admin/queues` 可查看待处理任务、运行中任务、最久等待时间和账本汇总。用 `GET /api/admin/jobs?state=dead` 查看死信，向 `POST /api/admin/jobs/{id}/retry` 提交重试。任务 ID 可关联 worker 日志和 PostgreSQL 的 `sk_jobs`。Redis 恢复连接后，worker 会补投账本中的未完成任务。
