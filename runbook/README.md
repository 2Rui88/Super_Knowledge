# Super_Knowledge 运行与链路测试

## 使用 Docker 启动并生成知识库

在项目根目录运行以下命令。Compose 会构建应用镜像，并启动 ParadeDB 和 Redis。应用镜像包含 Go 服务、Python 解析包 `docreader`、转换包 `converter`、LibreOffice 和中文字体。

```powershell
docker compose up -d --build --wait
docker compose run --rm app seed
```

打开 [本地智能推理页面](http://127.0.0.1:8090/)，在「资料范围与连接」中填写访问令牌。默认仅映射本机地址，令牌为 `super-knowledge-local`，可以通过环境变量或本地 `.env` 的 `SK_API_TOKEN` 修改。示例语料由 `seed` 显式导入。应用、PostgreSQL 和 Redis 的宿主机端口分别可由 `SK_APP_PORT`、`SK_POSTGRES_PORT` 和 `SK_REDIS_PORT` 覆盖，容器之间使用 Compose 的服务名和容器端口。PostgreSQL 使用命名卷存储索引、原始上传文档和引用记录。

构建镜像时下载 Go 模块默认走 Go 官方代理。网络访问不了时，先在项目根目录的 `.env` 里设置 `SK_BUILD_GOPROXY`，例如 `https://goproxy.cn,direct`，再执行上面的命令。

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

在页面展开「导入 Word」，选择知识库并上传 `.docx` 或 `.doc`。也可通过 `PUT /api/knowledge-bases/{library}/word/{document}` 上传 multipart 字段 `file`。旧版 `.doc` 由 `converter` 调用 LibreOffice 转成 `.docx` 后解析：Docker 版应用自带 LibreOffice；宿主机需要自行安装，`soffice` 不在 PATH 上时用环境变量 `CONVERTER_SOFFICE` 指定它的路径。

表格结论的引用可打开原表并高亮原行，图片引用可打开对应的嵌入图片。启用普通图片描述时，配置 `SK_VISION_BASE_URL`、`SK_VISION_MODEL` 和 `SK_VISION_API_KEY`，使用支持图片输入的 OpenAI 兼容模型，每张图片的描述时限由 `knowledge.word_image_timeout` 控制，默认 30 秒。视觉模型未配置时仍可导入正文和表格。

内嵌 Visio 图从可读的 `.vsdx` 源部件解析，节点、边和泳道转写成逐行文本并入索引，可以按步骤名、条件文字和泳道名检索，不需要任何模型。个别连接线或分支的问题不影响整张图，记在导入报告 `word.flows` 各流程的 `warnings` 里。解析失败的图改用视觉模型描述预览图，未配置视觉模型时只保留图题，两种情况都在导入报告的 `word.warnings` 中说明。升级前导入的含 Visio 图的文档不会自动补上这些文本，重新上传同一文件会发布新版本。`GET /api/citations/{id}?view=figure` 返回整张图的结构，`GET /api/citations/{id}` 的 `citation_nodes` 列出回答引用时指明的节点，两项供引用回看使用。接入流程图存储时，应用可实现 `kb.FlowSink`。

Word 的字符预算可通过 `knowledge.word_chunk_runes`、`knowledge.word_overlap_runes` 和 `knowledge.word_index_runes` 调整。最后一项包含标题和章节前缀，部署时应按实际嵌入模型的输入限制调整。

## 解析服务与转换服务

文档解析和格式转换由两个 Python 包完成：`docreader` 读取 PDF、docx 和 xlsx，`converter` 把旧版 `.doc` 转成 docx。两者有两种运行方式，由 `services` 一节的配置决定。

| 方式 | 配置 | 适用 |
| --- | --- | --- |
| 本地子进程 | `services.docreader.url` 和 `services.converter.url` 留空 | 本地开发，以及当前的应用镜像。每次调用临时启动 `python -m docreader` 或 `python -m converter` |
| 常驻服务 | 两个 `url` 分别指向两个服务 | 生产部署。文件只上传一次，之后按页读取 |

- 本地方式的解释器和包目录由 `services.python`、`services.dir` 指定，也可用环境变量 `SK_DOCREADER_PYTHON`、`SK_DOCREADER_DIR` 覆盖。`services.grace` 是子进程到了时限后留给自己收尾的时间。
- 服务方式用环境变量 `SK_DOCREADER_URL`、`SK_CONVERTER_URL` 设置地址，`SK_DOCREADER_TOKEN`、`SK_CONVERTER_TOKEN` 设置共享令牌。Go 服务启动时会等到两个服务就绪并核对协议版本；版本不一致时直接拒绝启动，两个程序的镜像需要一起发布。
- 单次请求的最长等待是各自的 `timeout`，启动等待是 `ready_timeout`。`services.converter.timeout` 要长于 converter 自己的转换时限（环境变量 `CONVERTER_TIMEOUT`，默认 300 秒）。
- 常驻服务目前需要在镜像外单独启动：`python -m docreader.server`（默认端口 8091）和 `python -m converter.server`（默认端口 8092），各自监听 `GET /healthz` 和 `GET /info`。Compose 还没有把它们拆成独立的服务，见[任务队列重构交接说明](../docs/任务队列重构交接说明.md)。
- 文件无效、超过大小限制等错误不会重试；服务连接不上、忙或转换超时按“暂时不可用”处理。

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
# 构建应用镜像。访问不了 Go 官方代理时，用构建参数换成可用的代理。
docker build --build-arg GOPROXY=https://goproxy.cn,direct -t super-knowledge-app:local .

# Python 单元测试：借用应用镜像里的依赖，测试代码从仓库挂载进去。
docker run --rm --entrypoint python -v "${PWD}:/src" -w /src super-knowledge-app:local -m unittest discover -t . -s servicekit/tests
docker run --rm --entrypoint python -v "${PWD}:/src" -w /src super-knowledge-app:local -m unittest discover -t . -s docreader/tests
docker run --rm --entrypoint python -v "${PWD}:/src" -w /src super-knowledge-app:local -m unittest discover -t . -s converter/tests

# Go 单元测试。需要数据库和 Redis 的集成测试在没有设置地址时跳过。
docker run --rm -v sk-go-mod:/go/pkg/mod -v sk-go-build:/root/.cache/go-build -v "${PWD}:/src" -w /src -e GOPROXY=https://goproxy.cn,direct golang:1.25.5 go test ./...
```

在 Git Bash 里执行时先设置 `MSYS_NO_PATHCONV=1`，否则 Git Bash 会改写挂载参数里的路径。集成测试也可以接到 Compose 的网络上跑，此时数据库地址写 `postgres:5432`、Redis 地址写 `redis:6379`，容器同时需要 Go 和 Python，做法见[任务队列重构交接说明](../docs/任务队列重构交接说明.md)。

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
| `internal/worker`、`internal/httpapp` | 调度运行和摘要任务，提供 HTTP、SSE 和页面。各自通过接口调用用例。 |
| `internal/corpus`、`internal/demo` | 导入测试语料和提供本地测试模型。真实模型使用相同的调用协议。 |

## 模型与部署配置

应用设置集中在 [config/application.yaml](../config/application.yaml)，包含 HTTP、身份授权、数据库、Redis、模型、Agent 轮数、检索和记忆预算。可从项目根目录直接修改这份文件，也可通过 `-config` 或 `SK_CONFIG` 指定覆盖文件。加载顺序为内置默认、配置文件、环境变量，后者优先。

```powershell
go run ./cmd/super-knowledge serve -config ./config/application.yaml
```

访问令牌和模型 API 密钥通过环境变量注入。使用 Compose 时，可通过宿主机环境或本地 `.env` 设置下表中的模型参数。修改环境变量后运行 `docker compose up -d app`，让容器读取更新后的配置。模型名称也只能用环境变量设置：Compose 容器里这些变量恒存在，空值会覆盖配置文件中的 `models.*.name`。模型名称为空时使用本地测试聊天与向量模型，普通图片保留原图和题注。


默认运行用可重复的本地测试模型和确定性的 1024 维向量生成器。模型根据实际工具结果组装示例回答，数据库、切块、召回、补读、引用和流式接口走同一套实现。测试向量使用示例语料的同义表达和文本特征，供链路验证。

| 环境变量 | 用途 |
| --- | --- |
| `SK_CHAT_MODEL` | 使用支持工具调用和流式响应的 OpenAI 兼容聊天模型。未配置时用本地测试模型。 |
| `SK_MODEL_BASE_URL`、`SK_MODEL_API_KEY` | 聊天模型的接口地址和密钥。接口地址应包含兼容服务所需的版本前缀，例如 `/v1`。未设置时默认为百炼的兼容接口。 |
| `SK_EMBEDDING_MODEL` | 使用支持返回 1024 维向量的兼容 Embedding 模型，请求会携带 `dimensions: 1024`。百炼的千问向量模型单次最多 10 条，默认的 `knowledge.embedding_batch` 已按此设置。 |
| `SK_EMBEDDING_BASE_URL`、`SK_EMBEDDING_API_KEY` | Embedding 接口独立配置，可沿用聊天模型的地址和密钥。 |
| `SK_VISION_MODEL`、`SK_VISION_BASE_URL`、`SK_VISION_API_KEY` | 普通图片描述使用的 OpenAI 兼容视觉模型、接口地址和密钥。 |
| `SK_CONTEXT_TOKENS`、`SK_OUTPUT_TOKENS` | 按模型能力配置窗口和输出上限。默认分别为 128,000 和 4,096。 |
| `SK_DATABASE_URL`、`SK_REDIS_URL` | 覆盖 Compose 提供的本地连接地址。 |
| `SK_TENANT`、`SK_ACTOR`、`SK_AGENT` | 服务实例绑定的租户、调用者和 Agent。 |
| `SK_ALLOWED_LIBRARIES` | 授权知识库 ID，逗号分隔。默认 `finance,product,operations`。 |
| `SK_ADDR`、`SK_API_TOKEN` | 监听地址和访问令牌。默认只监听 `127.0.0.1:8090`，绑定非回环地址时要求令牌。 |
| `SK_DOCREADER_URL`、`SK_CONVERTER_URL` | 解析服务和转换服务的地址。留空时每次调用临时启动 Python 子进程。 |
| `SK_DOCREADER_TOKEN`、`SK_CONVERTER_TOKEN` | 两个服务的共享访问令牌。 |
| `SK_DOCREADER_PYTHON`、`SK_DOCREADER_DIR` | 本地方式使用的 Python 解释器和包目录，对应 `services.python` 和 `services.dir`。 |
| `SK_BUILD_GOPROXY` | 构建镜像时下载 Go 模块所用的代理，默认是 Go 官方代理。网络访问不了时设为可用镜像，例如 `https://goproxy.cn,direct`，然后重新执行带 `--build` 的启动命令。只在构建阶段生效。 |

更换 Embedding 模型时，给新的租户或知识库重新导入资料，使查询向量和索引向量处于同一模型空间。只替换聊天模型时，可以继续使用已导入的示例知识库。

### 使用百炼的千问模型

把 [.env.example](../.env.example) 复制为项目根目录的 `.env`，填入百炼 API Key。Compose 会自动读取 `.env`；在宿主机直接运行 Go 服务时，需要把同名变量设置到终端环境。三个用途共用同一个 Key 和接口地址。

| 用途 | 模型 | 说明 |
| --- | --- | --- |
| `SK_CHAT_MODEL` | `qwen4-max` | 最新旗舰。它默认开启思考，配置文件用 `models.chat.extra_body` 的 `enable_thinking: false` 关闭，避免每次请求等待过久，也避免思考内容占用输出上限。 |
| `SK_EMBEDDING_MODEL` | `qwen3.7-text-embedding` | 使用 1024 维，单次请求最多 10 条。 |
| `SK_VISION_MODEL` | `qwen3-vl-plus` | Word 图片描述，默认不思考，支持图片加 JSON 输出。 |
| PDF 视觉识别 | `qwen4-max` | 模型名在代码中固定，随 `SK_VISION_BASE_URL` 一起启用。 |

三个接口地址在华北2（北京）都填 `https://dashscope.aliyuncs.com/compatible-mode/v1`，使用业务空间专属域名或其他地域时换成对应地址。`models.vision.extra_body` 作用于 Word 图片描述和 PDF 识别。

超时默认值按真实模型的延迟设置：单次运行 `worker.run_timeout` 为 180 秒，聊天和视觉请求各 120 秒，摘要 60 秒，工具调用 10 秒。解析一份 Word 文档 `knowledge.word_parse_timeout` 为 105 秒，全部图片描述另有 90 秒总预算（`knowledge.word_image_budget`）；解析一份 Excel 为 45 秒（`knowledge.excel_parse_timeout`）。

向量维度是 1024。从 384 维的旧版本升级时，服务首次启动会清空已有向量并把列改为 1024 维，关键词检索不受影响。重新执行 `seed`（Markdown 语料）或重新上传 Excel 会重新写入向量；内容和图片描述结果都没变的 Word，以及内容未变的 PDF，不会重建向量，需要导入到新的知识库或租户。

## PDF 导入

在首页「导入 PDF」选择目标知识库和文件，或向 `POST /api/knowledge-bases/{library}/pdfs` 提交 multipart 字段 `file`。返回的 `document` 用于查询 `GET /api/knowledge-bases/{library}/pdfs/{document}` 和下载同路径下的 `/original`。每份文件上限 32 MiB，支持未加密 PDF。

固定解析器 `page-layout` 按页处理文字、表格和图片。正文目标块长 512 字符、重叠 80 字符。原件、图片和后台任务保存在 PostgreSQL 中。状态包含待解析页、待视觉识别图片、已完成任务、失败任务和已索引片段数。重新上传相同内容可以重试失败任务，同一知识库内相同文件名的新内容作为新版本发布。

PDF 视觉识别固定请求 `qwen4-max`。配置兼容 Chat Completions 的 `SK_VISION_BASE_URL` 及其所需的 `SK_VISION_API_KEY` 后重启服务，待识别任务会继续处理。留空服务地址时仅进行本地 PDF 解析，原件与待识别页面会保留。`SK_VISION_MODEL` 用于既有图片描述功能，PDF 请求使用固定模型名。每页请求受 `models.vision.timeout` 限制，默认 120 秒；`models.vision.extra_body` 同样作用于这些请求。
