<h1 align="center">Super Knowledge</h1>

<p align="center">
  <a href="README.en.md"><img src="docs/badges/readme-en.svg" alt="English"></a>
  <a href="README.md"><img src="docs/badges/readme-zh-cn.svg" alt="简体中文（当前语言）"></a>
</p>

## 项目简介

Super Knowledge 是一个可本地部署的知识库问答工作台。把 Word、Excel、PDF 和 Markdown 资料导入知识库后，可以直接用自然语言提问。系统先检索相关片段，再由 Agent 按需补读上下文；回答里的每个结论都带引用编号，点开就能回到原文核对。

实现上，主服务用 Go 编写，文档解析和格式转换由两个 Python 服务完成。存储使用 PostgreSQL（ParadeDB，同时提供中文全文检索和 pgvector 向量索引）和 Redis；聊天、向量、视觉三类模型通过 OpenAI 兼容接口接入，没有配置密钥时使用内置的演示模型。整套服务可以用 Docker Compose 启动，默认只监听本机地址，资料、索引和对话记录都保存在自己的数据库里。

## 功能概览

- **[流程图问答](#流程图问答)**：读取 Word 内嵌 Visio 的步骤、箭头和分支条件，引用直接高亮原图上的节点和连线。
- **[表格与正文问答](#同一份-word-的表格和正文也能问)**：同一份 Word 里的表格结论和正文条款都能问。
- **[引用回看](#引用回看)**：每个引用编号都对应本轮实际读到的资料片段，可以打开原文、原表、原图核对。
- **[多格式导入](#支持的资料格式)**：Word、Excel、PDF 和 Markdown，上传后在后台异步入库。
- **[混合检索与 Agent 查证](#检索与问答)**：关键词和向量双路召回，Agent 按需补读，证据不足时不编造。
- **[任务队列](#任务队列)**：PostgreSQL 账本加 Redis 投递，支持重试、取消、死信处理和 worker 扩容。
- **[权限与访问控制](#权限与访问控制)**：按租户和授权知识库限定每次提问能触及的资料。
- **[本地快速试用](#在本地试一试)**：Docker Compose 一条命令启动，演示模式不需要模型密钥。
- **[配置与模型](#配置与模型)**：配置文件和环境变量分层覆盖，接入 OpenAI 兼容的聊天、向量和视觉模型。
- **[部署方式](#部署方式)**：Docker Compose、宿主机直接运行，单进程或分角色。
- **[运维与可观测性](#运维与可观测性)**：入库状态、队列和死信管理接口，可选的 Langfuse 聊天追踪。
- **[测试](#测试)**：Go 单元与集成测试，Python 解析服务测试。
- **[目录结构](#目录结构)**：各目录的职责和代码分层。

下面按这些要点逐一展开。

## 流程图问答

Word 里内嵌的 Visio 图在导入时会被转写成可检索的结构：每个节点一行原文，连线带有方向和分支条件。回答引用流程图时会写明依据的节点和连线，点击引用，原图上对应的节点和箭头就会被高亮。

支持 `.vsdx` 源部件和含 `VisioDocument` 流的旧版 v11 `.vsd` 对象。旧版图的连线从 ShapeSheet 公式中提取，保留图内页号和形状 ID；没有确认的连接会被省略，详情见导入报告的 `word.flows[].warnings`。

下面的截图来自同一份工程设计 Word（.doc）文档在工作台里的真实问答。图头的单位名称已隐藏。

### 过程控制 · 从 56 条连线里找到施工分支

完整流程有 **53 个步骤、56 条连线**。问施工阶段的下一步，回答会指出先「组织实施工地服务（370）」，再到「工代服务（380）」。引用可以放大来看对应的箭头。

**完整原图**

![工程设计过程控制的完整 Visio 原图，包含多个岗位和设计、施工、投产后的分支。](docs/screenshots/word-workflow/process-control-original.png)

**实际问答**

![工作台回答施工阶段后的两个步骤，并提供可点击的引用编号。](docs/screenshots/word-workflow/process-control-conversation.png)

**打开引用**

![原图定位到施工阶段分支，蓝色标出从判断阶段走向组织实施工地服务的箭头。](docs/screenshots/word-workflow/process-control-citation.png)

### 设计更改 · 找准小型变更的校核路线

这张图有 **21 个步骤、21 条连线**。一般和重大变更在图上走另一条分支。问小型变更校核通过后去哪一步，就能核对「校核（070）→ 审核（080）」这段路线。

**完整原图**

![设计和开发更改的完整 Visio 原图，包含小型、一般和重大设计变更的分支。](docs/screenshots/word-workflow/design-change-original.png)

**实际问答**

![工作台回答小型设计变更进入校核 070，通过后进入审核 080。](docs/screenshots/word-workflow/design-change-conversation.png)

**打开引用**

![同一张 Visio 图中，小型设计变更分支的校核和审核连线已高亮。](docs/screenshots/word-workflow/design-change-citation.png)

### 例外转呈设计 · 看清要改什么、结果填在哪

这张图有 **14 个步骤、14 条连线**。当真实资料与原设计不符时，可以问需要做什么、结果填到哪里。回答指向「修改原设计／重新出图」，并说明结果填入原申请表。

**完整原图**

![例外转呈设计的完整 Visio 原图，包含真实资料与原设计相符和不符的两条路径。](docs/screenshots/word-workflow/exception-design-original.png)

**实际问答**

![工作台回答与原设计不符时的处理步骤，以及在哪张表填写结果。](docs/screenshots/word-workflow/exception-design-conversation.png)

**打开引用**

![例外转呈设计的 Visio 引用画面，蓝色高亮标出回答所依据的分支。](docs/screenshots/word-workflow/exception-design-citation.png)

## 同一份 Word 的表格和正文也能问

**查表格。** 问 220 kV 工程的设计变更分类条件，回答会按重大、一般、小型列出结果。点引用可打开对应的 Word 原表，核对列标题和数值。

![工作台回答 220 kV 工程的设计变更分类，并展示对应的 Word 表格。](docs/screenshots/word-workflow/word-table-conversation.png)

**查正文。** 问谁负责收集综合性和专业性的原始资料，回答分别给出设总和各主设人，并引用「外部接口」条款。

![工作台回答两类原始资料的收集分工，并带有正文引用。](docs/screenshots/word-workflow/word-text-conversation.png)

## 引用回看

回答里的引用编号只对应本轮检索和补读实际返回的资料片段。点击编号会打开「原文出处」面板，按资料类型显示可以核对的内容：

- **正文段落**：文档标题、章节、行号和原文片段。
- **Excel**：对应的工作表和行，可以下载该版本的原文件。
- **Word 表格**：打开原表并高亮被引用的行。
- **Word 图片**：打开对应的嵌入图片。
- **Word 流程图**：打开原图，高亮回答依据的节点和连线。
- **PDF**：预览所在页，或打开、下载原件。

模型写出的引用如果指向本轮不存在的片段，或者整段结论没有引用，系统会要求它修正；仍然无法通过时，回答改为说明依据不足，并附上已经找到的资料摘录。文档更新后会发布新版本，旧引用仍能定位到当时保存的原文。授权范围外的资料在引用接口同样不可见。

## 支持的资料格式

| 格式 | 导入方式 | 入库内容 |
| --- | --- | --- |
| Word（`.docx`、`.doc`，不超过 32 MiB） | 页面「导入资料 → Word」，或 `PUT /api/knowledge-bases/{library}/word/{document}` | 标题、正文、表格、图片和内嵌 Visio 流程图分别转写。旧版 `.doc` 先由 `converter` 调用 LibreOffice 转成 `.docx`。 |
| Excel（`.xlsx`、`.xls`） | 页面「导入资料 → Excel」并填写表头行号，或 `PUT /api/knowledge-bases/{library}/workbooks/{document}` | 按工作表和完整记录切块，引用精确到行。 |
| PDF（不超过 32 MiB） | 页面「导入资料 → PDF」，或 `POST /api/knowledge-bases/{library}/pdfs` | 按页切块，配置视觉模型后可识别页内图像。原件可下载。 |
| Markdown | `seed` 命令按[语料清单](testdata/knowledge/manifest.json)批量导入，清单里也可以放 Excel 和 Word | 按字符预算切块，按知识库设置建立关键词和向量索引。 |

上传后接口立即返回入库任务编号，解析、切块和向量化在后台完成，页面会显示入库进度，失败可以重试。图片描述和 PDF 图像识别需要配置视觉模型；未配置时，正文、表格和流程图结构仍可导入。

## 检索与问答

**混合检索。** 每次搜索默认走两路：ParadeDB 的中文分词加 BM25 负责关键词命中，pgvector 的 HNSW 余弦索引负责向量命中。两路结果用 RRF 按名次融合，回表取原文并去重后，再用 MMR 优先选取相关且重复较少的片段。也可以指定只用关键词（`keyword`）或只用向量（`semantic`），指定的一路不可用时会退到另一路。

**Agent 查证。** 模型通过两个工具查资料：`search_knowledge` 按关键术语、错误码或产品名检索，`read_document` 在命中片段的基础上补读相邻段落、按文档分页读取、按表补读，或取回整张流程图。默认最多进行 5 轮工具调用（`agent.max_rounds`），上下文和输出长度各有预算。证据只支持部分问题时，回答先给出已确认的部分，再说明缺少什么。

**多轮对话。** 同一会话里的追问会沿用前面提到的对象和条件，例如先问报销上限，再问「只看上海出差」和「那住宿呢？」。回答以 SSE 流式输出，断线后可以续接，也可以中途停止。

**单独检查检索。** 数据库启动后，可以绕过模型直接查看召回结果：

```sh
go run ./cmd/super-knowledge search -libraries finance -mode hybrid -query '境内差旅 餐费 报销上限 计算口径'
```

## 任务队列

上传和提问都作为异步任务执行。任务先写入 PostgreSQL 的 `sk_jobs` 账本，再由 asynq 投递到 Redis，worker 领取后执行并定期续租。账本定时对账，漏投的任务在 Redis 恢复连接后补投；反复失败的任务进入死信，等待人工重试。对话、文档入库、PDF 页处理、视觉识别、格式转换和摘要刷新分属不同的队列和并发池。

上传文档后接口立即返回 HTTP 202 和入库任务 `id`。页面每 1.5 秒刷新一次状态，显示结果摘要和错误，并提供重试按钮；也可以通过 API 查询、重试或取消。worker 副本可以横向增加：

```sh
docker compose up -d --scale worker=2 --wait
```

## 权限与访问控制

每个服务实例绑定一组身份：租户、调用者和 Agent，以及授权访问的知识库列表（`SK_ALLOWED_LIBRARIES`，默认 `finance,product,operations`）。搜索、补读和引用接口都只在这份授权范围内工作，范围外的资料即使已经入库也不会被检索到。演示语料里的「受限差旅草案」就放在授权范围之外，可以用它验证这层过滤。

页面和 API 使用 Bearer 访问令牌（`SK_API_TOKEN`）。服务默认只监听 `127.0.0.1:8090`，绑定非回环地址时必须设置令牌。队列管理接口使用独立的 `SK_ADMIN_TOKEN`，留空时拒绝所有管理请求。

## 在本地试一试

1. 启动 Docker，在项目根目录运行以下命令。第二条命令会导入自带的演示资料。

   ```sh
   docker compose up -d --build --wait
   docker compose run --rm --no-deps api seed
   ```

2. 打开 [本地知识工作台](http://127.0.0.1:8090/)，在左侧「连接设置」输入 `super-knowledge-local` 并点击「连接」。如果你设置了 `SK_API_TOKEN`，使用自己的令牌。
3. 默认演示模式无需模型密钥。可以先问「境内差旅的报销上限是多少？」，再点回答里的编号核对依据。
4. 要体验 Visio 流程问答，先按 [运行指南](runbook/README.md#模型与部署配置)配置问答模型，再从「导入资料 → Word」上传带内嵌 Visio 的 Word。也可以用仓库的 [影像展工作流程样例](testdata/word/影像展工作流程.docx)，试问「试映未达标后，按顺序先做哪两步？」。

原图高亮需要 Word 中的 Visio 对象和可定位的预览。若手头只有流程图图片，可以查看图片本身，箭头的连接关系则要从内嵌 Visio 对象读取。

## 配置与模型

配置集中在 [config/application.yaml](config/application.yaml)，覆盖 HTTP、身份授权、数据库、Redis、模型、Agent 轮数、检索和记忆预算。加载顺序为内置默认、配置文件、环境变量，后者优先；也可以用 `-config` 或 `SK_CONFIG` 指定覆盖文件。

模型通过 OpenAI 兼容接口接入，三类模型可以分别指定地址、模型名和密钥：

| 用途 | 环境变量 | 说明 |
| --- | --- | --- |
| 聊天 | `SK_CHAT_MODEL`、`SK_MODEL_BASE_URL`、`SK_MODEL_API_KEY` | 需要支持工具调用和流式响应。 |
| 向量 | `SK_EMBEDDING_MODEL`、`SK_EMBEDDING_BASE_URL`、`SK_EMBEDDING_API_KEY` | 需要返回 1024 维向量。地址和密钥留空时沿用聊天模型。 |
| 视觉 | `SK_VISION_MODEL`、`SK_VISION_BASE_URL`、`SK_VISION_API_KEY` | 用于 Word 图片描述和 PDF 图像识别，可选。 |

模型名称留空时使用内置的本地测试模型：回答由实际的工具结果组装，向量来自确定性的生成器，数据库、切块、召回、补读、引用和流式接口走的是同一套实现。使用 Compose 时，把变量写进项目根目录的 `.env`（可以从 [.env.example](.env.example) 复制），再执行 `docker compose up -d api worker`。`SK_CONTEXT_TOKENS` 和 `SK_OUTPUT_TOKENS` 用于按模型能力调整上下文窗口和输出上限。

更换 Embedding 模型后，需要把资料重新导入到新的知识库或租户，让查询向量和索引向量处于同一模型空间；只替换聊天模型时可以沿用已有知识库。完整的环境变量表和百炼千问模型的配置示例见[运行指南](runbook/README.md#模型与部署配置)。

## 部署方式

**Docker Compose。** 一条命令启动 `api`、`worker`、`docreader`、`converter`、ParadeDB 和 Redis 六个服务。API 和 worker 共用同一个 Go 镜像，解析和转换由两个 Python 服务通过内部网络提供，LibreOffice 和中文字体打包在 `converter` 镜像里。应用、PostgreSQL 和 Redis 的宿主机端口分别由 `SK_APP_PORT`、`SK_POSTGRES_PORT` 和 `SK_REDIS_PORT` 调整。

**宿主机运行 Go 服务。** 需要 Go 1.25 或更新版本。只启动 Compose 里的数据库和缓存，Go 服务直接在宿主机运行：

```sh
docker compose up -d --wait postgres redis
go run ./cmd/super-knowledge serve
```

导入文档前，先在应用使用的 Python 中安装依赖（`python -m pip install -r docreader/requirements.txt`）；转换旧版 `.doc` 还需要 LibreOffice。

**角色与命令。** 同一个可执行文件承担全部角色：

| 命令 | 作用 |
| --- | --- |
| `serve` | 单进程，同时提供 API 和执行任务。 |
| `api`、`worker` | 分角色运行，worker 可以启动多个副本。 |
| `seed` | 按语料清单导入演示资料，等待入库完成。 |
| `search` | 直接检索知识库，输出 JSON。 |
| `healthcheck` | 容器健康检查。 |

宿主机方式下，`docreader` 和 `converter` 可以配置为常驻服务，也可以在每次调用时临时启动 Python 子进程。PostgreSQL 命名卷保存原始上传、索引、引用记录和任务账本，Redis 命名卷保存 AOF。

## 运维与可观测性

**入库状态。** `GET /api/knowledge-bases/{library}/ingestions/{id}` 查询入库进度，同一路径下的 `retry` 和 `cancel` 用于重试和取消。

**队列管理。** 使用 `SK_ADMIN_TOKEN` 调用 `GET /api/admin/queues` 查看待处理和运行中的任务、最久等待时间与账本汇总；`GET /api/admin/jobs?state=dead` 查看死信，`POST /api/admin/jobs/{id}/retry` 重试单个任务。任务 ID 可以关联 worker 日志和 PostgreSQL 的 `sk_jobs` 表。

**聊天追踪。** 可选接入 [Langfuse](https://langfuse.com/)，默认关闭。启用后每次聊天生成一条 trace，模型调用与重试、搜索、读取各有自己的耗时和状态，可按 `run_id` 对照数据库。启用时在 worker 的环境里设置 `SK_LANGFUSE_ENABLED`、`SK_LANGFUSE_HOST`、`SK_LANGFUSE_PUBLIC_KEY` 和 `SK_LANGFUSE_SECRET_KEY`。原始问答、提示词、工具参数和知识库正文留在本地，上报的是模型名、轮次、令牌用量、命中数量、耗时和状态这类运行指标；Langfuse 暂停或网络异常时聊天照常进行。

从单容器版本升级的步骤见[运行指南](runbook/README.md#从单容器版本升级)。

## 测试

数据库和 Redis 启动后运行 Go 测试。集成测试会用独立的租户导入样例语料，覆盖上传、解析、两路召回与单路降级、版本更新、越权过滤、流式答复、引用、追问、停止，以及任务队列的漏投、队列数据丢失和 worker 崩溃恢复。

```powershell
$env:SK_TEST_DATABASE_URL = 'postgres://postgres:super-knowledge-local@127.0.0.1:5447/super_knowledge?sslmode=disable'
$env:SK_TEST_REDIS_URL = 'redis://127.0.0.1:6397/0'
go test -count=1 -v ./...
```

设置 `SK_TEST_PYTHON` 指向装有解析依赖的 Python 解释器后，Go 客户端对着真实 Python 服务的对接测试也会运行。`docreader`、`converter` 和 `servicekit` 各自带有 `unittest`。不在宿主机安装 Go 和 Python 时，可以按[运行指南](runbook/README.md#在-docker-里构建和测试)在 Docker 里构建和测试。

## 目录结构

```text
.
├── cmd/super-knowledge/                  # 命令入口
├── config/                               # application.yaml 与配置加载
├── internal/
│   ├── bootstrap/                        # 解析命令并装配服务
│   ├── agent/                            # 推理轮次、工具协议、上下文预算和引用校验
│   ├── kb/                               # 切块、检索编排、RRF 与 MMR
│   ├── memory/、run/                     # 会话历史窗口、摘要规则和运行记录
│   ├── postgres/、rediscache/、provider/ # PostgreSQL 查询、Redis 缓存和模型 HTTP 请求
│   ├── pybridge/、docreader/、converter/ # 两个 Python 服务的访问层和 Go 客户端
│   ├── jobs/、ingestion/、worker/        # 任务账本、文档入库、对话与摘要任务
│   ├── httpapp/                          # HTTP API、SSE 和页面
│   ├── langfuse/                         # 聊天追踪
│   └── corpus/、demo/                    # 测试语料导入和本地测试模型
├── docreader/                            # Python：解析 PDF、docx 和 xlsx
├── converter/                            # Python：把旧版 .doc 转成 .docx
├── servicekit/                           # Python：两个服务共用的 HTTP 底座
├── docs/                                 # 设计文档
├── runbook/                              # 运行与链路测试说明
└── testdata/                             # 演示语料、样例工作簿和 Word
```

各层职责的完整说明见运行指南的[代码分层](runbook/README.md#代码分层)。
