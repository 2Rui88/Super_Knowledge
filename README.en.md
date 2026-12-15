<h1 align="center">Super Knowledge</h1>

<p align="center">
  <a href="README.en.md"><img src="docs/badges/readme-en.svg" alt="English (current language)"></a>
  <a href="README.md"><img src="docs/badges/readme-zh-cn.svg" alt="简体中文"></a>
</p>

## Overview

Super Knowledge is a self-hosted knowledge Q&A workbench. Import Word, Excel, PDF, and Markdown documents into knowledge bases, then ask questions in plain language. The system retrieves matching passages, and an agent reads further as needed. Every claim in the answer carries a citation number that opens the original source.

The main service is written in Go, and two Python services handle document parsing and format conversion. Storage is PostgreSQL (ParadeDB, which provides both Chinese full-text search and the pgvector vector index) and Redis. Chat, embedding, and vision models connect through OpenAI-compatible APIs. Without any model keys, a built-in demo model lets you run the whole pipeline end to end.

Everything starts with Docker Compose and listens on localhost by default. Documents, indexes, and conversation records stay in your own database.

## Highlights

- **[Flowchart Q&A](#flowchart-qa)**: reads the steps, arrows, and branch conditions in Visio diagrams embedded in Word. Citations highlight the exact nodes and connections on the original diagram.
- **[Tables and body text](#ask-about-tables-and-text-in-the-same-word-document)**: ask about table conclusions and body clauses in the same Word document.
- **[Citations you can verify](#citations-you-can-verify)**: every citation number maps to a passage the system actually read in that run. Open the original text, table, or diagram to check it.
- **[Supported formats](#supported-formats)**: Word, Excel, PDF, and Markdown. Uploads are ingested in the background.
- **[Retrieval and answering](#retrieval-and-answering)**: hybrid keyword and vector recall, an agent that reads further on demand, and no invented facts when evidence is missing.
- **[Task queue](#task-queue)**: a PostgreSQL ledger with Redis delivery, with retry, cancel, dead-letter handling, and extra workers.
- **[Access control](#access-control)**: the tenant and its authorized knowledge bases decide which documents each question can reach.
- **[Try it locally](#try-it-locally)**: one Docker Compose command. The demo mode needs no model key.
- **[Configuration and models](#configuration-and-models)**: settings layered across a YAML file and environment variables, with OpenAI-compatible chat, embedding, and vision models.
- **[Deployment](#deployment)**: Docker Compose, or the Go service on your host, as a single process or in separate roles.
- **[Operations and observability](#operations-and-observability)**: ingestion status, queue and dead-letter admin endpoints, and optional Langfuse tracing for chats.
- **[Testing](#testing)**: Go unit and integration tests, plus tests for the Python services.
- **[Repository layout](#repository-layout)**: where the code lives and what each package does.

The sections below expand on each of these points.

## Flowchart Q&A

Visio diagrams embedded in Word are transcribed into a searchable structure at import time: one line of source text per node, and connections that carry direction and branch conditions. When an answer cites a flowchart, it names the nodes and connections it relies on. Open the citation and the matching nodes and arrows are highlighted on the original diagram.

Supported sources are `.vsdx` parts and legacy v11 `.vsd` objects that contain a `VisioDocument` stream. Connections in legacy diagrams are extracted from ShapeSheet formulas and keep the page number and shape ID. Unconfirmed connections are omitted; see `word.flows[].warnings` in the ingestion report.

The screenshots below show real conversations in the workbench using one engineering design document in the Word `.doc` format. The interface and source material are in Chinese. Organization names in the diagram headers are hidden.

### Process control · Find the construction branch among 56 connections

The full diagram has **53 steps and 56 connections**. Ask what happens in the construction phase, and the answer points to “Organize on-site services” (370), followed by “Provide on-site design support” (380). Open the citation to zoom in on the relevant arrow.

**Full original diagram**

![Original Visio diagram for engineering design process control, with roles and branches for design, construction, and post-commissioning.](docs/screenshots/word-workflow/process-control-original.png)

**Question and answer**

![The workbench shows the two steps after entering construction, with clickable citations.](docs/screenshots/word-workflow/process-control-conversation.png)

**Open the citation**

![The original diagram zooms in on the construction branch. A blue highlight marks the arrow from the phase decision to the step for organizing on-site services.](docs/screenshots/word-workflow/process-control-citation.png)

### Design changes · Follow the review path for a minor change

This diagram has **21 steps and 21 connections**. Standard and major changes follow a separate branch. Ask what happens after a minor change passes its check, then verify the route from “Check” (070) to “Review” (080).

**Full original diagram**

![Original Visio diagram for design changes, showing branches for minor, standard, and major changes.](docs/screenshots/word-workflow/design-change-original.png)

**Question and answer**

![The workbench explains that a minor design change goes to Check 070 and then to Review 080 if it passes.](docs/screenshots/word-workflow/design-change-conversation.png)

**Open the citation**

![The original diagram highlights the minor-change branch and its connections to the check and review steps.](docs/screenshots/word-workflow/design-change-citation.png)

### Design with provisional inputs · Check what to revise and where to record the result

This diagram has **14 steps and 14 connections**. Ask what to do when verified information differs from the original design. The answer points to revising the design or issuing revised drawings, then recording the result on the original request form.

**Full original diagram**

![Original Visio diagram for design with provisional inputs, showing what to do when verified information agrees or disagrees with the original design.](docs/screenshots/word-workflow/exception-design-original.png)

**Question and answer**

![The workbench explains what to revise when the verified information differs and which form should hold the result.](docs/screenshots/word-workflow/exception-design-conversation.png)

**Open the citation**

![A blue highlight marks the branch the answer uses when verified information differs from the original design.](docs/screenshots/word-workflow/exception-design-citation.png)

## Ask about tables and text in the same Word document

**Look up a table.** Ask how design changes are classified for a 220 kV project. The answer lists the criteria for major, standard, and minor changes. Open the cited Word table to check the column heading and values yourself.

![The workbench answers a question about 220 kV design change criteria and displays the cited Word table.](docs/screenshots/word-workflow/word-table-conversation.png)

**Find a passage.** Ask who collects general and discipline-specific source materials. The answer points to the project design lead and the respective discipline design leads, citing the “External Interfaces” section.

![The workbench identifies who collects each type of source material and cites the relevant passage.](docs/screenshots/word-workflow/word-text-conversation.png)

## Citations you can verify

A citation number only ever points to a passage that search or read returned during the current run. Click it to open the **Original source (原文出处)** panel, which shows what can be checked for that kind of source:

- **Body text**: document title, section, line numbers, and the original passage.
- **Excel**: the worksheet and row, with a download of that version's original file.
- **Word tables**: the original table with the cited rows highlighted.
- **Word images**: the embedded image.
- **Word flowcharts**: the original diagram with the nodes and connections the answer relies on highlighted.
- **PDF**: a preview of the page, or the original file to open or download.

If the model cites a passage that does not exist in the current run, or gives a substantive answer without any citation, the system asks it to fix the answer. When that still fails, the answer says the evidence is insufficient and quotes the passages that were found. Publishing a new version of a document does not break older citations: they still open the text that was saved at the time. Documents outside the authorized scope stay invisible to the citation endpoints as well.

## Supported formats

| Format | How to import | What gets indexed |
| --- | --- | --- |
| Word (`.docx`, `.doc`, up to 32 MiB) | **Import Documents (导入资料) → Word** in the workbench, or `PUT /api/knowledge-bases/{library}/word/{document}` | Headings, body text, tables, images, and embedded Visio diagrams are transcribed separately. Legacy `.doc` files are first converted to `.docx` by `converter` through LibreOffice. |
| Excel (`.xlsx`, `.xls`) | **Import Documents (导入资料) → Excel** with the header row number, or `PUT /api/knowledge-bases/{library}/workbooks/{document}` | Chunked by worksheet and complete record, so citations point to exact rows. |
| PDF (up to 32 MiB) | **Import Documents (导入资料) → PDF**, or `POST /api/knowledge-bases/{library}/pdfs` | Chunked by page. With a vision model, images inside pages are recognized too. The original file can be downloaded. |
| Markdown | The `seed` command imports a [corpus manifest](testdata/knowledge/manifest.json), which can also list Excel and Word files | Chunked by character budget, with keyword and vector indexes built per knowledge base. |

An upload returns an ingestion task ID right away. Parsing, chunking, and embedding run in the background; the workbench shows progress and lets you retry failures. Image descriptions and PDF image recognition need a vision model. Without one, body text, tables, and flowchart structure are still imported.

## Retrieval and answering

**Hybrid retrieval.** A search runs two branches by default. ParadeDB's Chinese tokenizer with BM25 handles keyword hits, and pgvector's HNSW cosine index handles vector hits. The two lists are fused by rank with RRF, hydrated with the original text, deduplicated, and then re-selected with MMR to favor passages that are relevant and not redundant. You can also request keyword-only (`keyword`) or vector-only (`semantic`) search; if the requested branch is unavailable, the other one is used.

**Agent verification.** The model works with two tools. `search_knowledge` retrieves by key terms, error codes, or product names. `read_document` reads the passages around a hit, pages through a document, reads a table in full, or fetches an entire flowchart. Tool calls are capped at 5 rounds by default (`agent.max_rounds`), with separate budgets for context and output length. When the evidence covers only part of a question, the answer gives the confirmed part first and then states what is missing.

**Follow-up questions.** Within a session, follow-ups keep the entities and conditions mentioned earlier. For example, ask about the reimbursement limit, then “只看上海出差” (“only trips to Shanghai”) and “那住宿呢？” (“what about lodging?”). Answers stream over SSE, resume after a reconnect, and can be stopped midway.

**Check retrieval on its own.** Once the database is running, you can bypass the model and look at the raw recall:

```sh
go run ./cmd/super-knowledge search -libraries finance -mode hybrid -query '境内差旅 餐费 报销上限 计算口径'
```

## Task queue

Uploads and questions both run as asynchronous jobs. A job is first written to the `sk_jobs` ledger in PostgreSQL, then delivered through asynq on Redis. Workers pick jobs up and renew their leases while running. The ledger is reconciled on a schedule, so jobs that were never delivered are re-sent once Redis is back, and jobs that keep failing move to a dead-letter state for manual retry. Chats, document ingestion, PDF page processing, vision recognition, format conversion, and summary refreshes each have their own queue and concurrency pool.

After an upload, the API returns HTTP 202 and the ingestion task `id` right away. The workbench refreshes the status every 1.5 seconds, showing the result summary and any error, with a retry button. The same operations are available through the API to query, retry, or cancel. To add worker replicas:

```sh
docker compose up -d --scale worker=2 --wait
```

## Access control

Each service instance is bound to an identity: a tenant, an actor, an agent, and a list of authorized knowledge bases (`SK_ALLOWED_LIBRARIES`, default `finance,product,operations`). Search, document reads, and citations all stay within that scope. Documents outside it are not retrieved even though they are in the database. The sample corpus includes a restricted travel draft (受限差旅草案) that sits outside the default scope, so you can watch this filter work.

The workbench and the API use a bearer access token (`SK_API_TOKEN`). The service listens on `127.0.0.1:8090` by default, and a token is required to bind to any other address. The queue admin endpoints use a separate `SK_ADMIN_TOKEN` and reject every request while it is empty.

## Try it locally

1. Start Docker and run these commands from the repository root. The second command loads the included demo data.

   ```sh
   docker compose up -d --build --wait
   docker compose run --rm --no-deps api seed
   ```

2. Open the [local workbench](http://127.0.0.1:8090/). Under **Connection Settings (连接设置)**, enter `super-knowledge-local` and click **Connect (连接)**. If you set `SK_API_TOKEN`, enter your own token.
3. The default demo mode works without a model API key. Try asking “境内差旅的报销上限是多少？” (“What is the reimbursement limit for domestic business travel?”), then click a citation number to check the source.
4. To try Visio Q&A, configure a chat model using the [deployment guide (Chinese)](runbook/README.md#模型与部署配置). Then open **Import Documents (导入资料) → Word** and upload a Word file with embedded Visio objects. You can use the included [film exhibition workflow sample](testdata/word/影像展工作流程.docx) and ask “试映未达标后，按顺序先做哪两步？” (“What are the first two steps, in order, after the test screening fails?”).

Highlighting requires an embedded Visio object and a preview that lets Super Knowledge locate the relevant shapes and arrows. A flowchart pasted as an image can still be viewed. The arrow connections come from the embedded Visio object.

## Configuration and models

Settings live in [config/application.yaml](config/application.yaml) and cover HTTP, identity and authorization, the database, Redis, models, agent rounds, retrieval, and memory budgets. They load in this order: built-in defaults, the configuration file, then environment variables, each overriding the one before. `-config` or `SK_CONFIG` points to an override file.

Models connect through OpenAI-compatible APIs. Each of the three kinds has its own base URL, model name, and key:

| Purpose | Environment variables | Notes |
| --- | --- | --- |
| Chat | `SK_CHAT_MODEL`, `SK_MODEL_BASE_URL`, `SK_MODEL_API_KEY` | Must support tool calls and streaming responses. |
| Embedding | `SK_EMBEDDING_MODEL`, `SK_EMBEDDING_BASE_URL`, `SK_EMBEDDING_API_KEY` | Must return 1024-dimensional vectors. A blank base URL or key falls back to the chat model's. |
| Vision | `SK_VISION_MODEL`, `SK_VISION_BASE_URL`, `SK_VISION_API_KEY` | Used for Word image descriptions and PDF image recognition. Optional. |

When a model name is left empty, the built-in local test model is used instead. It assembles answers from real tool results and produces vectors with a deterministic generator, while the database, chunking, recall, reads, citations, and streaming endpoints run the same code as they do with a real model. With Compose, put the variables in `.env` at the repository root (copy [.env.example](.env.example)) and run `docker compose up -d api worker`. `SK_CONTEXT_TOKENS` and `SK_OUTPUT_TOKENS` adjust the context window and output limit to the model's capacity.

After changing the embedding model, import the documents again into a new knowledge base or tenant so that query vectors and index vectors share one model space. Replacing only the chat model works with the existing knowledge bases. The full environment variable table and a sample setup with Qwen models on Bailian are in the [runbook (Chinese)](runbook/README.md#模型与部署配置).

## Deployment

**Docker Compose.** One command starts six services: `api`, `worker`, `docreader`, `converter`, ParadeDB, and Redis. The API and worker share one Go image. The two Python services provide parsing and conversion over the internal network, and LibreOffice plus Chinese fonts are packed into the `converter` image. `SK_APP_PORT`, `SK_POSTGRES_PORT`, and `SK_REDIS_PORT` change the host ports of the app, PostgreSQL, and Redis.

**Run the Go service on the host.** You need Go 1.25 or newer. Start only the database and cache from Compose, then run the Go service directly:

```sh
docker compose up -d --wait postgres redis
go run ./cmd/super-knowledge serve
```

Before importing documents, install the Python dependencies into the interpreter the app uses (`python -m pip install -r docreader/requirements.txt`). Converting legacy `.doc` files also needs LibreOffice.

**Roles and commands.** One executable covers every role:

| Command | Purpose |
| --- | --- |
| `serve` | Single process that serves the API and runs jobs. |
| `api`, `worker` | Run the roles separately. The worker can have several replicas. |
| `seed` | Imports the demo corpus from a manifest and waits for ingestion to finish. |
| `search` | Queries the knowledge base directly and prints JSON. |
| `healthcheck` | Container health check. |

On the host, `docreader` and `converter` can run as standing services or be started as a Python subprocess on each call. The PostgreSQL named volume keeps original uploads, indexes, citation records, and the job ledger. The Redis named volume keeps the AOF file.

## Operations and observability

**Ingestion status.** `GET /api/knowledge-bases/{library}/ingestions/{id}` reports ingestion progress. `retry` and `cancel` under the same path retry or cancel the task.

**Queue administration.** With `SK_ADMIN_TOKEN`, call `GET /api/admin/queues` to see pending and running jobs, the longest wait, and a ledger summary; `GET /api/admin/jobs?state=dead` to list dead letters; and `POST /api/admin/jobs/{id}/retry` to retry one job. Job IDs tie worker logs to the `sk_jobs` table in PostgreSQL.

**Chat tracing.** Super Knowledge can send traces to [Langfuse](https://langfuse.com/). This is off by default. When enabled, each chat produces one trace, and each model call, retry, search, and read has its own duration and status. Match a trace to the database by `run_id`. To enable it, set `SK_LANGFUSE_ENABLED`, `SK_LANGFUSE_HOST`, `SK_LANGFUSE_PUBLIC_KEY`, and `SK_LANGFUSE_SECRET_KEY` in the worker's environment. Questions, answers, prompts, tool arguments, and knowledge base text stay local. What gets reported is operational data such as model names, rounds, token usage, match counts, durations, and statuses. If Langfuse is down or unreachable, chats keep working.

For the steps to upgrade from the single-container version, see the [runbook (Chinese)](runbook/README.md#从单容器版本升级).

## Testing

With the database and Redis running, execute the Go tests. The integration tests import the sample corpus under a separate tenant and cover upload, parsing, recall from both branches and fallback to one, version updates, scope filtering, streaming answers, citations, follow-up questions, stopping, and recovery of the task queue from missed deliveries, lost queue data, and crashed workers.

```powershell
$env:SK_TEST_DATABASE_URL = 'postgres://postgres:super-knowledge-local@127.0.0.1:5447/super_knowledge?sslmode=disable'
$env:SK_TEST_REDIS_URL = 'redis://127.0.0.1:6397/0'
go test -count=1 -v ./...
```

When `SK_TEST_PYTHON` points to a Python interpreter with the parsing dependencies installed, the Go client tests against the real Python services run as well. `docreader`, `converter`, and `servicekit` each ship their own `unittest` suites. Without Go or Python on the host, you can still [build and test inside Docker](runbook/README.md#在-docker-里构建和测试).

## Repository layout

```text
.
├── cmd/super-knowledge/                  # Command entry point
├── config/                               # application.yaml and configuration loading
├── internal/
│   ├── bootstrap/                        # Parses commands and wires services
│   ├── agent/                            # Reasoning rounds, tool protocol, context budgets, citation checks
│   ├── kb/                               # Chunking, retrieval orchestration, RRF, and MMR
│   ├── memory/, run/                     # Conversation history window, summary rules, run records
│   ├── postgres/, rediscache/, provider/ # PostgreSQL queries, Redis cache, model HTTP requests
│   ├── pybridge/, docreader/, converter/ # Access layer and Go clients for the two Python services
│   ├── jobs/, ingestion/, worker/        # Job ledger, document ingestion, chat and summary jobs
│   ├── httpapp/                          # HTTP API, SSE, and the workbench page
│   ├── langfuse/                         # Chat tracing
│   └── corpus/, demo/                    # Sample corpus import and the local test model
├── docreader/                            # Python: parses PDF, docx, and xlsx
├── converter/                            # Python: converts legacy .doc to .docx
├── servicekit/                           # Python: shared HTTP base for both services
├── docs/                                 # Design documents
├── runbook/                              # Run and end-to-end test instructions
└── testdata/                             # Sample corpus, workbook, and Word document
```

The runbook has a table of [code layers (Chinese)](runbook/README.md#代码分层) with each package's responsibilities.
