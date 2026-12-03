# doc / docx 文档解析：设计实现方案

> **用途**：在 Super_Knowledge 里落地 Word 文档（`.doc`、`.docx`）的解析、切块、入库、检索与引用。
>
> **来源**：合并《docx表格处理方案》与《Word 内嵌 Visio 图处理方案》两份方案，补上两份方案都没有覆盖的**普通正文文本**的处理，并把它们接到项目现有的 Python DocReader、Go 切块、入库、检索和引用链路上。
>
> **约定**：文中用【沿用】【调整】【新增】标注每条规则的来历。【沿用】表示与原方案一致；【调整】表示改动了原方案的做法，并给出原因；【新增】表示原方案没有的内容。

**验证情况**（截至成稿）

| 内容 | 状态 |
|---|---|
| 表格规则（沿用原方案） | 原参考实现 `table_ref.py` 的 11 个验收用例，在 python-docx 1.2.0、Python 3.12 下重跑通过 |
| 正文处理与单元装配（本文新增） | 参考实现 `word_ref.py` 的 10 个验收用例在同一环境通过。测试用 python-docx 生成真实 docx，覆盖合并单元格、修订、隐藏文字、目录、列表编号、嵌入对象 |
| Go 侧切块 `splitWord` | 本机没有 Go 工具链，**没有编译运行**。合并规则用等价的 Python 脚本推演过，文中列出的期望输出由推演得出，落地时以 Go 测试为准 |
| `.doc → .docx` 转换 | 本机没有 LibreOffice，**没有运行**。命令和判定条件是通用写法 |
| Visio 图解析 | 只核实了库的事实（发行版本、导入名、接口），**没有用真实 `.vsdx` 文件跑过** |

**给实施对话的说明**

- 第 3–11 节是必须遵守的规则，每条规则都标了对应的函数名。
- 第 14 节是验收标准，实现完成后逐条核对。
- 附录 A、B 是 Python 参考实现，附录 C、D 是它们的验收用例。A 和 D 原样取自《docx表格处理方案》；B 和 C 是本文新增并跑通的。
- Go 侧的代码（第 7.8、9 节）是示意代码，按现有 `internal/kb` 的写法给出，没有编译过。
- 第 16 节列出了需要在真实语料上校准的参数，第 17 节列出了本期不做的事。

## 0. 概要

**目标**：把一份 Word 文档变成若干"单独拿出来也能看懂"的检索块（chunk），同时记录每个块在原文中的位置，供回答时引用和回看；文档里嵌入的 Visio 流程图另行解析成结构化 JSON，交给流程图方案入库。

**整体流程**

```
.doc ──► 转成 .docx（第 3 节，LibreOffice）
          │
.docx ───┤
          ▼
   Python DocReader：按文档顺序遍历，产出"单元"（第 4–6 节）
     段落、列表项、题注            → 文本单元
     表格（表头判定、补全合并、分类、线性化） → 表格单元
     图、嵌入的 Visio 对象        → 登记（不产单元）
          │
          ▼
   Go：按字符预算把单元合并成 chunk（第 7 节）
          │
          ├─► kb_chunks + 索引（向量 + BM25 + 精确词）
          ├─► 原文件按版本保存，供引用回看与下载（第 9、10 节）
          └─► Visio → JSON → 校验 → 交给流程图方案（第 11 节）
```

**分工**：Python 只负责"读懂文件"，产出按文档顺序排列的最小索引单位（单元）；合并成 chunk、分配序号和 ID、建立索引都在 Go 侧完成。这和项目现有的 Excel 链路一致：Python 出记录，Go 按预算切块。

**四条设计原则**

- 每一块单独拿出来都能看懂：句子里有这一行是谁、每个值的含义、单位、所属章节。【沿用】
- 不丢信息：合并单元格、单位、已填写的表单内容都带上。【沿用，并把"不丢信息"扩展到正文和表单】
- 不造错信息：空格子跳过，不硬编；拿不准的类型标 `unknown`。【沿用】
- 原文里的位置要能找回来：每个 chunk 记录块序号、表号和行号。【新增】

**已确定的决策**

| 事项 | 决定 |
|---|---|
| 文件格式 | `.doc` 先用 LibreOffice 转成 `.docx`，之后与原生 docx 走同一套流程；按文件头判断格式，不看扩展名 |
| 解析方式 | 直接解析 docx 的 XML，用 python-docx；不走 docx → PDF → OCR 的路线 |
| 最小索引单位 | 单元（unit）：一个段落是一个文本单元；表格的整表、一行、摘要、表单文本段各是一个表格单元 |
| 切块在哪一层做 | Go 侧，沿用 `knowledge.chunk_runes` 预算 |
| 向量化的对象 | chunk 的 `标题 + 章节前缀 + 正文`，与 Markdown 文档的索引文本组成方式相同 |
| 表格行的形态 | 行句子自带列名和单位（"华东：省份 江苏，销售额 100 万元"），不靠表头也能读懂 |
| 大表 | 摘要一个块，数据逐行成单元后在 Go 侧按预算合并 |
| 精确词 | 正文里字母数字混排的记号（型号、错误码）进 `exact_terms`，沿用 Excel 的精确匹配通道 |
| Visio 图 | 按 `w:object` 在正文中的位置定位；`.vsdx` 解析成与流程图方案同构的 JSON；其余形态走回退 |
| 表级摘要 | 模板拼接，不调用模型；只用于检索 |

**本期不处理**（详见第 17 节）：被拆成多张的同一张表、图片形式的表格和流程图、图表数据、页眉页脚、脚注、文本框、公式、证据点击定位到原文页面。

## 1. 项目现状与接入点

实现前先了解现有链路。下表是 Word 接入要碰到的位置。

| 位置 | 现状 | 本次要做的 |
|---|---|---|
| `docreader/__main__.py` | 按扩展名分发；stdin 读文件字节，stdout 写 JSON | 增加 `.docx` 的三个模式（单元、表结构、Visio）和 `convert` 命令（第 8 节） |
| `docreader/parsers/excel.py` | 工作簿 → 记录数组 | 不动。新增 `parsers/word.py`、`parsers/word_table.py`、`parsers/visio.py` |
| `docreader/requirements.txt` | openpyxl、xlrd、defusedxml | 增加 `python-docx`；Visio 解析按需增加 `vsdxkit`（第 11.3 节） |
| `internal/docreader/reader.go` | 启动 Python，传入字节，取回 JSON；退出码 1 映射为无效工作簿 | 增加转换、Word 解析、表结构、Visio 四个调用，补全退出码映射 |
| `internal/kb/types.go`、`workbook.go` | `Document` 只有 `Markdown` 和 `Workbook` 两种来源 | 增加 `Document.Word`、`WordFile`、`IsWord`、大小上限 |
| `internal/kb/ingest.go` | Markdown 走 `splitMarkdown`，Excel 走 `splitExcel` | 增加 Word 分支：解析、版本号、`splitWord`、保存原文件 |
| `internal/kb/chunk.go` | `splitMarkdown`、`splitExcel` | 增加 `splitWord`、`wordPrefix`、`wordExactTerms`，抽出共用的 `cutLong` |
| `internal/db/schema.sql` | `kb_chunks` 有 `sheet`、`source_rows` 两列服务 Excel | `kb_chunks` 增加 `meta jsonb`；新增 `kb_word_files` |
| `internal/postgres/*` | 读写 chunk、工作簿 | 读写 `meta`；增删查 `kb_word_files`；按表号取 chunk |
| `internal/httpapp/http.go`、`workbook.go`、`page.go`、`app.js` | 上传 Excel；引用弹窗回看工作表、下载原文件 | 增加 Word 上传；引用弹窗回看表格、下载原文件 |
| `internal/agent/tools.go`、`prompts/*.txt` | `search_knowledge`、`read_document` | 证据增加 `kind`、表号、行号；`read_document` 增加 `table` 参数 |
| `internal/corpus/ingest.go`、`testdata/knowledge/manifest.json` | 语料清单接受 `.md` 和 Excel | 接受 `.doc`、`.docx` |
| `config/application.yaml`、`config/config.go` | 没有 DocReader 相关配置 | 增加 `docreader`、`flow` 两节（第 9.7 节） |

两个现成的约定，Word 直接沿用：

- **版本**：同一文档重新上传时，内容不变则版本号不变；内容变了发布新版本，事务内切换 `current_version`，旧版本的 chunk 和原文件保留，旧引用仍可打开。
- **原文件按版本保存**：Excel 存在 `kb_workbooks`，引用弹窗用 `?view=worksheet` 回看原始行、`?view=download` 下载。Word 照此办理。

## 2. 数据结构：单元、chunk、位置

### 2.1 单元 `unit`

Python 的产出，按文档顺序排列的数组。有两种形状。

文本单元——一个段落：

```json
{"type": "text", "text": "各省销售情况如下表所示。", "block": 9,
 "section_path": ["第三部分 经营情况", "3.2 分省销售"], "role": "body"}
```

| 字段 | 含义 |
|---|---|
| `type` | 固定 `text` |
| `text` | 清洗后的段落文字；列表项带编号标记，如 `1. 打开应用`、`• 第一条要点` |
| `block` | 块序号：段落或表格在正文里的次序，从 1 起 |
| `section_path` | 这一段所在章节的各级标题，从一级到最细一级 |
| `role` | `body` 正文 / `list` 列表项 / `caption` 题注 / `subtitle` 副标题 |

表格单元——一张表的一部分：

```json
{"type": "table_whole", "text": "华东：省份 江苏，销售额 100 万元，同比 +5%\n华东：省份 浙江，销售额 200 万元",
 "block": 11, "table_id": 1, "kind": "data", "row_start": 2, "row_end": 6, "n_header": 1,
 "caption": "表3-1 各省销售额", "section_path": ["第三部分 经营情况", "3.2 分省销售"]}
```

| 字段 | 含义 |
|---|---|
| `type` | `table_whole` 整表 / `table_row` 一行或一条记录 / `table_summary` 表级摘要 / `table_text` 不规则表单的逐行文本段 |
| `text` | 线性化文本，**不带前缀**。前缀由 Go 统一加（第 7.4 节） |
| `block` | 表格的块序号 |
| `table_id` | 表格在文档中的次序，从 1 起 |
| `kind` | `data` 普通数据表 / `two_col` 两列表 / `entity` 实体属性表 / `irregular` 不规则表单 |
| `row_start`、`row_end` | 覆盖的表格行，**从 1 起**，含表头行。行 1 是表格的第一行 |
| `n_header` | 表头行数 |
| `caption` | 表标题 |

### 2.2 chunk

Go 把单元合并后的结果，比现有的 chunk 多一个 `meta`：

```json
{
  "chunk_id": "…", "knowledge_base_id": "finance", "document_id": "sales-2024", "version": "…",
  "title": "XX公司2024年销售报告",
  "section": "第三部分 经营情况 / 3.2 分省销售 / 表3-1 各省销售额",
  "content": "华东：省份 江苏，销售额 100 万元，同比 +5%\n华东：省份 浙江，销售额 200 万元",
  "chunk_index": 4, "start_line": 11, "end_line": 11,
  "meta": {"source": "word", "type": "table_whole", "table_id": 1, "kind": "data",
           "row_start": 2, "row_end": 6, "n_header": 1, "caption": "表3-1 各省销售额",
           "section_path": ["第三部分 经营情况", "3.2 分省销售"]}
}
```

| 字段 | 来源 | 用途 |
|---|---|---|
| `title` | `document.Title` | 索引文本的第一行；展示 |
| `section` | `wordPrefix(section_path, caption)`：最近两级章节，表格块再加表标题 | 索引文本的第二行；展示；给模型看出处 |
| `content` | 合并后的正文 | 向量化和 BM25 的对象；回答时作为证据 |
| `start_line`、`end_line` | chunk 覆盖的块序号范围 | 调试、定位 |
| `meta` | 见下表 | 回读整表、引用回看、过滤 |
| `sheet`、`rows` | Word 的 chunk **留空** | 这两列是 Excel 专用；代码里多处用 `Sheet != ""` 判断"是不是工作表块"，Word 不能占用 |

`meta` 的字段：

| 字段 | 出现在 | 含义 |
|---|---|---|
| `source` | 全部 | 固定 `word` |
| `type` | 全部 | `text` / `table_whole` / `table_rows` / `table_summary` / `table_text` |
| `section_path` | 全部 | 完整章节路径 |
| `roles` | 文本块 | 块内各段落的角色 |
| `caption`、`table_id`、`kind`、`row_start`、`row_end`、`n_header` | 表格块 | 与单元相同；`table_rows` 的行范围是它合并的各行单元的并集 |

> `table_rows` 是 Go 合并后的类型：Python 产出的是一行一个的 `table_row` 单元，Go 把同一张表里连续的行按预算合并成一个块，类型记为 `table_rows`（第 7.2 节）。

### 2.3 三套位置编号

| 编号 | 从几起 | 范围 | 用在哪 |
|---|---|---|---|
| 块序号 `block` | 1 | 整篇正文的段落和表格 | `start_line`、`end_line`；图的位置 |
| 表号 `table_id` | 1 | 整篇正文的顶层表格 | 回读整表、引用回看 |
| 行号 `row_start`、`row_end` | 1 | 一张表内的行，含表头行 | 引用回看时高亮 |

原方案的行号从 0 起。【调整】这里改成从 1 起，和 Excel 的 `rows` 一致，页面上显示"第 2–6 行"时不用换算。

## 3. 前置步骤：`.doc` 先转成 `.docx`

【沿用原方案，补充了在项目里的位置和失败处理。】

**原则**：输入统一归一化成 docx。`.doc` 是二进制格式，没有 XML，表格的行列和合并信息无法直接解析。格式转换基于文档模型，不是把页面渲染出来再识别，所以表格的行、列、合并关系会带到 docx 里。

### 3.1 判断格式：看文件头，不看扩展名

| 文件头前 4 字节 | 实际格式 | 处理 |
|---|---|---|
| `D0 CF 11 E0` | OLE 复合文档，即 `.doc`（也可能是 `.xls`） | 走转换 |
| `50 4B 03 04` | ZIP 包，可能是 docx、xlsx | 不转换，交给 Python 判断是不是 Word 文档 |
| 其他（RTF、网页、PDF 改了扩展名） | 不属于本期范围 | 拒绝，提示不是 Word 文档 |

判断在 Go 侧做（`internal/kb/word.go` 的 `needsConversion`），因为它决定要不要调用 LibreOffice。"ZIP 包里有没有 `word/document.xml`"由 Python 判断，不是 Word 文档就以退出码 1 结束。

### 3.2 转换工具

| 工具 | 适用场景 | 说明 |
|---|---|---|
| LibreOffice 无头模式 | 服务端批量转换 | 免费、可自动化，首选 |
| Word 自身（Windows 下的 COM 自动化） | 有 Windows 和 Word、量不大 | 保真度最高；必须单线程，并加重试 |
| 商业库（如 Aspose.Words） | 没有 Office 环境、又要求高保真 | 需要授权 |

```
soffice --headless --convert-to docx --outdir <输出目录> <文件>
```

- LibreOffice 需要真实路径，不接受标准输入：Python 把收到的字节写到临时目录，转换完读回，最后删除临时目录。
- 并发时每个进程用独立的用户配置目录（`-env:UserInstallation=file:///…`），否则多个实例互相冲突。
- 用信号量限制同时运行的转换进程数（建议 2 个）。LibreOffice 启动慢、占内存，不限会被并发放大。
- 转换进程不继承服务进程的环境变量，以低权限用户运行，超时后连同子进程一起结束。
- 固定 LibreOffice 版本：Docker 镜像里固定安装版本号，避免不同环境转换结果不一致。

### 3.3 输出与失败处理

| 情况 | 处理 |
|---|---|
| 成功 | 判定条件：输出的 docx 存在，且能被 python-docx 打开 |
| 转换后没有 `word/embeddings/`，或 Visio 对象丢了 | 记警告，继续。嵌入的图走回退（第 11.9 节） |
| 单个文件转换失败或超时 | 本次上传失败，不中断服务；旧版本仍是当前版本 |
| LibreOffice 没有安装 | 上传 `.doc` 时返回 503，提示需要安装或配置 `docreader.soffice` |

**存什么**：原始文件和转换得到的 docx 都要存。下载要给用户原始文件；引用回看要重新解析，而重新解析必须又快又确定，不能每次再跑一遍 LibreOffice。所以 `kb_word_files` 存两份：`content` 是上传的原文件，`docx` 是解析用的 docx；上传的就是 docx 时 `docx` 为空，解析时用 `content`。【新增】

**版本号只看原文件**：版本指纹取上传字节的指纹，不取转换结果。转换结果里会写入时间戳，每次转换得到的 docx 字节不保证相同；拿它算指纹，同一个 `.doc` 每次上传都可能产生新版本。【新增】

**本期不做的补强**【沿用】：转换后不做额外处理。标题仍按样式名和大纲级别识别（第 5.4 节）；不做转换质量抽查。

## 4. 文档遍历：正文与表格共用一套

对应代码：`walk_blocks`、`build_units`。

### 4.1 按文档顺序遍历

遍历 `w:body`，遇到 `w:p` 产出段落，遇到 `w:tbl` 产出表格。【沿用】

**不要**分开使用 python-docx 的 `document.paragraphs` 和 `document.tables`：两者是独立的列表，会丢失段落与表格的相对位置，而位置决定了表格属于哪个章节、表标题是哪一段。【沿用】

【新增】两点扩展：

- **内容控件**：`w:sdt`（目录、封面信息等常用它包装）展开它的 `w:sdtContent` 后继续遍历，最多 `MAX_SDT_DEPTH`（3）层。不展开的话，里面的段落和表格会整块丢失。
- **块序号**：`w:p` 和 `w:tbl` 各占一个块序号，从 1 起。其他元素（分节符、书签、修订标记）不占号。

### 4.2 一张表处理完之后清空上下文

【调整】`ContextTracker` 记着"表格上方最近的表标题和引出段落"。原方案处理完一张表不清空，两张表之间只隔一两段正文时，上一张表的标题会被沿用给下一张表。实测：文档里依次是"表3-3 …"、表 3、"附件3 项目立项申请表"、表 4，原方案给表 4 记的标题是"表3-3 …"。改法：每处理完一张表调用 `tracker.feed_table()` 清空。

### 4.3 目录不进索引

【新增】目录里的条目重复了正文的标题文字，还带着页码，进索引只会制造噪声，让按标题词搜到的结果是目录而不是正文。跳过规则，命中任意一条即跳过：

| 规则 | 识别方式 |
|---|---|
| 目录样式 | 样式名匹配 `toc N`、`目录 N`、`contents N`、`toc heading`、`目录标题`。LibreOffice 转换出来的目录样式通常叫 `Contents N`，所以两个词根都要认 |
| 目录内容控件 | 位于 `w:docPartGallery` 为 `Table of Contents` 的 `w:sdt` 里 |
| 目录的标题 | 文字恰好是"目录"、"contents"、"table of contents"的段落。它不进索引，也不进入章节路径 |
| 手工目录行 | 文字是"标题 + 点线 + 页码"：`TOC_LINE_RE`，点线是 3 个以上的点或省略号，后面只跟 1–4 位数字 |

最后一条针对的是手工敲出来的目录，在老 `.doc` 里很常见。它要求行尾**只有**页码，"增长率达到……"这种以省略号结尾、后面没有数字的句子不会被误删。

### 4.4 不遍历的部分

页眉页脚、脚注、尾注、批注不在 `w:body` 里，不读取。文本框里的文字在 `w:drawing` 里面，段落取文字时明确跳过（第 5.1 节）。这些内容本期都不进索引，见第 16.2 节。

## 5. 正文文本处理

【新增】原方案只处理表格，并注明"段落正文按普通文本流程切块，不在本方案范围内"。这一节把这条路补齐。对应代码：`run_texts`、`paragraph_text`、`clean_text`、`heading_level`、`num_pr`、`ListNumbering`、`find_objects`，以及 `build_units` 里的主循环。

### 5.1 段落文字：读什么，不读什么

一个段落的 XML 里除了文字本身，还混着修订、域代码、图、隐藏文字。`run_texts` 按顺序遍历段落内容，按下表取舍。

| 内容 | 处理 | 原因 |
|---|---|---|
| `w:t` | 读 | 文字本身 |
| `w:tab` | 读成一个空格 | 制表符对检索没有意义 |
| `w:br`、`w:cr`（手动换行） | 读成换行 | 保留作者刻意的分行 |
| `w:br w:type="page"`、`"column"` | 不读 | 分页符、分栏符不是换行 |
| `w:noBreakHyphen` | 读成 `-` | 不换行连字符是文字的一部分 |
| 超链接 `w:hyperlink`、智能标记、修订插入 `w:ins`、`w:moveTo`、行内内容控件、`w:fldSimple` | 进入，读里面的 run | 显示出来的文字就在这些容器里 |
| 修订删除 `w:del`、`w:moveFrom`（其中是 `w:delText`） | 不读 | 以"接受修订"后的文档为准 |
| 域代码 `w:instrText` | 不读，域的结果照常读 | 页码、日期等域代码不是内容 |
| 隐藏文字（`w:rPr/w:vanish`） | 不读 | 打印和显示时都看不到 |
| `w:drawing`、`w:pict`、`w:object` | 不读文字，登记为图（第 5.7 节） | 图里的文字（含文本框）另行处理 |
| 脚注、尾注、批注的引用 | 不读 | 本期不处理这些内容 |
| 公式 `m:oMath`、`m:oMathPara` | 不读 | 本期不处理 |
| `mc:AlternateContent` | 只走第一个 `mc:Choice` | 同一个图在 `Choice` 和 `Fallback` 里各有一份，都读会重复 |

### 5.2 文字清洗 `clean_text`

| 处理 | 例子 |
|---|---|
| 零宽字符、软连字符删除 | `D\u200bE` → `DE` |
| 不换行空格、各种宽度的空格、全角空格、制表符 → 半角空格 | `A\u00a0B\u3000C` → `A B C` |
| 回车、行分隔符 → 换行 | |
| 控制字符删除；`\x00` 替换成 U+FFFD | 与 Excel 解析一致 |
| 连续空白合并成一个空格，首尾去空白，空行去掉 | 手敲的首行缩进（两个全角空格）随之消失 |
| **不动**全角半角、大小写、数字写法 | 型号、编码、金额必须原样保留 |

### 5.3 段落角色：按优先级判定

每个段落按下面的顺序判定，命中即止。

| 顺序 | 角色 | 判定 | 产出 |
|---|---|---|---|
| 1 | 目录 | 第 4.3 节的四条规则 | 不产出 |
| 2 | 文档标题 | 样式名是 `Title` 或 `文档标题`，且是第一个这样的段落、出现在第一个章节标题之前 | 不产出单元，文字记入结果的 `title` |
| 3 | 标题 | 第 5.4 节 | 不产出单元，文字进入章节路径 |
| 4 | 图 | 段落里有 `w:drawing`、`w:pict`、`w:object` | 登记图的元数据；段落里如果还有文字，文字照常往下走 |
| 5 | 题注 `caption` | 样式名是 `Caption`、`题注`；或文字匹配表标题（原方案的 `is_caption`）或图标题（`is_figure_caption`） | 文本单元 |
| 6 | 列表项 `list` | 段落或它的样式带编号定义（`w:numPr`），或样式名是 `List Paragraph`、`列表段落` 等 | 文本单元，带编号标记 |
| 7 | 副标题 `subtitle` | 样式名是 `Subtitle`、`副标题` | 文本单元 |
| 8 | 正文 `body` | 其余 | 文本单元 |

补充说明：

- **空段落不产出单元**。Word 里的空段落多半是排版留白，不像 Markdown 的空行那样有分块的含义。正文分块由标题和预算决定（第 7.2 节），不由空行决定。
- **文档标题只认第一个**。有的文档每一部分的扉页也用 `Title` 样式，第一个之后的按正文处理，不丢内容。
- **标题不产出单元**。标题文字进入了它下面所有单元的 `section_path`，再产出一个只有标题的碎块没有意义。
- **题注留在正文流里**。"表3-1 各省销售额"这一段会和它上面的引出段落一起进同一个文本块，同时被记为下一张表的上下文。
- **图标题的判定**与表标题对称：以"图 + 编号"或 `Figure N`、`Fig. N` 开头，编号后不超过 50 字，且不含"所示、如下、见、从图、图中"。

### 5.4 标题与章节路径

【沿用原方案的章节路径规则，调整了标题的识别方式。】

- 遇到 N 级标题：把路径里级别不低于 N 的项去掉，再追加这一项。章节路径就是当前路径里各级标题依次排列。
- 文字为空的标题（比如只有一个图）跳过，不进入路径。
- 标题里的换行替换成空格。

**标题怎么认**【调整】。原方案只看样式名是否匹配 `Heading N` 或 `标题 N`。这会漏掉两类常见的标题：手工设了大纲级别的段落，以及基于内置标题样式自定义的样式（"节标题"的基样式是 `Heading 1`）。改成两步：

1. 先看样式名，沿基样式链最多找 3 层。
2. 再看段落在自己的段落设置里指定的大纲级别 `w:pPr/w:outlineLvl`。值 0–8 对应 1–9 级；值 9 的意思是"这是正文"，不算标题。

**已知局限**【沿用】：Word 用自动编号时，"3.2"这样的编号不在标题文字里，章节路径只有标题文字。

### 5.5 表格的上下文

【沿用】每张表处理时从 `ContextTracker` 取一次上下文，得到 `caption`（表标题）和 `lead_in`（引出段落）。规则不变：

- 表标题只看表格上方最近的 3 段非空正文，标题之后重新计数。判定：以"表 + 编号"开头（`表3-1`、`表 一`、`续表4-1`），编号后面不超过 50 字，且不含"所示、列出、如下、见、从表"——这些是正文里的引用句，不是标题。中文文档的表标题在表格上方，所以只往上找。
- 引出段落是表格上方最近的、不是表标题的正文段落，最多 200 字。

【调整】`lead_in` 不再单独保存。引出段落本身就是表格前一个文本块的一部分（第 7.2 节规定表格是文本块的边界），回读相邻块时自然能拿到。

### 5.6 列表与编号还原

【新增】列表的序号和项目符号是 Word 自动生成的，不在段落文字里。原样读取会丢掉步骤的顺序，操作规程类文档里这是要命的信息。`ListNumbering` 按 `numId` 给每个列表记计数器，把标记补回去。

**编号定义在哪**：段落的 `w:pPr/w:numPr`，给出 `numId` 和层级 `ilvl`。段落自己没有时，沿样式链找（`List Bullet` 这类样式把编号定义放在样式里）。

**计数规则**：

- 同一 `numId`、同一层级依次加 1；遇到更浅的层级后，更深层的计数归零。
- `w:lvlOverride/w:startOverride` 指定了起始值时用它。
- 不处理 `w:lvlRestart` 的重启规则。Word 里重新开始的列表通常会分配新的 `numId`，所以多数情况不受影响。
- `numId` 为 0 表示"去掉编号"，不补标记。

**标记怎么写**：`w:lvlText` 里的 `%1`…`%9` 换成对应层级的当前计数，数字写法按 `w:numFmt` 渲染。

| `w:numFmt` | 渲染 | 例子 |
|---|---|---|
| `decimal`（以及未识别的格式） | 阿拉伯数字 | `1.`、`1.1` |
| `decimalZero` | 两位补零 | `01` |
| `chineseCounting` 等中文、日文计数 | 中文数字 | `一、`、`十一、` |
| `decimalEnclosedCircle` | 带圈数字（1–20） | `①`、`②` |
| `lowerLetter`、`upperLetter`、`lowerRoman`、`upperRoman` | 字母、罗马数字 | `a.`、`II.` |
| `decimalFullWidth` | 全角数字 | `１` |
| `bullet` | 取 `w:lvlText` 的字形 | `•`、`○` |
| `none` | 不补标记 | |

两处兜底：

- 项目符号的字形如果是 Symbol、Wingdings 字体，或者落在 Unicode 私用区（`\uF0B7` 这类），一律写成 `•`。这些字形换一个字体就显示成别的东西。
- 句点和顿号来自 `w:lvlText` 本身（`%1.`、`%1、`），渲染函数只负责数字。

输出是"标记 + 空格 + 文字"：`1. 打开应用`、`一、 申请`、`① 复核`、`1.1 范围`。不补缩进：缩进对检索没有意义，还会在清洗时被去掉。

**标题的自动编号不在本期范围**：还原它要处理多级列表和标题样式的绑定，算错了比没有更糟（违背"不造错信息"）。

### 5.7 图与嵌入对象

【新增，为第 11 节的 Visio 分支提供位置信息。】

段落里的 `w:drawing`、`w:pict`、`w:object` 登记到结果的 `figures` 数组，不产单元。只有图的段落不产出任何索引内容；图文混排的段落，文字照常产出。

```json
{"index": 1, "block": 17, "kind": "visio", "prog_id": "Visio.Drawing.15",
 "part": "word/embeddings/Microsoft_Visio_Drawing1.vsdx", "preview": "word/media/image5.png",
 "caption": "图3-1 费用报销审批流程", "section_path": ["第三部分 经营情况", "3.4 审批流程"]}
```

| 字段 | 含义 |
|---|---|
| `index` | 图在全文的次序，从 1 起 |
| `kind` | `visio` 嵌入的 Visio 图 / `ole` 其他嵌入对象 / `chart` 图表 / `image` 普通图片 |
| `prog_id` | 嵌入对象的程序标识，如 `Visio.Drawing.15`、`Excel.Sheet.12` |
| `part` | 嵌入对象源文件的包内路径 |
| `preview` | 预览图的包内路径 |
| `caption` | 图标题：先找图的下一段，再找上一段；都不是图标题则为空 |
| `section_path`、`block` | 图所在的位置 |

`kind` 的判定：

| 元素 | 判定 |
|---|---|
| `w:object`，其中 `o:OLEObject/@ProgID` 以 `Visio.` 开头 | `visio` |
| `w:object`，其他 `ProgID` | `ole` |
| `w:drawing` 里是图表（`c:chart`） | `chart` |
| 其余 `w:drawing`、`w:pict` | `image` |

预览图的位置有两种写法，新旧 Word 不同：老写法在 `w:object` 里的 `v:imagedata/@r:id`，新写法在 `w:object` 里的 `w:drawing/a:blip/@r:embed`。两处都找。位于 `w:object` 内部的 `w:drawing` 不再单独登记为图片，否则一张 Visio 图会被记两次。

### 5.8 不读取的内容

| 内容 | 处理 | 后续要做时的思路 |
|---|---|---|
| 页眉页脚 | 不读 | 在 `header*.xml`、`footer*.xml` 里；多数是文件名和页码，通常不需要进索引 |
| 脚注、尾注 | 不读 | 在 `footnotes.xml`、`endnotes.xml` 里，可以挂在引用它的段落后面 |
| 文本框 | 不读 | `w:drawing//wps:txbxContent` 里的段落；封面、流程图说明常用 |
| 公式 | 不读 | OMML 可以转成线性文本 |
| 图表 | 只登记，不取数 | 图表的数据在 `word/charts/chartN.xml` 的类别和数值里，可以提成文字 |

## 6. 表格处理

这一节沿用原方案的全部表格规则。与原方案不同的地方标了【调整】，新增的地方标了【新增】。对应代码在 `table_ref.py`（附录 A）和 `word_ref.py`（附录 B）的第 6 节。

### 6.1 读取表格结构

对应代码：`live_rows`、`read_rows`、`marked_header_rows`。

每个单元格读出三样东西：

| 来源 | 含义 |
|---|---|
| 直接子段落 `w:p` 里的文字 | 一个格子里有多段时，段落之间用空格拼成一段。嵌套在格子里的表格文字不在这里读 |
| `w:tcPr/w:gridSpan` 的 `w:val` | 横向占几列，不合并时为 1 |
| `w:tcPr/w:vMerge` | `w:val="restart"` 是纵向合并的起点，不带值的是延续 |

`w:trPr/w:tblHeader` 标出作者在 Word 里设置了"重复标题行"的行。

【调整】三处改动：

- **带修订删除标记的行不读**（`w:trPr/w:del`），也不占行号。行号以"接受修订"之后看到的表格为准。原文件里被删除的那一行仍然在，只是带着删除标记，所以回看原表时同样跳过它。
- **单元格文字改用正文同一套取字规则**（第 5.1 节）。原方案的 `para_text` 取格子里所有 `w:t`，会把隐藏文字和 `mc:Fallback` 里的重复文字一起读进来。
- **`gridSpan` 的值不是整数时按 1 处理**，不让一个坏属性中断整篇文档的解析。

### 6.2 表头判定

对应代码：`_value_like`、`_header_like`、`detect_header_rows`。输出是表头行数 `k`。

**规则**（按优先级）【沿用】：

1. 有 `tblHeader` 标记：`k` 等于标记的行数。
2. 第 0 行不像表头：`k = 0`，没有表头，第 0 行就是数据。
3. 否则 `k = 1`。继续往下看：如果上一行有横向合并，或者本行有纵向合并的延续格，并且本行也像表头，`k` 再加一层；直到条件不成立。

【新增】加一道上限：`k` 不超过"行数减 1"。原实现在只有一行、且这一行像表头的表上会返回 `k = 1`，把唯一一行当成表头，表里就没有数据了。一行的表现在已被第 6.10 节的版式表规则先行接走，走到这里的都是两行以上的表，原实现的循环本身不会越界；上限是双保险。

**"像表头"的判定**【沿用】：

- 每个非空格子的长度不超过 20 字。
- 没有任何格子"像取值"：纯数字、带单位的数、日期、字母数字混排的编号（如 `XJ-200A`、`1500W`）。
- 空格子只允许出现在第 0 列（左上角），或者本身是纵向合并的延续格。

第三条是为了把表单和表头分开：`项目名称 | (空) | 申请部门 | (空)` 这种行有空格不在第 0 列，不算表头。

**示例**

```
第 0 行  大区 | 2023年（占 2 列）| 2024年（占 2 列）        ← 像表头
第 1 行  (延续) | 销售额（万元）| 同比 | 销售额（万元）| 同比  ← 上一行有横向合并，本行也像表头 → 表头
第 2 行  华东 | 300 | +4% | 330 | +10%                   ← 300 像取值 → 不是表头
```

所以 `k = 2`。

**已知局限**：判定靠启发式规则。第 6.9 节讲了它在一个场景下会出错，以及怎么兜住。

### 6.3 规范化网格（补空格）

对应代码：`normalize(rows, k)`。【沿用】

人看表格能看到表格线，程序从 XML 里只拿到标记和空格子。补空格就是在程序里把合并关系还原成每一行都能独立理解的样子。

| 合并类型 | 表头行（行号小于 `k`） | 数据行 |
|---|---|---|
| 纵向合并（一个格子管几行） | 延续格抄同列上方最近一个起点的文字 | 同左 |
| 横向合并（一个格子管几列） | 文字复制到它管的每一列 | 文字留在第一格，其余留空 |

**为什么纵向要抄下来**：合并的格子通常是分组信息，"华东"管两行表示江苏和浙江都属于华东。

**为什么横向在表头行要复制**：后面要给每一列起名字，每一列都需要完整的表头文字。

**为什么横向在数据行不复制**：复制的话"合计"会被复制到"省份"列，生成"省份 合计"这种错的配对。

另外：行末不足最大列数的补空格子，保证每行列数相同。

**示例**

补空格之前（程序看到的样子）：

```
大区          省份    销售额（万元）   同比
华东(起点)    江苏    100             +5%
(延续)        浙江    200             -
华南          广东    600             +6%
合计(占 2 列) (空)    900             +5%
```

补空格之后：

```
大区   省份   销售额（万元）   同比
华东   江苏   100             +5%
华东   浙江   200             -
华南   广东   600             +6%
合计   (空)   900             +5%
```

### 6.4 表头拼接与名称、单位

对应代码：`flatten_headers`、`split_name_unit`、`with_unit`。【沿用】

**多层表头拼接**：每一列，把表头行的文字自上而下拼起来，空的不算，重复的不算。

```
第 0 行  大区   2023年   2023年            2024年   2024年
第 1 行  大区   销售额（万元） 同比        销售额（万元） 同比
                          ↓
列名     大区 | 2023年销售额（万元） | 2023年同比 | 2024年销售额（万元） | 2024年同比
```

`k = 0`（没有表头）时，每列的名字为空。

**名称和单位**：表头写的是"销售额（万元）"，格子里只有"200"。念的时候要念成"销售额 200 万元"，所以先把单位从表头里拆出来。

| 表头 | 名称 | 单位 |
|---|---|---|
| `销售额（万元）` | 销售额 | 万元 |
| `功率(W)` | 功率 | W |
| `人数（人）` | 人数 | 人 |
| `同比(%)` | 同比 | % |
| `同比（与上年相比）` | 同比（与上年相比） | 无 |
| `同比` | 同比 | 无 |

**括号里是不是单位**：查一张单位表。当前的单位表包含英文和符号（W、kg、%、kWh 这类），带"元 / 万 / 亿"的（万元、亿元），以及常见中文单位（人、台、套、件、个、次、年、月、日、天、岁、户、家、条、项、辆、间、升、斤、吨、米、公里、平方米）。在表里就是单位，不在就整个当名称。按语料补充。

**补单位的规则** `with_unit`：值是纯数字且这一列有单位，补在值后面（`100` → `100 万元`，百分号紧跟数字：`8` → `8%`）；值本身已带单位（`1500W`、`+5%`）或不是数字，原样不动。

### 6.5 分类路由

对应代码：`classify(rows, grid, k)`。**必须按下面的顺序判断**，否则会互相冲突。【沿用】

| 顺序 | 类型 `kind` | 判定条件 | 处理方式 |
|---|---|---|---|
| 1 | `two_col` 两列表 | 列数等于 2 | 第 6.7 节 |
| 2 | `entity` 实体属性表 | 列数等于 3，且满足任一：没有表头；第 2、3 列的列名都是泛称；第 1 列纵向合并的延续格占比不低于 50% 且第 2 列列名是泛称 | 第 6.7 节 |
| 3 | `irregular` 不规则表单 | 数据区存在"有横向合并且非空格子不少于 2 个"的行（合计、总计、小计行不算）；或者没有表头且数据区空格子占比不低于 50% | 第 6.9 节 |
| 4 | `data` 普通数据表 | 其余 | 第 6.6 节 |

**泛称表头**：列名里含"项目、参数、属性、指标、内容、说明、取值、数值、字段、要素、键、值"之一。

**为什么实体属性表要看列名**：它的特征是"属性名出现在单元格里，而不是在表头里"。

```
实体属性表                          普通数据表（第 1 列也有纵向合并）
型号      项目      参数            大区   省份   销售额（万元）
XJ-200A   额定功率  1500W           华东   江苏   100
(延续)    额定电压  220V            华东   浙江   200
```

右表第 2、3 列的列名（省份、销售额）是具体的，所以它是普通数据表，按"华东：省份 浙江，销售额 200 万元"处理。

### 6.6 普通数据表的线性化 `row_texts`

【沿用】所有线性化函数返回的行号都是表格的原始行号。

对表头下面的每一行：

1. **主语**等于主语列的值。主语列默认是第 0 列；第 0 列是序号时（列名叫"序号、编号、项次"，或值恰好是 1、2、3…）改用第 1 列。
2. **其余每一列**生成一段"名称 值"：名称是这一列的名字（去掉单位），值按第 6.4 节的规则补单位。
3. 各段用逗号连接，前面加上"主语："。

输出示例：

```
华东：省份 江苏，销售额 100 万元，同比 +5%
华东：省份 浙江，销售额 200 万元
华南：省份 广东，销售额 600 万元，同比 +6%
合计：销售额 900 万元，同比 +5%
注：以上数据为初步统计。
```

第二行没有"同比"：原表的值是占位符 `-`，按规则跳过。第四行没有"省份"：横向合并留下的空格子被跳过。最后一行是跨整行的备注，没有属性可配对，原样输出。

### 6.7 两列表与实体属性表的线性化

**两列表** `two_col_sentences`【沿用】。两列表的左列是名称或属性名，右列是值。分三种情况：

| 情况 | 条件 | 输出 |
|---|---|---|
| 单实体 | 表头是泛称（或没有表头），并且能找到主语 | 整表一句：`主语：属性 值，属性 值` |
| 单实体但太长 | 同上，句子超过 `SMALL_LIMIT` | 每行一句，每句都带主语 |
| 逐行 | 表头是具体列名，或找不到主语 | 每行一句：`左值：列名 右值`（表头是泛称时省略列名） |

**主语怎么找**：先找左列是"型号、名称、编号、品名、编码、代码、全称"（可带"产品、设备、物料"等前缀）的那一行，取它的右值；找不到就用表标题去掉编号（`表3-1 XJ-200A 技术参数` → `XJ-200A 技术参数`）。

示例：

```
项目      参数                        →  XJ-200A：额定功率 1500W，额定电压 220V，净重 12.5 kg
产品型号  XJ-200A
额定功率  1500W
额定电压  220V
净重      12.5 kg

省份      销售额（万元）              →  江苏：销售额 100 万元
江苏      100                            浙江：销售额 200 万元
浙江      200
```

第一张表没有表头行（第 0 行的 `XJ-200A` 像取值，不像列名），第 0 行就是数据，`k = 0`。

**实体属性表** `entity_sentences`【沿用】。第 1 列是实体（已经向下填充），第 2 列是属性名，第 3 列是值。同一实体的连续行合成一句；第 1 列为空的行退化为逐行。

```
型号      项目      参数
XJ-200A   额定功率  1500W
(延续)    额定电压  220V
XJ-200B   额定功率  2000W
(延续)    额定电压  220V
                          ↓
XJ-200A：额定功率 1500W，额定电压 220V      （覆盖第 2–3 行）
XJ-200B：额定功率 2000W，额定电压 220V      （覆盖第 4–5 行）
```

### 6.8 表级摘要（模板拼接）

对应代码：`summary_text`、`field_labels`、`irregular_summary`。【沿用，补充一条】

摘要是用一两句话描述"这张表整体讲的是什么"，作为一个独立的单元入库。它只用于检索：按主题找表的问题（"报告里有没有分省的销售数据"）能命中它；命中后交给模型的是表格的行，所以摘要写得不够好只影响召回，不会变成错误答案。

不调用模型，程序直接拼接元数据：

| 表格类型 | 模板 |
|---|---|
| 大表 | `{表标题}。列：{各列名}。共 {N} 行数据。{主语列名}取值：{前 10 个去重值}…（共 {M} 个）。` |
| 不规则表单 | `{表标题}。表格字段：{字段名列表}。` |

- 主语列全是数字时不列取值。
- 不规则表单的字段名：第 0 列的短文本（不超过 12 字），或以冒号结尾的短文本；最多 15 个。

示例：

```
表3-1 各省销售额。列：大区、省份、销售额（万元）。共 31 行数据。大区取值：华东、华南、华北……（共 6 个）。
表格字段：项目名称、预算总额、项目简介、审批意见。
```

【新增】两条兜底：

- 完整摘要超过预算时改用短版，去掉主语列的取值，保住列名和行数。
- 不规则表单一个字段名都找不到时，只报行列数（`共 4 行 3 列的表格。`），不产出"表格字段：。"这种空列表。

### 6.9 不规则表单：摘要之外再加逐行文本

【调整】原方案对不规则表单只建摘要，整表用 HTML 交给模型。这在《项目立项申请表》这类**空白模板**上是对的：模板里只有字段名，"表格字段：项目名称、预算总额…"就是它的全部信息，按行拆开会得到"项目名称：申请部门"这种错的配对。

但同一套规则落在**已填写的表单**上会丢内容：填写的值不在摘要里，也没有别的单元承载，检索不到。企业文档里填好的登记表、审批表、参数确认单很常见。所以不规则表单除了摘要，再产出逐行文本单元 `table_text`。

**逐行文本的写法** `form_lines`：每一行非空的格子按顺序用 ` | ` 连接，标签和值原样保留，不做配对。

```
项目名称 | ERP 系统升级 | 申请部门 | 信息技术部
预算总额 | 85 万元 | 申请日期 | 2026-03-01
项目简介 | 对现有财务系统做升级，替换过期的中间件。
审批意见 | 部门意见： 签字： 日期： | 公司领导： 签字： 日期：
```

选" | "而不是"属性 值"的句式，是因为表单里标签和值的位置没有规律，猜配对会造出错信息；用分隔符平铺不丢信息，对关键词检索足够用，交给模型时也能看懂。

- 相邻的行按预算合并，每段一个 `table_text` 单元，行号是它覆盖的范围。
- 一行超过预算时先按格子拆开，再对超长的格子按句读切（第 7.5 节的规则），每一行都带上这一行第一格的文字，拆开的碎片不至于不知道在说哪个字段。
- 空白模板也走这条规则，多出来的那段文本只是重复了字段名，无害。这样省掉一个"是不是空白模板"的判断。

**表单一律按没有表头处理**【调整】。原方案的表头判定在已填写的表单上会出错：表单第一行"项目名称 | ERP 系统升级 | 申请部门 | 信息技术部"全是短文字，不含数字，被判定为表头。于是这一行的填写内容被当成列名丢掉，摘要里的字段名也少了"项目名称"。空白模板不会触发这个问题，因为第一行有空格子，不像表头——原方案的验收只覆盖了空白模板。

改法：`classify` 判定为不规则表单之后，强制 `k = 0`，所有行都当内容。表单本来就没有表头；万一一张普通数据表因为带多列合并的备注行被误判成表单，按无表头处理也只是把表头行当成一行文本，不丢内容。

**已知局限**：四个栏目全部填满、又没有任何多列合并的表单，结构上和一张四列的普通数据表没有区别，会按普通数据表处理，第一行被当成表头。这种形态需要语义层面的判断，本期不做。

### 6.10 没有内容的表和版式表

【新增】原方案把版式表列为"本期不处理"，并给了识别特征。其中两种最有把握的形态用很小的规则就能处理，顺手做掉，免得产出没有意义的块。

| 形态 | 识别 | 处理 |
|---|---|---|
| 没有文字的表 | 所有格子都是空的（占位、只放了图片的表） | `kind = empty`，不产出单元，记一条警告 |
| 一列的表 | 所有行都只有一个格子、不横向合并 | 版式表：加框的段落。每个格子当一行文本，归入所在的章节 |
| 一行的表 | 只有一行 | 版式表：签署栏之类。非空格子用竖线连接，当一行文本 |

判断前提是表里没有嵌套表。

一列的表，加框的段落：

```
表格：  注意：本制度自发布之日起执行。
        解释权归财务部。
    → 两个文本单元："注意：本制度自发布之日起执行。"、"解释权归财务部。"，属于所在的章节
```

一行的表，签署栏：

```
表格：  编制：财务部 │ 审核：办公室 │ 批准：总经理
    → 一个文本单元："编制：财务部 | 审核：办公室 | 批准：总经理"
```

不做这两条规则的后果是产生垃圾块：空表会得到"表格字段：。"，加框的警示语会得到"列：注意：…。共 0 行数据。"这样的假摘要。

其他形态的版式表（多行多列、框线不全、单元格内容不同构）本期仍不识别，照普通流程走。

### 6.11 嵌套表

对应代码：`table_units` 里处理 `nested` 的部分。【沿用，修正了一处列号】

某个单元格里还有表格时：

1. 外层这一行不单独成句。
2. 内层表递归按同样的流程处理。
3. 内层每一句前面加上前导文字：外层同一行其他格子的值，加上嵌套列的列名。

示例：

```
部门      联系人
售后部    [ 姓名   | 电话        ]
          [ 张三   | 13800000001 ]
          [ 李四   | 13900000002 ]
                          ↓
售后部 联系人 张三：电话 13800000001
售后部 联系人 李四：电话 13900000002
```

【调整】三点：

- 原实现用格子的次号当列号去取列名，同一行前面有横向合并的格子时会取错。改成按前面格子的跨度累加列号。
- 内层表的单元沿用外层的 `table_id`，这样回读整表时能把它们一起取出来。
- 内层单元的行号指向外层的那一行（例中的第 2 行），引用回看时高亮到外层行，而不是内层表里一个定位不到的行号。

### 6.12 一张表产出哪些单元

【调整】对应原方案第 12.2 节"切块粒度"。原方案在这里直接决定 chunk；现在 Python 只决定单元，合并是 Go 的事（第 7 节）。`SMALL_LIMIT` 仍然是 300，但上限取它和预算的较小值。

| 表格类型 | 产出的单元 |
|---|---|
| 普通数据表，整表文本不超过 `SMALL_LIMIT` | 1 个 `table_whole` |
| 普通数据表，超过 `SMALL_LIMIT` | 1 个 `table_summary` + 每行 1 个 `table_row` |
| 两列表，单实体 | 1 个 `table_whole`（太长时每行 1 个 `table_row`） |
| 两列表，逐行 | 每行 1 个 `table_row` |
| 实体属性表 | 每个实体 1 个 `table_row`，覆盖它所占的行 |
| 不规则表单 | 1 个 `table_summary` + 若干 `table_text` |
| 没有文字的表 | 不产出 |
| 版式表 | 文本单元 |

**为什么小表不拆行**【沿用】：行少时拆行没有收益，每句都要重复同样的前缀，同一张表的几条向量挤在一起难以区分；而比较类问题本来就需要整表。

**为什么大表要拆行**【沿用】：整表太长压成一个向量会被"平均掉"，什么都像、什么都不像。

**为什么拆了行还要合并回去**【调整】：见第 7.2 节。

### 6.13 交给模型和页面的呈现

【调整】原方案为模型准备两种呈现：普通表格渲染成 Markdown，不规则表单用带 `rowspan` / `colspan` 的 HTML。在这个项目里，模型拿到的是 chunk 的正文，行句子已经自带列名和单位，表单的逐行文本也完整，所以不再为模型渲染 Markdown 或 HTML。

`to_markdown` 和带合并信息的表格结构保留下来，用在**引用弹窗的"查看原表"**（第 10.4 节）和调试上。它们在打开引用时由 Python 现算，不需要入库。

渲染 Markdown 的规则【沿用】：单元格里的竖线转义，换行和连续空白合并成一个空格；没有表头时把第一行当表头。

```
| 大区 | 省份 | 销售额（万元） | 同比 |
| --- | --- | --- | --- |
| 华东 | 江苏 | 100 | +5% |
| 华东 | 浙江 | 200 | - |
| 华南 | 广东 | 600 | +6% |
| 合计 |   | 900 | +5% |
| 注：以上数据为初步统计。 |   |   |   |
```

## 7. 从单元到 chunk（Go 侧）

对应代码：`splitWord`、`wordPrefix`、`cutLong`、`wordExactTerms`（第 7.8 节）。

### 7.1 为什么切块放在 Go

项目里 Markdown 和 Excel 都是这样分的：Python（或调用方）交出最小的内容单位，Go 按 `knowledge.chunk_runes` 把它们合并成 chunk，同时分配序号和 ID。Word 沿用这个分工，有三个好处：

- 预算只有一个来源。调整 `chunk_runes` 不需要动 Python。
- 序号和 ID 的规则只有一份。chunk 的 ID 是"知识库、文档、版本、序号"的指纹，序号在文档内必须连续，这件事只能在一处做。
- Python 不需要知道预算就能被单独测试。附录 C 的用例不涉及任何 chunk。

Python 需要预算的地方只有两处：判断表格是整表还是拆行（`SMALL_LIMIT` 与预算取较小值），以及切分表单的逐行文本。所以 Go 调用 Python 时把预算一起传过去（第 8 节）。

### 7.2 合并规则

| 规则 | 内容 |
|---|---|
| T1 | **文本单元**：同一章节路径下的连续文本单元合并成一个块，单元之间用换行连接，直到再加入一个单元会超过预算 |
| T2 | 章节路径变了，结束当前文本块 |
| T3 | 遇到表格单元，先结束当前文本块。表格之后的第一段文字开始新的文本块 |
| R1 | **`table_row`**：同一张表里连续的行单元按预算合并成一个 `table_rows` 块。换了表，或者再加一行会超过预算，就结束当前块 |
| R2 | **`table_whole`、`table_summary`、`table_text`**：一个单元一个块，类型不变 |
| L1 | **单个单元超过预算**：按第 7.5 节硬切，每段一个块 |

**为什么拆了行还要合并回去**【调整原方案第 12.2 节】。原方案对大表是每行一个 chunk。放进这个项目有两个问题：

- 同一张表的每一行都带着同样的前缀、同样的列名，几千行就是几千个几乎一样的向量。检索时的 MMR 会把它们当作互相重复而压低排名，真正相关的那一行反而排不上去。
- 向量化按条计费，逐行使索引条数成倍增长。

行句子自带主语、列名和单位，合并十几行之后每一行仍然可以独立读懂；检索到块之后，模型一次看到相邻的若干行，比较类问题反而更好回答。这和 Excel 记录的合并方式一致。按默认预算 800，原方案用例里 60 行的大表合并成 2 个行块（第 14.3 节）。

**为什么不跨小节合并**。条款式文档里很多小节只有一两句话，一个小节一个块会产生不少碎块。即便如此也不合并，原因有三：

- 与 Markdown 的现状一致。`splitMarkdown` 也是遇到标题就分块，不跨标题合并。
- 引用按小节定位更准。
- 合并之后 `section` 只能写其中一个小节的名字，其余小节的名字从索引文本里消失，按标题检索会漏。

碎块的影响放到第 16 节，在真实语料上看过再决定要不要处理。

**为什么空行不分块**。`splitMarkdown` 遇到空行就结束当前块，因为 Markdown 的空行有结构含义。Word 里的空段落多半是排版留白，没有这个含义（第 5.3 节）。

### 7.3 块的边界长什么样

样例文档（第 14.3 节 G1 用的就是它）：

```
[Title]    XX公司2024年销售报告
[正文]     内部资料 · 2025年1月
[标题1]    第三部分 经营情况
[标题2]    3.1 总体情况
[正文]     2024年公司实现销售总额 900 万元，同比保持增长。各区域的完成情况见下文。
[列表]     华东区域完成年度目标，江苏、浙江两省贡献主要增量。
[列表]     华南区域增速最快，广东一省占比超过六成。
[标题2]    3.2 分省销售
[正文]     各省销售情况如下表所示。
[正文]     表3-1 各省销售额
[表格]     4 列 6 行，含纵向合并、横向合并、备注行
[标题2]    3.3 重点型号
[正文]     表3-2 XJ-200A 技术参数
[表格]     2 列 5 行，键值表
[正文]     设备出现 ERR_4012 时，先检查电源模块，再按《XJ-200 故障代码手册》第 4 节处理。
[标题2]    3.4 审批流程
[图]       嵌入的 Visio 对象
[正文]     图3-1 费用报销审批流程
[正文]     超过 5000 元的报销单需要财务总监审批。
[标题1]    第四部分 附则
[正文]     本报告由财务部编制，自 2025年1月1日 起生效。
```

按预算 800 合并后得到 9 个块：

| # | 类型 | `section` | 覆盖 | 正文 |
|---|---|---|---|---|
| 1 | text | （空，标题之前没有章节） | 块 2 | 内部资料 · 2025年1月 |
| 2 | text | 第三部分 经营情况 / 3.1 总体情况 | 块 5–7 | 三段：概述 + 两个带 `•` 的列表项 |
| 3 | text | 第三部分 经营情况 / 3.2 分省销售 | 块 9–10 | 各省销售情况如下表所示。<br>表3-1 各省销售额 |
| 4 | table_whole | 第三部分 经营情况 / 3.2 分省销售 / 表3-1 各省销售额 | 块 11，第 2–6 行 | 华东：省份 江苏，销售额 100 万元，同比 +5%<br>…（共 5 行） |
| 5 | text | 第三部分 经营情况 / 3.3 重点型号 | 块 13 | 表3-2 XJ-200A 技术参数 |
| 6 | table_whole | 第三部分 经营情况 / 3.3 重点型号 / 表3-2 XJ-200A 技术参数 | 块 14，第 2–5 行 | XJ-200A：额定功率 1500W，额定电压 220V，净重 12.5 kg |
| 7 | text | 第三部分 经营情况 / 3.3 重点型号 | 块 15 | 设备出现 ERR_4012 时，先检查电源模块，… |
| 8 | text | 第三部分 经营情况 / 3.4 审批流程 | 块 18–19 | 图3-1 费用报销审批流程<br>超过 5000 元的报销单需要财务总监审批。 |
| 9 | text | 第四部分 附则 | 块 21 | 本报告由财务部编制，自 2025年1月1日 起生效。 |

从这张表能看出规则的效果：

- 第 3 块是表 1 的引出段落和表题，第 4 块紧跟着是表格本身。回读第 4 块的相邻块，就拿到了引出段落（规则 T3）。
- 第 5 块只有表题一行，是表 2 的上下文。
- 第 7 块里的 `ERR_4012` 会成为精确词（第 7.6 节）。
- 第 1 块是扉页信息，又小又没有章节。这是封面文字的正常形态，无害。

### 7.4 检索前缀

chunk 的 `section` 由 `wordPrefix` 生成：章节路径只取**最近两级**，表格块再接上表标题，用 ` / ` 连接。完整的章节路径留在 `meta.section_path`。

进入索引的文本是 `标题 + 换行 + section + 换行 + 正文`。这是 `ingest.go` 现有的通用写法，Word 不需要特殊处理。以第 4 块为例：

```
XX公司2024年销售报告
第三部分 经营情况 / 3.2 分省销售 / 表3-1 各省销售额
华东：省份 江苏，销售额 100 万元，同比 +5%
华东：省份 浙江，销售额 200 万元
华南：省份 广东，销售额 600 万元，同比 +6%
合计：销售额 900 万元，同比 +5%
注：以上数据为初步统计。
```

**前缀要短**【沿用原方案第 12.1 节】：太长的话，同一张表所有句子的向量都会差不多，反而分不出行。

【调整】原方案把前缀用 `【】` 拼进正文；这里改成用 chunk 的 `title` 和 `section` 两个字段承载。效果相同，但正文保持干净：回读相邻块、引用弹窗展示、精确词提取看到的都是不带前缀的原文。

### 7.5 超长单元的硬切 `cutLong`

从预算位置往回找切点，只在后一段里找：遇到 `。`、`？`、`！`、`；` 或空白就切在那里；一直找到预算的一半还没找到，就按预算硬切。

这与 `splitMarkdown` 切长段落的规则相同。实现时把它从 `splitMarkdown` 里抽出来成为 `cutLong`，两处共用；`splitMarkdown` 的行为不变（切法相同，不影响已有文档的 chunk 划分）。

会超过预算的单元：

| 单元 | 会不会超 | 怎么处理 |
|---|---|---|
| 正文段落 | 常见。合同、说明书的段落动辄上千字 | Go 硬切 |
| 表级摘要 | 列很多时会超 | Python 先尝试短版（第 6.8 节）；仍超则 Go 硬切 |
| `table_whole` | 不会。它受 `SMALL_LIMIT` 约束，而 `SMALL_LIMIT` 不超过预算 | — |
| `table_text` | 不会。Python 已按预算切好（第 6.9 节） | — |
| `table_row` | 极少。一格里有成段的长备注时会超 | Go 硬切 |

### 7.6 精确词

项目为 Excel 开了一条精确匹配通道：chunk 的 `exact_terms` 数组存着记录里的标识符，查询词里的记号与它有交集时，这些 chunk 排在最前面。型号、错误码这类词靠 BM25 的分词不可靠，必须靠这条通道。Word 文档里的产品手册、故障代码表同样需要它。

`wordExactTerms(body)` 取正文里**字母数字混排**的记号：`ERR_4012`、`XJ-200A`、`1500W`、`V2.0.3`。切分用现成的 `codeToken` 正则，查询侧的 `ExactQueryTerms` 不变。

纯数字（`5000`）和纯单词（`ERP`）不算。它们太常见，放进精确通道会让大量 chunk 同时"精确命中"，通道就失去了区分度。口径与 Excel 的 `ExcelIdentifier` 一致：已知的标识符列名，或者字母数字混排的值。

### 7.7 列表项、题注、表题的去向

| 单元角色 | 进哪个块 | 说明 |
|---|---|---|
| 正文、列表项 | 所在小节的文本块 | 列表项带编号标记，与前后段落合并 |
| 表题、图题 | 所在小节的文本块 | 留在正文流里；表题同时进入表格块的 `section` |
| 副标题 | 标题之前的第一个文本块 | |
| 封面文字 | 标题之前的文本块 | 没有章节路径，`section` 为空 |
| 版式表的格子 | 所在小节的文本块 | 第 6.10 节 |

### 7.8 Go 参考代码

> 示意代码，没有编译过。按 `internal/kb` 现有写法给出，落地时以第 7.2 节的规则为准。

```go
// internal/kb/word.go

type WordUnit struct {
	Type        string   `json:"type"`                      // text / table_whole / table_row / table_summary / table_text
	Text        string   `json:"text"`
	Block       int      `json:"block"`                     // 块序号，1 起
	SectionPath []string `json:"section_path"`
	Role        string   `json:"role,omitempty"`            // body / list / caption / subtitle
	TableID     int      `json:"table_id,omitempty"`
	Kind        string   `json:"kind,omitempty"`
	RowStart    int      `json:"row_start,omitempty"`
	RowEnd      int      `json:"row_end,omitempty"`
	NHeader     int      `json:"n_header,omitempty"`
	Caption     string   `json:"caption,omitempty"`
}

type WordDocument struct {
	Version       string        `json:"version"`
	Title         string        `json:"title"`
	Units         []WordUnit    `json:"units"`
	Figures       []WordFigure  `json:"figures"`
	Warnings      []string      `json:"warnings"`
}

type WordFigure struct {
	Index       int      `json:"index"`
	Block       int      `json:"block"`
	Kind        string   `json:"kind"`          // visio / ole / chart / image
	ProgID      string   `json:"prog_id"`
	Part        string   `json:"part"`          // 嵌入对象的包内路径
	Preview     string   `json:"preview"`       // 预览图的包内路径
	Caption     string   `json:"caption"`
	SectionPath []string `json:"section_path"`
}

const wordUnitsVersion = "word-units-v1"
const prefixLevels = 2

// wordPrefix 是进入索引的章节前缀：最近两级章节，表格块再加表标题。
func wordPrefix(path []string, caption string) string {
	if len(path) > prefixLevels {
		path = path[len(path)-prefixLevels:]
	}
	parts := append(slices.Clone(path), nonempty([]string{caption})...)
	return strings.Join(parts, " / ")
}

func splitWord(document Document, version string, units []WordUnit, budget int) []Chunk {
	budget = max(1, budget)
	var chunks []Chunk
	ordinal := 0
	emit := func(ctype, body string, unit WordUnit, meta map[string]any) {
		ordinal++
		meta["source"], meta["type"] = "word", ctype
		chunks = append(chunks, Chunk{
			ID: chunkID(document, version, ordinal), Library: document.Library, Document: document.ID, Version: version,
			Title: document.Title, Section: wordPrefix(unit.SectionPath, unit.Caption), Body: body,
			Ordinal: ordinal, StartLine: unit.Block, EndLine: unit.Block, Meta: meta, exactTerms: wordExactTerms(body),
		})
	}
	var text struct { // 正在合并的文本块
		section string
		first   WordUnit
		roles   []string
		lines   []string
		last    int
		size    int
	}
	var rows struct { // 正在合并的表格行块
		table int
		first WordUnit
		lines []string
		last  int
		size  int
	}
	flushText := func() {
		if len(text.lines) > 0 {
			meta := map[string]any{"section_path": text.first.SectionPath, "roles": text.roles}
			emit("text", strings.Join(text.lines, "\n"), text.first, meta)
			chunks[len(chunks)-1].EndLine = text.last
		}
		text.lines, text.roles, text.size = nil, nil, 0
	}
	flushRows := func() {
		if len(rows.lines) > 0 {
			meta := map[string]any{"section_path": rows.first.SectionPath, "caption": rows.first.Caption,
				"table_id": rows.first.TableID, "kind": rows.first.Kind, "row_start": rows.first.RowStart,
				"row_end": rows.last, "n_header": rows.first.NHeader}
			emit("table_rows", strings.Join(rows.lines, "\n"), rows.first, meta)
		}
		rows.lines, rows.size = nil, 0
	}
	for _, unit := range units {
		length := utf8.RuneCountInString(unit.Text)
		if unit.Type == "text" {
			flushRows()
			section := wordPrefix(unit.SectionPath, "")
			if length > budget { // 规则 L1：超长段落硬切，每段一个块
				flushText()
				for _, part := range cutLong(unit.Text, budget) {
					emit("text", part, unit, map[string]any{"section_path": unit.SectionPath, "roles": []string{unit.Role}})
				}
				continue
			}
			if len(text.lines) > 0 && (text.section != section || text.size+1+length > budget) { // 规则 T1、T2
				flushText()
			}
			if len(text.lines) == 0 {
				text.section, text.first, text.roles = section, unit, nil
			} else {
				text.size++
			}
			text.size += length
			text.lines = append(text.lines, unit.Text)
			text.last = unit.Block
			if !slices.Contains(text.roles, unit.Role) {
				text.roles = append(text.roles, unit.Role)
			}
			continue
		}
		flushText() // 规则 T3：表格是文本块的边界
		if unit.Type == "table_row" { // 规则 R1：同一张表的连续行按预算合并
			if len(rows.lines) > 0 && (rows.table != unit.TableID || rows.size+1+length > budget) {
				flushRows()
			}
			if len(rows.lines) == 0 {
				rows.table, rows.first = unit.TableID, unit
			} else {
				rows.size++
			}
			rows.size += length
			rows.lines = append(rows.lines, unit.Text)
			rows.last = unit.RowEnd
			continue
		}
		flushRows() // 规则 R2：整表、摘要、表单文本一个单元一个块；超长时按规则 L1 硬切
		meta := map[string]any{"section_path": unit.SectionPath, "caption": unit.Caption, "table_id": unit.TableID,
			"kind": unit.Kind, "row_start": unit.RowStart, "row_end": unit.RowEnd, "n_header": unit.NHeader}
		for _, part := range cutLong(unit.Text, budget) {
			emit(unit.Type, part, unit, meta)
		}
	}
	flushText()
	flushRows()
	return chunks
}

// cutLong 把超过预算的文字按句读切开，规则同 splitMarkdown：从预算位置往回，在后半段里找
// 空白或 。？！；，找不到就按预算硬切。
func cutLong(text string, budget int) []string {
	var parts []string
	body := []rune(text)
	for len(body) > 0 {
		cut := min(len(body), budget)
		if cut < len(body) {
			for i := cut - 1; i > cut/2; i-- {
				if unicode.IsSpace(body[i]) || strings.ContainsRune("。？！；", body[i]) {
					cut = i + 1
					break
				}
			}
		}
		if part := strings.TrimSpace(string(body[:cut])); part != "" {
			parts = append(parts, part)
		}
		body = body[cut:]
	}
	return parts
}

// wordExactTerms 取正文里字母数字混排的记号（型号、错误码）。纯数字、纯单词不算。
func wordExactTerms(body string) []string {
	var terms []string
	for _, token := range codeToken.FindAllString(strings.ToLower(body), -1) {
		digits, letters := false, false
		for _, r := range token {
			digits, letters = digits || unicode.IsDigit(r), letters || unicode.IsLetter(r)
		}
		if digits && letters && len(token) <= 128 && !slices.Contains(terms, token) {
			terms = append(terms, token)
		}
	}
	return terms
}
```

落地时要动的现有代码：

- `Chunk` 增加 `Meta map[string]any`（`json:"meta,omitempty"`）。
- `splitMarkdown` 里切长段落的那段循环换成调用 `cutLong`。
- `Publish` 写入 `meta`，`scanChunk` 读出 `meta`（第 9.3 节）。

## 8. Python DocReader 接口

### 8.1 命令

Go 通过子进程调用 Python，文件字节走标准输入，结果走标准输出。现有方式不变。

| 命令行参数 | 标准输入 | 标准输出 | 用途 |
|---|---|---|---|
| `.xlsx` 或 `.xls`，表头行号 | 工作簿字节 | JSON：记录数组 | 现状，不变 |
| `convert` | `.doc` 的字节 | docx 的字节 | 第 3 节的转换 |
| `.docx units <chunk_runes>` | docx 字节 | JSON：`WordDocument` | 解析整篇，入库时调用 |
| `.docx table <table_id>` | docx 字节 | JSON：一张表的结构 | 引用弹窗"查看原表"时调用 |
| `.docx visio` | docx 字节 | JSON：Visio 解析结果数组 | 第 11 节 |

`convert` 单独成一个命令，而不是并进 `.docx units`：转换是纯粹的字节到字节，Word 解析器只需要认识 docx；Go 拿到转换结果后还要把它存进 `kb_word_files`，走标准输出比塞进 JSON 再编码干净。

Visio 也单独成一个命令，理由见第 11.3 节：单元解析不依赖 Visio 库。

### 8.2 退出码

| 退出码 | 含义 | Go 侧的映射 |
|---|---|---|
| 0 | 成功 | — |
| 1 | 文档无效：不是 Word 文档、已损坏、超过限制 | `ErrInvalidWord`，HTTP 422 |
| 2 | 依赖缺失：Python 包没装，或者转换时找不到 LibreOffice | `ErrDocreaderMissing`，HTTP 503 |
| 3 | 转换失败或超时 | `ErrWordConversion`，HTTP 422，带上原因 |

Excel 路径保持现状（只有退出码 1 有专门映射）。Visio 解析失败不占用退出码，它在 JSON 里以每张图的 `status` 表达，不影响正文入库。

### 8.3 `units` 的输出

```json
{
  "version": "word-units-v1",
  "title": "XX公司2024年销售报告",
  "property_title": "",
  "units": [ … ],
  "tables": [
    {"table_id": 1, "block": 11, "kind": "data", "n_header": 1, "rows": 6, "cols": 4, "nested": 0}
  ],
  "figures": [ … ],
  "warnings": ["表格 8 没有内容"]
}
```

| 字段 | 含义 |
|---|---|
| `version` | 单元协议的版本号。Go 校验它等于自己认识的版本，不等就报错。升级了解析器而两端没同步时，这能避免悄悄产出格式不对的 chunk |
| `title` | 文档内的标题：第一个 `Title` 样式的段落（第 5.3 节）。只作诊断，chunk 的 `title` 用调用方给的 |
| `property_title` | 文档属性里的标题。同上 |
| `units` | 第 2.1 节 |
| `tables` | 每张表的概要，诊断用：`kind`（含 `layout`、`empty`）、行数、列数、嵌套表数量 |
| `figures` | 第 5.7 节 |
| `warnings` | 人能读的提示 |

`table` 的输出是第 10.4 节的结构。

### 8.4 限制

| 限制 | 值 | 说明 |
|---|---|---|
| 上传大小 | 32 MiB | Go 侧常量 `MaxWordBytes`。带图的 Word 文档比工作簿大，不能沿用 Excel 的 16 MiB |
| ZIP 展开后的体积 | 256 MiB 以内 | 防 ZIP 炸弹。打开包之后先看条目清单，再读内容，与 Excel 解析的写法一致 |
| ZIP 条目数 | 10,000 以内 | 同上 |
| 全文文字量 | 8 MiB 以内 | `MAX_TEXT`，与 Excel 一致 |
| 表格数量 | 20,000 以内 | `MAX_TABLES` |

超限时以退出码 1 结束，提示里写明是哪一项。

### 8.5 XML 安全

python-docx 1.2.0 不使用 `defusedxml`。它解析正文 XML 用的是 lxml 的 `XMLParser(resolve_entities=False)`，实体引用不被展开；不联网、不加载外部 DTD 这些取 lxml 的默认值。`requirements.txt` 里的 `defusedxml` 保留，不影响 Word 路径。防 XXE 主要靠两条：展开体积限制（第 8.4 节），以及 DocReader 本来就是独立的低权限子进程。

### 8.6 `__main__.py` 的分发

```python
def main():
    args = sys.argv[1:]
    if args[:1] == ["convert"]:
        sys.stdout.buffer.write(convert_doc(read(MAX_BYTES)))          # 第 3 节；找不到 LibreOffice → 退出码 2，失败 → 3
        return
    extension = args[0]
    payload = read(MAX_BYTES)
    if extension == ".docx":
        mode = args[1] if len(args) > 1 else "units"
        if mode == "units":
            result = parse_document(payload, int(args[2]))             # parsers/word.py
        elif mode == "table":
            result = table_structure(Document(io.BytesIO(payload)), int(args[2]))
        elif mode == "visio":
            result = parse_visio(payload)                              # parsers/visio.py
        else:
            raise ValueError("unknown mode")
        sys.stdout.buffer.write(json.dumps(result, ensure_ascii=False).encode("utf-8"))
        return
    records = PARSERS[extension]().parse(payload, extension, int(args[1]))   # Excel，现状
    sys.stdout.buffer.write(json.dumps(records, ensure_ascii=False).encode("utf-8"))
```

错误出口保持现有的写法：`ImportError` 打印 `DocReader dependency unavailable` 并以 2 退出；其余异常以 1 退出，说明写到标准错误。转换命令把超时和失败归到 3。

## 9. Go 服务接入

### 9.1 类型

```go
// internal/kb/word.go

const MaxWordBytes = 32 << 20

var (
	ErrInvalidWord      = errors.New("invalid Word document")
	ErrWordConversion   = errors.New("could not convert the legacy Word document")
	ErrDocreaderMissing = errors.New("a document processing dependency is unavailable")
)

type WordFile struct {
	Filename string
	Content  []byte
}

func IsWord(filename string) bool {
	ext := strings.ToLower(filepath.Ext(filename))
	return ext == ".docx" || ext == ".doc"
}

// needsConversion 按文件头判断是不是 OLE 复合文档，不看扩展名。
func needsConversion(content []byte) bool {
	return len(content) >= 4 && bytes.Equal(content[:4], []byte{0xD0, 0xCF, 0x11, 0xE0})
}
```

`kb.Document` 增加 `Word *WordFile`。`internal/docreader` 的接口扩展为：

```go
type Reader struct{ Dir string }

// Convert 把 .doc 转成 .docx。
func (r Reader) Convert(ctx context.Context, content []byte) ([]byte, error)
// ParseWord 解析 docx，产出单元。budget 是 knowledge.chunk_runes。
func (r Reader) ParseWord(ctx context.Context, docx []byte, budget int) (kb.WordDocument, error)
// WordTable 取一张表的结构，给引用回看用。
func (r Reader) WordTable(ctx context.Context, docx []byte, tableID int) (kb.TableStructure, error)
// ParseVisio 解析文档里嵌入的 Visio 图（第 11 节）。
func (r Reader) ParseVisio(ctx context.Context, docx []byte) ([]kb.Flowchart, error)
```

`kb.Service` 的 `DocReader` 字段类型从 `WorkbookParser` 扩成同时包含以上方法的接口。

### 9.2 入库分支

`Ingest` 现在按"有 `Workbook` 走 Excel，否则走 Markdown"分流。改成三分支，Word 分支与 Excel 分支对称：

1. 校验：扩展名是 `.docx` 或 `.doc`，内容非空且不超过 `MaxWordBytes`，没有生成问题（`Questions` 与 Excel 一样不支持）。不满足返回 `ErrInvalidWord`。
2. 索引要求：**与 Markdown 相同**，知识库启用了关键词或向量索引之一即可。Excel 要求两者都启用；Word 不沿用这个限制，因为 Word 文档和 Markdown 是同一类内容，纯文本块在只有一种索引的知识库里也能用。
3. 需要转换时先调用 `Convert`，得到的 docx 记在 `WordFile` 上留待保存。
4. 调用 `ParseWord`，校验 `Version`。
5. 版本指纹：

   ```
   word-v1 ⇥ 文档标题 ⇥ 文件名 ⇥ chunk_runes ⇥ 单元协议版本 ⇥ 上传字节的指纹
   ```

   与 Excel 的写法对称。上传字节不变则版本不变，重新上传同一份文件会复用已有版本。单元协议版本进指纹，是为了解析器升级后重新上传能产生新版本，而不是被旧版本的去重挡住。
6. `splitWord` 得到 chunk。一个都没有时返回 `ErrInvalidWord`（文档没有可索引的内容）。
7. 索引文本沿用通用写法：`标题 + 章节 + 正文`。精确词来自 chunk 的 `exactTerms`。
8. `Publish` 在同一个事务里写入 chunk、索引行和 `kb_word_files`。
9. 事务提交之后，如果有 Visio 解析结果，调用 `FlowSink.Publish`（第 11.10 节）。

`IngestResult` 增加一个报告字段，把解析的概况带回给调用方：

```go
type WordReport struct {
	Format   string   `json:"format"`                 // docx 或 doc（后者表示做过转换）
	Tables   int      `json:"tables"`
	Warnings []string `json:"warnings,omitempty"`
	Flows    *FlowReport `json:"flows,omitempty"`     // Visio：解析、回退、失败各几张
}
```

### 9.3 存储

```sql
-- 原文件按版本保存，结构与 kb_workbooks 对称。docx 为空表示上传的就是 docx。
CREATE TABLE IF NOT EXISTS kb_word_files (
    tenant_id text NOT NULL,
    library_id text NOT NULL,
    document_id text NOT NULL,
    version text NOT NULL,
    filename text NOT NULL,
    content bytea NOT NULL,
    docx bytea,
    PRIMARY KEY (tenant_id, library_id, document_id, version),
    FOREIGN KEY (tenant_id, library_id, document_id) REFERENCES kb_documents (tenant_id, library_id, id) ON DELETE CASCADE
);

-- Word 的块把类型、表号、行号等放在 meta 里，不再为每种来源各加几列。
ALTER TABLE kb_chunks ADD COLUMN IF NOT EXISTS meta jsonb NOT NULL DEFAULT '{}';
```

`meta` 用 `jsonb` 而不是像 Excel 那样加专用列：Word 需要的字段多，而且 Excel 的 `sheet` 列在代码里兼任"是不是工作表块"的标记，Word 不能占用它。Markdown 和 Excel 的块 `meta` 为空对象，读写代码不用区分。

`Repository` 接口增加两个方法：

```go
// WordFile 按块找到所属版本的文件，作用同 Workbook。
WordFile(context.Context, Scope, Chunk) (WordFile, error)
// Table 取同一文档版本、同一张表的全部块，按序号排列，供整表回读。
Table(context.Context, Scope, Chunk) ([]Chunk, error)
```

`Table` 的查询条件在现有的范围条件（租户、知识库、当前版本）之上加一条：`c.meta->>'table_id' = <表号的文本>`。

### 9.4 HTTP

| 方法与路径 | 请求 | 响应 | 说明 |
|---|---|---|---|
| `PUT /api/knowledge-bases/{library}/word-files/{document}` | multipart，字段 `file` | `IngestResult` | 上传并建立索引。与 Excel 上传对称，没有表头行号 |
| `GET /api/citations/{id}?view=table` | — | 表结构 JSON | 引用弹窗"查看原表" |
| `GET /api/citations/{id}?view=download` | — | 原文件字节 | `Content-Disposition` 带保存的文件名 |

`GET /api/citations/{id}` 不带 `view` 时返回 chunk，Word 的块多了 `meta` 字段。现有代码只在 `chunk.Sheet != ""` 时处理 `view` 参数，改成 `Sheet` 非空或 `meta.source == "word"` 时处理。

状态码：

| 场景 | 码 | 提示 |
|---|---|---|
| 文件超过 32 MiB | 413 | Word 文档不得超过 32 MiB。 |
| 不是 Word 文档、已损坏、超过解析限制、没有可索引内容 | 422 | 无法解析 Word 文档，或文档没有可索引的内容。 |
| `.doc` 转换失败或超时 | 422 | 无法把 .doc 转换成 .docx，附原因 |
| Python 依赖或 LibreOffice 缺失 | 503 | 处理 Word 文档所需的组件不可用。 |
| 回看原表时表号对不上 | 404 | 无法核对原表位置。 |

失败时当前版本不变，与 Excel 一致。

### 9.5 页面

- **导入**：在"导入 Excel"旁边加"导入 Word"，只有文件选择框和知识库下拉。文档 ID 的生成方式与 Excel 相同：`"word-" + 文件名（NFC）的 SHA-256`，同一知识库里重新上传同名文件会更新该文档。文档标题取文件名去掉扩展名。Excel 上传现在用的是带扩展名的文件名；Word 的标题会进入每个块的索引文本，带着扩展名没有意义，所以去掉。
- **引用弹窗的位置文案**：

| 块类型 | 文案 | 附加按钮 |
|---|---|---|
| 正文 | 章节 | 下载原文件 |
| 表格 | 章节 · 第 `row_start`–`row_end` 行 | 查看原表、下载原文件 |

  Excel 现有的"工作表「7月」 · 第 5 行"是同一种写法。Markdown 的"原文第 x–y 行"对 Word 没有意义——Word 没有行号，块序号也对应不到用户看到的东西，所以不显示。
- **查看原表**：按第 10.4 节的结构用 DOM 接口拼 `<table>`，设置 `rowSpan`、`colSpan`，给 `row_start` 到 `row_end` 的行加高亮。不要用 `innerHTML`：页面的内容安全策略没有放开内联脚本，而且这是一条把文档内容渲染进页面的路径，走 `textContent` 最稳妥。

### 9.6 语料清单

`seed` 命令的清单接受 `.doc` 和 `.docx`：`corpus.Ingest` 里按扩展名把文件装进 `item.Word`。清单里的 `title` 本来就是必填，正好作为 chunk 的标题。`testdata/knowledge/` 下增加一份合成 docx，覆盖正文、列表和一张带合并单元格的表，供集成测试使用。

### 9.7 配置

```yaml
docreader:
  soffice: ""            # LibreOffice 可执行文件路径（soffice 或 soffice.exe）。为空时拒绝 .doc
  timeout: 120s          # 转换与解析各自的超时

flow:
  enabled: false         # 是否解析嵌入的 Visio 图
  fallback: false        # 解析不了时是否回退到预览图 + VLM
```

| 环境变量 | 用途 |
|---|---|
| `SK_SOFFICE` | 覆盖 `docreader.soffice` |
| `SK_DOCREADER_PYTHON`、`SK_DOCREADER_DIR` | 现状，不变 |

回看原表的超时单独设为 20 秒。它在用户点击引用时同步执行，必须比入库快；`table` 模式找到目标表就停止遍历，通常远低于这个数。

### 9.8 失败语义

| 在哪一步失败 | 结果 |
|---|---|
| 校验、转换、解析、切块 | 整次上传失败，不写任何数据，当前版本不变 |
| 向量化失败 | 同上，事务尚未开始 |
| 发布事务失败 | 回滚，当前版本不变 |
| `FlowSink.Publish` 失败 | **不影响**已发布的 chunk。图数据库不在 Postgres 事务里，无法一起回滚；失败记入结果与日志，重新上传同一文档会重试 |

## 10. 检索、回读与引用

### 10.1 检索路径不变

Word 的 chunk 进入与 Markdown、Excel 相同的混合检索：向量（HNSW 余弦）+ 关键词（BM25，中文分词）+ 精确词，RRF 融合，MMR 去重排序。Word 不需要新的检索分支。

与原方案第 15.2 节的两处不同【调整】：

| 原方案 | 本方案 | 原因 |
|---|---|---|
| 向量 + BM25 混合后用 rerank 模型排序 | 不加 rerank | 项目现在没有 rerank，三条来源共用一条检索链路。要加也应该整体加，不是为 Word 单独加 |
| 按 `table_id` 去重后交给模型 | 不按表去重 | MMR 已经抑制相似结果。同一张表的多行命中往往正是回答需要的内容，按表去重会把它们砍成一行 |

"整表"的需求改由整表回读承接（第 10.3 节）。

### 10.2 给模型的证据

`search_knowledge` 和 `read_document` 返回的证据增加四个字段，取自 `meta`：

| 字段 | 取值 | 模型据此做什么 |
|---|---|---|
| `kind` | `text` / `table` / `table_summary` | 认出这是表格内容还是摘要 |
| `table` | 表号 | 知道两块是不是同一张表 |
| `row_start`、`row_end` | 行号 | 报告出处 |

`meta.type` 到 `kind` 的映射：`text` → `text`；`table_whole`、`table_rows`、`table_text` → `table`；`table_summary` → `table_summary`。

原方案要求"摘要只用于检索，不用于回答"。在这个项目里，模型看到 `kind: table_summary` 就知道手里只有摘要，应当回读整表再回答。

### 10.3 整表回读

`read_document` 增加一个可选参数 `table`（布尔，默认 `false`）。传入片段 ID 并把 `table` 设为 `true` 时，返回这张表的全部块，按序号排列：摘要、各行块、表单文本。

- 实现是第 9.3 节的 `Repository.Table`。
- 结果受工具输出预算（`agent.tool_output_runes`，默认 24,000）约束。超出的部分被截断并置 `truncated: true`，模型会看到这个标记。
- 相邻回读（`context` 参数）不变。对大表的行块，前后相邻的块就是相邻的行块和摘要，对应原方案"表头 + 命中行 + 相邻几行"。

### 10.4 引用弹窗的"查看原表"

`?view=table` 调用第 8.1 节的 `table` 模式，Python 找到目标表后返回：

```json
{
  "table_id": 1, "kind": "data", "n_header": 1,
  "headers": ["大区", "省份", "销售额（万元）", "同比"],
  "cells": [
    [{"text": "大区", "colspan": 1, "rowspan": 1}, {"text": "省份", "colspan": 1, "rowspan": 1},
     {"text": "销售额（万元）", "colspan": 1, "rowspan": 1}, {"text": "同比", "colspan": 1, "rowspan": 1}],
    [{"text": "华东", "colspan": 1, "rowspan": 2}, {"text": "江苏", "colspan": 1, "rowspan": 1},
     {"text": "100", "colspan": 1, "rowspan": 1}, {"text": "+5%", "colspan": 1, "rowspan": 1}],
    [{"text": "浙江", "colspan": 1, "rowspan": 1}, {"text": "200", "colspan": 1, "rowspan": 1}, {"text": "-", "colspan": 1, "rowspan": 1}],
    …
    [{"text": "合计", "colspan": 2, "rowspan": 1}, {"text": "900", "colspan": 1, "rowspan": 1}, {"text": "+5%", "colspan": 1, "rowspan": 1}],
    [{"text": "注：以上数据为初步统计。", "colspan": 4, "rowspan": 1}]
  ],
  "grid": [["大区", "省份", "销售额（万元）", "同比"], …],
  "markdown": "| 大区 | 省份 | 销售额（万元） | 同比 |\n| --- | --- | --- | --- |\n…"
}
```

`cells` 保留原始的合并关系（纵向合并的延续格不在里面），页面上看到的就是原表的样子。`grid` 是补全合并之后的网格，`markdown` 由它渲染，两者给调试用。

回看用的是重新解析，不是入库时存下的结构。与 Excel 的 `Worksheet` 相同：原文件按版本保存着，打开引用时现算，存储不随表格数量膨胀。行号与入库时的解析来自同一份代码，高亮的位置与 chunk 的行范围一定对得上。

### 10.5 提示词

`search.txt` 加一句：

> Word 表格的每一行自带列名和单位。命中单行而问题涉及整表时，用 `read_document` 的 `table` 参数读整表。

`read.txt` 加一句：

> 表格片段带 `kind`、`table` 和行号。需要对比多行、看合计或确认表头时，传入片段 ID 并把 `table` 设为 `true`，一次读回整张表。`kind` 为 `table_summary` 时手里只有摘要，回答前先读整表。

`system.txt` 不用改。

### 10.6 与原方案回溯规则的对应

| 原方案第 15.2 节 | 本方案 |
|---|---|
| 命中 `table_whole`，交给模型该表的 Markdown | chunk 正文就是整表的行句 |
| 命中 `table_row`（小表、两列表、实体表），交给模型该表 Markdown | 小表本来就是整表一个块；两列表逐行、实体表的行块需要时用 `table` 回读 |
| 命中 `table_row`（大表），交给模型表头 + 命中行 + 相邻几行 | 行句自带列名和单位，不必另加表头；相邻行用 `context` 回读，整表用 `table` 回读 |
| 命中 `table_summary`，大表给 Markdown，不规则表单给 HTML | 模型看到 `kind: table_summary` 后用 `table` 回读，拿到行句或表单的逐行文本 |
| 同一张表命中多行，或问题是聚合类，给整表 | `table` 回读 |
| 不要把没有表头的数据行交给模型 | 行句自带列名和单位，天然满足 |
| 聚合、筛选类问题走结构化路线 | 不在本期范围，同原方案 |

## 11. 内嵌 Visio 图

这一节合并《Word 内嵌 Visio 图处理方案》。目标是：把 docx 里嵌入的 Visio 图解析成流程图方案（PDF 流程图那条链路）能入库的 JSON，连接方向来自源文件而不是推断。

**核心原则**【沿用】：

- **解析层独立，JSON 之后公用。** Word 内嵌 Visio 的解析与 PDF 流程图路径不共享代码，唯一对接点是 JSON 的结构。
- **方向来自源文件，不来自推断。** 每条边的方向读自 XML，`direction_verified` 记为 `xml`。
- **回退是降级，不是默认。** 回退到"预览图 + VLM"只在解析不了时发生，必须留下降级标记和日志。
- **形状类型映射表是渐进完善的。** 按实际模板逐步补充，认不出的形状标 `unknown`，进入复核清单。

### 11.1 定位：按正文里的位置，不是扫目录

docx 是 ZIP 包。Word 页面上显示的图是预览快照（`word/media/` 下的 WMF、EMF 或 PNG），真正的结构化数据在嵌入部件里（通常在 `word/embeddings/` 下）。【沿用原方案的原理说明】

【调整】原方案的做法是扫描 `word/embeddings/` 目录，按扩展名挑出 Visio 文件。改成从正文出发：第 5.7 节已经把每个 `w:object` 的位置、程序标识和部件路径登记在 `figures` 里，Visio 分支直接用这份清单。好处：

- 知道每张图在哪一章、图题是什么、在哪一段。这些是溯源信息，也可以给流程图节点补充上下文。
- 能识别 `.bin` 形态的 Visio 对象（第 11.2 节）。
- 能发现孤儿部件：目录里有、正文里没有对应对象的文件。它们在文档里看不见，本期不解析，记入警告。

### 11.2 形态识别

| 部件 | 来历 | 处理 |
|---|---|---|
| `….vsdx` | 新版 Word 直接插入的 Visio 图 | 解析（第 11.4 节） |
| `….vsd` | 老版本 Visio 对象 | 回退（第 11.9 节） |
| `….vdx` | Visio 2003–2010 的 XML 绘图格式 | 回退 |
| `oleObjectN.bin`，程序标识以 `Visio.` 开头 | 预期是 LibreOffice 从 `.doc` 转换后的形态：OLE 复合文档里包着 Visio 数据。**待验证**，见下文 | 回退 |
| 其他程序标识的 `w:object` | 嵌入的 Excel、PDF 等 | 不是 Visio，忽略 |

【调整】原方案只认 `.vsdx`、`.vsd`、`.vdx` 三个扩展名。改成**先看程序标识，再看扩展名**：程序标识以 `Visio.` 开头的才算 Visio 图，然后按扩展名决定解析还是回退。

这样改的直接理由是 `.doc`：LibreOffice 导出它不原生支持的外部对象时，通常写成 `oleObjectN.bin`，而不是 `.vsd`。如果确实如此，按扩展名筛选会把 `.doc` 里的 Visio 图整个漏掉。**这一点成稿时没有验证**（本机没有 LibreOffice），原方案也只说了"嵌入的 OLE 对象通常能保留"，没有说保留成什么形态。落地第 6 步先做一个试验：拿一份嵌入 Visio 的 `.doc` 转换一次，看 `word/embeddings/` 里出现的是什么，再决定 `.bin` 这一行怎么处理。

【调整】原方案把 `libvisio-ng` 列为 `.vsd` 的备选解析库。libvisio 是 C++ 库，没有官方的 Python 绑定，Python 写的 DocReader 用不上，不再列为备选。`.vsd` 本期一律回退。

### 11.3 解析库的事实核查

原方案首选 `vsdxkit`。落地前核实了这个库的发行情况，结论直接影响怎么写代码：

| 已发布的版本 | 发布日期 | 要求的 Python | **导入名** | 读取用的接口 |
|---|---|---|---|---|
| 0.7.1、0.8.0 | 2026-09-13 | 3.10 及以上 | **`vsdx`** | `vsdx.VisioFile(路径)`、`page.connects`、`Connect.from_id` / `to_id` / `from_rel`、`Container.find(page)` 的 `lanes`、`lane_of` |
| 0.10.0、0.11.0、0.12.0 | 2026-10 | **3.15 及以上** | `vsdxkit` | `from vsdxkit.document import Document`、`page.connectors`、`page.require_swimlanes()` 的 `lanes`、`lane_for(shape)` |

另外两点：

- PyPI 主页上的 README 描述的是**尚未发布**的 1.0 接口，它自己写明"为 0.x 写的代码不能原样运行"。
- 0.8.0 的包说明写得很清楚："分发名是 vsdxkit，导入名保持 vsdx，这样针对它所源自的库写的代码仍然可用"。它是 `dave-howard/vsdx` 的分支。

这对实施意味着：

1. **原方案第 5.2 节的示例代码不能照抄。** 逐项对照：
   - `from vsdxkit.document import Document`：只对应 0.10 以后、需要 Python 3.15 的版本。
   - `shape.swimlane_name`：两个版本里都没有。
   - `page.swimlanes`：0.8.0 里没有；0.12.0 里有同名属性，但返回的是泳道图对象（`SwimlaneDiagram | None`），不是原方案用法里的泳道列表。
   - `page.connectors`：0.8.0 里没有，对应的是 `page.connects`，而且每一项是一条连接记录，不是连接线；0.12.0 里有 `page.connectors`，给出的是连接线对象。
   - `connector.from_id`、`connector.to_id` 当作边的两端：这两个属性属于连接记录，不属于连接线（第 11.5 节）。
2. **服务端的 Python 是 3.10–3.14 时，固定 `vsdxkit==0.8.0`**，按导入名 `vsdx` 写代码。第 11.4 节的代码按这个版本的接口写，接口名逐一对照安装后的源码核过。
3. **把库的调用收在一个适配模块里**，对外只暴露"每页的形状、连接、泳道"三个列表。库升级或更换时只改这一处。这也是 Visio 解析独立成一个 DocReader 命令的原因：基础 Word 链路不依赖它，必要时可以用另一个解释器运行这一个命令。
4. 0.8.0 的 `VisioFile` 只接受文件路径，不接受字节流。把提取出的部件写到临时文件，用完删除。

> 以上是读库的源码和 PyPI 元数据得出的。**没有用真实的 `.vsdx` 文件跑过解析**，第 11.4 节的代码是按接口写的草案，落地第一步是拿几份真实文件验证。

### 11.4 解析 `.vsdx`（按 0.8.0 的接口）

> 草案代码，未经真实文件验证。

```python
# docreader/parsers/visio.py
import vsdx
from vsdx import Container

STRUCTURAL = ('CFF Container', 'Swimlane', 'Phase', 'Separator')   # 泳道图的结构形状，不是流程节点


def read_vsdx(path):
    """.vsdx → 每一页一个 {nodes, edges, lanes, dangling_connectors}。只读，不保存。"""
    pages = []
    with vsdx.VisioFile(path) as vis:
        for page in vis.pages:
            shapes = {s.ID: s for s in page.all_shapes if s.ID}
            connector_ids = {c.from_id for c in page.connects}
            container = Container.find(page)                  # 不是泳道图时为 None
            lanes = []
            for order, lane in enumerate(container.lanes, 1) if container else []:
                heading = Container.lane_heading(lane)
                lanes.append({'id': lane.ID, 'name': (heading or lane).text.strip(), 'order': order})
            lane_names = {lane['id']: lane['name'] for lane in lanes}

            nodes = []
            for shape in page.child_shapes:                   # 页面的顶层形状
                name = (shape.shape_name or '').strip()
                if shape.ID in connector_ids or shape.cell_value('OneD') == '1' or name.startswith(STRUCTURAL):
                    continue                                  # 连接线、泳道结构，不是节点
                text = shape.text.strip() or group_text(shape)
                if not text:
                    continue
                lane = container.lane_of(shape) if container else None
                nodes.append({'id': shape.ID, 'name': text, 'type': classify_shape_type(shape),
                              'lane': lane_names.get(lane.ID) if lane else None, 'description': '',
                              'vsdx_shape_ref': shape.ID})

            ends = {}                                         # 连接线 ID → {'BeginX': 起点粘到的形状, 'EndX': 终点粘到的形状}
            for c in page.connects:
                if c.from_rel in ('BeginX', 'EndX'):
                    ends.setdefault(c.from_id, {})[c.from_rel] = c.to_id
            edges, dangling = [], []
            for connector_id, end in ends.items():
                if 'BeginX' not in end or 'EndX' not in end:
                    dangling.append(connector_id)             # 只粘了一端，不成边
                    continue
                label = shapes[connector_id].text.strip() if connector_id in shapes else ''
                edges.append({'source': end['BeginX'], 'target': end['EndX'],
                              'condition': label or None, 'is_default': None})
            pages.append({'nodes': nodes, 'edges': edges, 'lanes': lanes, 'dangling_connectors': dangling})
    return pages


def group_text(shape):
    """分组形状取组内第一个带文字的子形状。"""
    return next((child.text.strip() for child in shape.child_shapes if child.text.strip()), '')
```

一个嵌入的 Visio 文件可能有多页。每一页当一个独立的流程图，页序号记进溯源字段。

### 11.5 连接方向：由两条记录拼出一条边

Visio 的连接信息是一行行的**连接记录**，每条记录描述"连接线的哪一端粘在哪个形状上"：

| 属性 | 含义 |
|---|---|
| `FromSheet` | 连接线自己 |
| `FromCell` | 连接线的哪一端：`BeginX` 是起点，`EndX` 是终点 |
| `ToSheet` | 这一端粘到的形状 |

所以一条有向边要由两条记录拼出来：**起点端那条记录的 `ToSheet` 是源节点，终点端那条记录的 `ToSheet` 是目标节点**。

【调整】原方案的示例是这样写的：

```python
for connector in page.connectors:
    edges.append({"source": connector.from_id, "target": connector.to_id, …})
```

两个已发布的版本里，`from_id` 都是**连接线自己的形状 ID**，`to_id` 是它粘到的形状。0.8.0 的 `vsdx/connectors.py` 和 0.12.0 的 `vsdxkit/_connectors.py` 里，这三个属性的说明文字完全相同。照示例写出来的边，源节点全是连接线，方向全错。原方案"方向来自 XML"的判断本身没有问题，只是取值的字段用反了。

只粘了一端的连接线不成边，记入 `dangling_connectors`。

连接线上的文字（"是"、"否"、"金额 > 5000"）是边的 `condition`。`.vsdx` 没有默认分支的显式标记，`is_default` 记 `null`，不强猜。【沿用】

### 11.6 形状类型映射

`classify_shape_type(shape)` 把 Visio 的形状对应到流程图方案的节点类型。先查形状的主形状（Master）名称，查不到再用连接关系推断。

**主形状名称映射表**（按实际模板逐步补充）：

| Visio 主形状（常见名称） | `type` |
|---|---|
| 流程、Process、子流程、Subprocess、步骤 | `task` |
| 判定、Decision、判断 | `exclusiveGateway` |
| 开始/结束、Start/End、终止、Terminator | 按连接关系区分：`startEvent` 或 `endEvent` |
| 文档、数据、数据库、卡片、预定义流程 | `task` |
| 连接线、动态连接线 | 不是节点，是边 |
| 泳道容器、阶段、分隔线 | 不是节点（已在第 11.4 节排除） |
| 其余 | `unknown` |

**"开始/结束"怎么区分**：Visio 的"开始/结束"是同一个主形状，只能靠连接关系——只有出边的是 `startEvent`，只有入边的是 `endEvent`，两者都有或都没有的记 `task`。

**按连接关系的兜底**：没有命中映射表、而出边不少于 2 条的形状，多半是分支点，记 `exclusiveGateway`。这是一条推断，`report` 里单列出来备查。

`unknown` 的节点照常入库，同时把形状 ID 写进 `report.unknown_shapes`，进入人工复核清单。【沿用】

### 11.7 泳道

Visio 的跨职能流程图（泳道图）里，泳道成员关系是**几何关系**：形状属于它的中心点落在哪条泳道的竖带里，没有单独的成员字段。【沿用原方案的说明】

0.8.0 已经封装了这件事：`Container.find(page)` 找到泳道容器，`lanes` 按视觉顺序给出泳道，`lane_of(shape)` 给出形状所在的泳道，泳道的名称在它的标题子形状上。

节点 JSON 里的 `lane` 写**泳道名称**（如"财务部"），与流程图方案的写法一致；`lanes` 数组另记泳道的 ID、名称和顺序。入库时由流程图方案建 `(:FlowNode)-[:IN_LANE]->(:Lane)`。

不是泳道图的流程图没有 `lanes`，节点的 `lane` 为 `null`。

### 11.8 校验

合并了流程图方案的入库前校验和原方案为 Visio 增加的规则。校验不过的 JSON 不入库，转为回退。

| # | 规则 | 来源 | 不满足时 |
|---|---|---|---|
| 1 | 每个节点必须有 `id`、`name`、`type` | 流程图方案 | 不入库 |
| 2 | 每条边的 `source`、`target` 必须在节点列表里 | 流程图方案 | 不入库 |
| 3 | 网关节点的出边必须有 `condition`，或明确标记 `is_default` 为 `true` | 流程图方案 | 不入库 |
| 4 | 同一页里节点 `id` 不重复 | 流程图方案 | 不入库 |
| 5 | 边的方向带 `direction_verified` 字段 | 流程图方案 | 不入库 |
| 6 | `direction_verified` 固定为 `xml`，不允许被覆盖成 `vlm` | Visio 方案 | 不入库 |
| 7 | 每个节点带 `vsdx_shape_ref`（来源文件名和形状 ID） | Visio 方案 | 不入库 |
| 8 | 节点的 `lane` 允许为空，但记告警 | Visio 方案（放宽了流程图方案的"lane 必填"） | 入库，写报告 |
| 9 | 只粘了一端的连接线、`unknown` 类型的节点、按连接关系推断的类型 | 新增 | 入库，写报告 |

第 8 条是两份原文档之间的一处出入：流程图方案要求每个节点必须有 `lane`，Visio 方案允许为空但告警。按 Visio 方案执行——不是每张 Visio 流程图都有泳道，硬要求 `lane` 会让无泳道的图全部被拒。

### 11.9 回退

**触发条件**【沿用并补充】：

- 部件不是 `.vsdx`（`.vsd`、`.vdx`、`.bin`）。
- `.doc` 转换之后嵌入的 Visio 对象丢了。
- `.vsdx` 解析抛出异常。
- JSON 校验不通过。

**回退策略**：把图交给流程图方案的 VLM 路径，由 VLM 从图片识别节点和边。

【调整】原方案的回退要求"在装有 Word / Visio 的环境中，将嵌入的 Visio 对象另存为 PNG"。不需要另找环境：docx 里本来就带着每个嵌入对象的预览图（第 5.7 节的 `preview`）。

| 预览图格式 | 处理 |
|---|---|
| PNG、JPEG | 直接使用 |
| EMF、WMF | 用 LibreOffice 转成 PNG（`soffice --headless --convert-to png`）；没有 LibreOffice 时记为失败 |
| 没有预览图 | 记为失败 |

预览图的分辨率是插入时的显示尺寸，拿去做 VLM 识别可能偏小。这是回退路径固有的代价，在报告里注明。

**回退后的标记**【沿用】：`direction_verified` 记为 `vlm`；`source_file_ref` 保留原始 docx 的引用，能追溯"这张图原本是 Visio，但走了 VLM"；回退原因写日志。

**代价**【沿用】：丢失 XML 中的精确连接关系，边方向由 VLM 推断。

**开关**：`flow.fallback` 关闭时，本应回退的图记为 `skipped`，不调用 VLM。

### 11.10 与流程图方案的对接

**交出去的东西**。Go 在 chunk 发布的事务提交之后，把每张 Visio 图的解析结果交给入库器：

```json
{
  "figure": 2,
  "status": "parsed",
  "file": "word/embeddings/Microsoft_Visio_Drawing1.vsdx",
  "direction_verified": "xml",
  "source_file_ref": "finance/sales-2024@<version>",
  "placement": {"caption": "图3-1 费用报销审批流程", "section_path": ["第三部分 经营情况", "3.4 审批流程"], "block": 17},
  "flow": {
    "nodes": [{"id": "3", "name": "提交报销", "type": "startEvent", "lane": "员工", "description": "", "vsdx_shape_ref": "3"}],
    "edges": [{"source": "3", "target": "5", "condition": null, "is_default": null}],
    "lanes": [{"id": "10", "name": "员工", "order": 1}]
  },
  "report": {"unknown_shapes": ["12"], "dangling_connectors": ["40"], "inferred_types": {"14": "exclusiveGateway"}, "warnings": []}
}
```

| 字段 | 说明 |
|---|---|
| `status` | `parsed` 解析成功 / `fallback` 回退到 VLM / `skipped` 按配置跳过 / `failed` 失败 |
| `file` | 提取出的部件路径 |
| `placement` | 图在文档里的位置，来自第 5.7 节 |
| `source_file_ref` | `知识库/文档@版本`，由 Go 补上 |
| `direction_verified` | `xml`；回退后是 `vlm` |
| `vsdx_shape_ref` | 每个节点对应的 Visio 形状 ID，写在节点里 |
| `report` | 复核清单 |

回退的记录没有 `flow`，改带 `reason` 和预览图。

**`flow` 的结构与流程图方案的 VLM 输出一致**：`nodes`（`id`、`name`、`type`、`lane`、`description`）、`edges`（`source`、`target`、`condition`、`is_default`）。原方案为 Visio 增加了 `lanes`（`id`、`name`、`order`），因为泳道在 Visio 里是现成的结构，VLM 从图片上认不出来。流程图方案的入库器如果还不认识 `lanes`，需要补上这一段的写入。

**入库器怎么接**：

```go
// internal/kb/flow.go
type FlowSink interface {
	Publish(ctx context.Context, tenant string, document Document, version string, flows []Flowchart) error
}
```

- `kb.Service` 增加 `Flow kb.FlowSink`。为空时跳过整个 Visio 分支。
- 流程图方案还不在这个仓库里（`compose.yaml` 里没有图数据库，主方案的 `persist_flowchart` 和 `neo4j_flowchart_writer` 都没有落地）。**本期 `FlowSink` 的默认实现是空操作**，只把解析结果写进日志和 `IngestResult.report.flows`。入库器就位后实现这个接口接上，Word 这边不用再改。
- 节点文字 `build_node_text` 拼的是 `name + description + lane + type`。建议入库时把图的标题和章节放进 `description`（例如"出自图3-1 费用报销审批流程"），概念查询的召回会更好。这一步属于流程图方案，这里只提出建议。

### 11.11 模块清单

| 原方案的模块 | 在本项目里的位置 | 职责 |
|---|---|---|
| `doc_preprocessor` | `docreader/convert.py`、`internal/kb/word.go` | 按文件头判断格式，调用 LibreOffice 转换 |
| `visio_extractor` | `parsers/word.py` 的 `find_objects`、`parsers/visio.py` 的 `extract` | 按正文位置定位嵌入对象，取出部件字节，处理多个对象 |
| `vsdx_parser` | `parsers/visio.py` 的 `read_vsdx`、`classify_shape_type` | 适配 Visio 库，产出与 VLM 路径同构的 JSON |
| `visio_json_validator` | `parsers/visio.py` 的 `validate` | 第 11.8 节的规则，产出校验报告 |
| `fallback_handler` | `parsers/visio.py` 的 `fallback` | 取预览图、转 PNG、打降级标记 |
| `config` | `config/application.yaml` 的 `docreader`、`flow` 两节 | LibreOffice 路径、回退开关 |

## 12. 特殊情况处理规则

| 情况 | 处理 | 对应代码 |
|---|---|---|
| 空格子，或占位符 `-` `—` `–` `/` `／` `--` `N/A` | 生成句子时跳过这一列 | `table_ref.PLACEHOLDERS` |
| 空行 | 跳过 | `row_texts` |
| 跨整行的备注（横向合并占满整行，只有一个格子有字） | 不拼接，原样输出 | `row_texts` |
| 合计、总计、小计行 | 当普通行，主语就是"合计"；它的横向合并不算"不规则" | `table_ref.TOTAL_RE` |
| 第一列是序号 | 主语改用第 1 列 | `pick_subject_col` |
| 一个格子里有多段文字 | 段落之间用空格拼成一段 | `read_rows` |
| 没有表头（`k = 0`） | 列名为空，属性串里只有值 | `flatten_headers` |
| 主语格子为空 | 只输出属性串 | `row_texts` |
| 设置了"重复标题行" | 以 XML 标记为准 | `marked_header_rows` |
| 单元格里有竖线或换行（渲染 Markdown 时） | 竖线转义，空白合并 | `to_markdown` |
| 表格没有行，或者没有任何文字 | `empty`，不产出单元，记警告 | `table_units` |
| 只有一列或只有一行的表 | 版式表，当文本处理 | `table_units` |
| 带修订删除标记的表格行 | 不读，不占行号 | `live_rows` |
| 不规则表单的第一行全是短文字 | 强制按无表头处理，第一行的内容不丢 | `analyze` |
| 已填写的不规则表单 | 摘要 + 逐行文本 | `form_lines` |
| 表单的一行超过预算 | 按格子拆开，每行带上行首的标签 | `form_lines`、`split_long` |
| 两张表之间只隔一两段正文 | 处理完一张表就清空它记下的表标题和引出段落 | `ContextTracker.feed_table` |
| 嵌套表 | 外层这一行不成句；内层递归处理；内层句子加前导文字 | `table_units` |
| 目录：目录样式、目录内容控件、名为"目录"的段落、手工目录行 | 不进索引 | `build_units` |
| 文档标题 | 不产出单元 | `build_units` |
| 空段落 | 不产出单元，也不分块 | `build_units` |
| 标题 | 不产出单元，文字进入章节路径 | `build_units` |
| 只有图的段落 | 登记图，不产出单元 | `find_objects` |
| 修订删除的文字、隐藏文字、域代码 | 不读 | `run_texts` |
| 分页符、分栏符 | 不当换行 | `run_texts` |
| `mc:AlternateContent` | 只读第一个 `mc:Choice` | `run_texts` |
| 手动换行 | 保留为换行 | `run_texts` |
| 全角空格、不换行空格、零宽字符、控制字符 | 清洗 | `clean_text` |
| 列表编号、项目符号 | 补回标记 | `ListNumbering.marker` |
| Symbol、Wingdings 字体的项目符号 | 写成 `•` | `ListNumbering.marker` |
| `numId` 为 0 | 不补标记 | `ListNumbering.marker` |
| 自定义样式的基样式是标题样式；段落手工设了大纲级别 | 认作标题 | `heading_level` |
| 大纲级别为 9 | 正文 | `outline_level` |
| 超长段落 | 按句读硬切 | `cutLong` |
| 表级摘要超过预算 | 改用不带取值的短版 | `summary_text` |
| 一个字段名都找不到的表单 | 摘要只报行列数 | `irregular_summary` |
| Visio 对象是 `.vsd`、`.vdx`、`.bin` | 回退到预览图 | `parsers/visio.py` |
| 连接线只粘了一端 | 不成边，写进报告 | `read_vsdx` |
| 形状类型认不出 | `unknown`，写进报告 | `classify_shape_type` |
| 目录里有、正文里没有的嵌入部件 | 不解析，记警告 | `parsers/visio.py` |
| 转换失败、依赖缺失 | 上传失败，当前版本不变 | `Ingest` |

## 13. 与两份原方案的差异

### 13.1 沿用不变

- 表格的全部核心规则：按文档顺序遍历、上下文（章节路径、表标题、引出段落）、读取 `gridSpan` 与 `vMerge`、表头判定及其"像表头"的三条标准、补空格的方向（纵向抄下来、横向表头复制、横向数据不复制）、多层表头拼接、名称与单位拆分及单位表、四类表格的判定顺序、三类线性化的句式、表级摘要模板、嵌套表的前导文字、占位符与备注行。
- `.doc` 先转 `.docx`、LibreOffice 无头模式为首选、按文件头判断格式。
- Visio：解析层独立、JSON 之后公用；方向来自源文件；回退是降级；形状映射表渐进完善；JSON 的结构与校验规则的主体；溯源字段。
- 参数当前值（第 16.1 节）和已知局限的主体。

### 13.2 调整

| 原方案 | 现在 | 原因 | 详见 |
|---|---|---|---|
| Python 直接产出 chunk，带 `【】` 前缀 | Python 产出不带前缀的单元，Go 合并成 chunk，前缀用 `title` 和 `section` 承载 | 与项目里 Markdown、Excel 的分工和索引文本组成方式一致 | 2.1、7.1、7.4 |
| 行号从 0 起 | 从 1 起 | 与 Excel 的行号一致，页面显示不用换算 | 2.3 |
| 大表每行一个 chunk | 每行一个单元，Go 按预算合并成 `table_rows` 块 | 逐行的向量几乎相同，MMR 会互相压低；索引条数成倍增长 | 6.12、7.2 |
| 不规则表单只建摘要 | 摘要 + 逐行文本 | 已填写的表单，值不在摘要里，会整体丢失 | 6.9 |
| 不规则表单沿用表头判定的结果 | 强制无表头 | 已填写的表单第一行会被误判成表头，实测丢了一行 | 6.9 |
| 处理完一张表不清空上下文 | 清空 | 上一张表的标题会被沿用给下一张表，实测复现 | 4.2 |
| 所有 `w:tr` 都读 | 带修订删除标记的行不读 | 以接受修订后的文档为准 | 6.1 |
| 格子里的文字取所有 `w:t` | 与正文同一套取字规则 | 原写法会读进隐藏文字和重复文字 | 6.1 |
| 嵌套表用格子次号当列号 | 按跨度累加列号 | 同一行前面有横向合并时取错列名 | 6.11 |
| 嵌套表的内层 chunk 用复合表号 | 沿用外层表号，行号指向外层行 | 整表回读能取到；引用能定位 | 6.11 |
| 版式表不处理，走普通流程 | 一列、一行的表和全空的表按文本或空表处理 | 会产出"共 0 行数据"这样的假摘要 | 6.10 |
| 为模型渲染 Markdown、HTML | 模型直接看行句和表单文本；Markdown 与结构只用于引用弹窗 | 行句自带列名，项目里模型拿到的就是 chunk 正文 | 6.13、10.6 |
| 向量 + BM25 后用 rerank | 不加 | 项目没有 rerank；要加应整体加 | 10.1 |
| 按 `table_id` 去重 | 不去重，改由整表回读承接 | 同表多行命中常是回答需要的内容 | 10.1、10.3 |
| 只扫 `word/embeddings/` 按扩展名识别 | 从正文的 `w:object` 出发，先看程序标识再看扩展名 | `.doc` 转换出的对象预期是 `.bin`（待验证），按扩展名会漏 | 11.1、11.2 |
| 边的源、目标取 `from_id`、`to_id` | 由起点端和终点端两条连接记录拼出 | `from_id` 是连接线自己，照原写法方向全错 | 11.5 |
| `vsdxkit` 的调用代码 | 固定 0.8.0，按导入名 `vsdx` 写适配层 | 原代码的接口名在 0.8.0 里多数不存在，在 0.12.0 里用法也对不上 | 11.3 |
| `libvisio-ng` 作为 `.vsd` 的备选 | 不列为备选，`.vsd` 回退 | C++ 库，没有 Python 绑定 | 11.2 |
| 回退要在装有 Word / Visio 的环境另存 PNG | 用 docx 自带的预览图 | 预览图本来就在包里 | 11.9 |
| `lead_in` 作为入库字段 | 不单独保存 | 引出段落就是表格前一个文本块的一部分 | 5.5 |

### 13.3 新增

| 内容 | 详见 |
|---|---|
| 正文处理全流程：取字规则、文字清洗、段落角色、目录跳过、内容控件展开、块序号 | 4、5.1–5.3 |
| 标题识别增强：基样式链、大纲级别 | 5.4 |
| 列表编号还原 | 5.6 |
| 图与嵌入对象的登记 | 5.7 |
| 表头行数不超过行数减一；摘要的短版；找不到字段名时的摘要 | 6.2、6.8 |
| Go 侧的 `splitWord` 及合并规则；超长单元的硬切规则 | 7 |
| 精确词：字母数字混排的记号进 `exact_terms` | 7.6 |
| DocReader 的命令、退出码、限制 | 8 |
| 类型、入库分支、版本指纹、存储、HTTP、页面、配置、失败语义 | 9 |
| 证据字段、整表回读、引用弹窗的"查看原表" | 10 |
| Visio 结果的交接接口 `FlowSink`；本期为空实现 | 11.10 |

## 14. 验收用例

实现完成后逐条核对。标"推演"的期望由等价的 Python 脚本得出，Go 实现后以 Go 测试为准；标"已跑通"的在附录 C 里有对应的测试。

### 14.1 表格

沿用原方案的 11 个用例。附录 D 是它们原来的测试，附录 C 的 `test_tables`、`test_multilevel_header_and_key_value`、`test_budget_and_limits`、`test_table_structure` 是按本文规则重写后的测试。

| 用例 | 输入 | 期望 | 与原方案相比 |
|---|---|---|---|
| 1 纵向合并 + 横向合并 + 占位符 + 备注 | 4 列 6 行，"华东"纵向合并管两行，"合计"横向合并占 2 列，第 2 行同比为 `-`，末行是跨 4 列的备注 | `kind = data`，`n_header = 1`，1 个 `table_whole`，覆盖第 2–6 行，5 行句子与原方案相同 | 行号从 1 起 |
| 2 多层表头 | 第一行"2023年""2024年"各占 2 列，第二行是子表头 | `n_header = 2`，列名 `大区`、`2023年销售额（万元）`…，覆盖第 3–4 行 | 不变 |
| 3 键值表 | 四种：有"产品型号"行；没有表头；泛称表头且主语取自表标题；两列普通数据表 | 依次为：1 个 `table_whole`；`n_header = 0` 的 `table_whole`；1 个 `table_whole`；每行一个 `table_row` | 不变 |
| 4 实体属性表 | 表头"型号 / 项目 / 参数"，第一列两组纵向合并 | `kind = entity`，2 个 `table_row`，分别覆盖第 2–3、4–5 行。反例"大区 / 省份 / 销售额"仍是 `data` | 不变 |
| 5 不规则表单 | 《项目立项申请表》空白模板 | `kind = irregular`，`n_header = 0`，**2 个单元**：`table_summary`（`表格字段：项目名称、预算总额、项目简介、审批意见。`）和 `table_text`（4 行） | **多了逐行文本** |
| 5b 已填写的表单 | 同上，前三行填了值 | 第一行的值出现在 `table_text` 的第一行；摘要的字段名含"项目名称" | 新增 |
| 6 嵌套表 | 外层"部门 / 联系人"，"联系人"格子里嵌一张"姓名 / 电话"表 | `售后部 联系人 张三：电话 13800000001`、`… 李四：…`；外层那一行不单独成句 | 不变 |
| 7 大表 + 序号列 | 表头"序号 / 省份 / 销售额（万元）"，60 行 | Python：1 个 `table_summary` + 60 个 `table_row`，序号列不当主语。Go（预算 800）：1 个摘要块 + 2 个行块 | Python 侧不变；Go 侧 61 个单元合并成 3 个表格块 |
| 8 表头的 XML 标记 | 表头是 `2024Q1 / 2024Q2`，第 0 行设了"重复标题行" | `n_header = 1` | 不变 |
| 9 文档顺序与上下文 | Title、一级标题、二级标题、空段落、引出段落、表题、表格、正文 | 各段的上下文与原方案相同 | 不变 |
| 9b 表后清空上下文 | "表3-3 …"、表、"附件3 …"、表 | 第二张表的 `caption` 为空，不是"表3-3 …" | 新增 |
| 10 辅助函数 | 表标题、标题级别、名称与单位、补单位、Markdown、HTML 的样例 | 与原方案相同 | 不变 |
| 11 真实 docx 端到端 | python-docx 生成，用 `cell.merge()` 产生真实合并 | 三张表的 `kind` 依次为 `data`、`two_col`、`entity` | 已跑通 |

### 14.2 正文

附录 C 的 10 个用例，全部已跑通。

| 用例 | 验证什么 |
|---|---|
| `test_order_and_roles` | 文档顺序、块序号、段落角色（正文、题注）、章节路径、表格单元的字段、文档标题不产出单元 |
| `test_text_extraction` | 取字规则：不换行空格和全角空格、零宽字符、制表符、手动换行、分页符、域代码与域结果、隐藏文字、修订删除与插入、超链接文字、`\x00`、`mc:AlternateContent` 不重复；文字清洗 |
| `test_toc_skipped` | 目录样式、名为"目录"的标题、手工目录行、目录内容控件都不进索引；一般的内容控件会被展开；"增长率达到……"不被误删 |
| `test_outline_and_base_styles` | 大纲级别 1 认作二级标题；基样式是 `Heading 1` 的自定义样式认作标题；大纲级别 9 是正文 |
| `test_list_numbering` | `List Number`、`List Bullet` 样式；中文数字；多级编号 `1.1`、`1.2`；带圈数字；Symbol 字体的项目符号；`none`；`numId` 为 0 |
| `test_figures` | 普通图片；嵌入的 Visio 对象，预览图的新旧两种写法；非 Visio 的嵌入对象；图题的归属；图所在章节 |
| `test_tables` | 14.1 的 1、4、5、5b、6、7；带修订删除行的表；全空的表；一列和一行的版式表；表后清空上下文 |
| `test_multilevel_header_and_key_value` | 14.1 的 2、3 |
| `test_budget_and_limits` | 预算 60 时小表也拆行；表单的长行按格子拆开且不丢字；摘要改用短版；文字量上限 |
| `test_table_structure` | 引用回看的结构：`rowspan`、`colspan`、表头、网格、Markdown；没有行的表 |

### 14.3 Go 切块

期望为推演结果。

| 用例 | 输入 | 期望 |
|---|---|---|
| G1 样例文档 | 第 7.3 节的文档，预算 800 | 9 个块，类型、`section`、覆盖的块序号与第 7.3 节的表一致 |
| G2 大表 | 表题 + 60 行的表 + 表题 + 5 行实体表，预算 800 | 6 个块：正文、摘要（第 1–61 行）、`table_rows`（第 2–52 行，797 字）、`table_rows`（第 53–61 行）、正文、`table_rows`（第 2–5 行）。预算 220 时大表的行块是第 2–15、16–28、29–41、42–54、55–61 行 |
| G3 超长段落 | 一个 1,560 字的段落（26 字的一句话重复 60 遍），预算 800 | 2 个块，791 字和 768 字，拼回去等于原文；切点在空白处 |
| G4 精确词 | 正文含 `ERR_4012`、`XJ-200`；键值表含 `XJ-200A`、`1500W`、`220V`；正文含 `5000` | 依次得到 `[err_4012, xj-200]`、`[xj-200a, 1500w, 220v]`、空 |
| G5 前缀 | 三级章节下的段落；带表题的表格块；第一个标题之前的段落 | 只取后两级；表格块再接表题；标题之前 `section` 为空 |
| G6 边界 | 同一章节的三个短段落；章节切换；表格前后 | 三个段落合成一块；换章节断开；表格前后各断开 |
| G7 空文档 | 只有标题和空段落 | 0 个块，`Ingest` 返回 `ErrInvalidWord` |
| G8 Markdown 不受影响 | 现有的 `splitMarkdown` 测试 | 抽出 `cutLong` 前后，Markdown 文档的 chunk 划分完全相同 |

### 14.4 服务链路

仿照 `excel_integration_test.go` 写集成测试。

| 用例 | 期望 |
|---|---|
| S1 上传 docx | 200；`chunks` 与推演一致；`report.tables` 是表的数量 |
| S2 重复上传 | 版本号相同，不产生新版本 |
| S3 上传非法字节 | 422；旧版本仍是当前版本，仍可检索 |
| S4 上传 `.doc`，未配置 LibreOffice | 503，提示组件不可用；旧版本不受影响 |
| S5 关键词检索 `ERR_4012` | 命中第 7 块，`match_type` 为 `exact` |
| S6 语义检索"分省的销售额" | 结果里有表 1 的块（用本地测试向量时，取决于向量的构造方式） |
| S7 引用 | `GET /api/citations/{id}` 返回的块带 `meta`，`table_id` 为 1；`?view=table` 返回的 `cells` 含 `rowspan: 2`、`colspan: 2` 和 `colspan: 4`；`?view=download` 返回上传的原字节 |
| S8 重新发布后的旧引用 | 旧引用仍能下载旧版本的原文件 |
| S9 整表回读 | 对表 2 的块调用 `read_document`，`table` 为 `true`，返回表 2 的全部块 |
| S10 只有关键词索引的知识库 | 可以导入 Word，不返回 `ErrWorkbookIndexes` 一类的错误 |
| S11 `seed` | 清单里的 docx 导入成功，标题取自清单 |

S4 和 14.6 的 E2 需要 LibreOffice，用环境变量 `SK_TEST_SOFFICE` 开关；没有设置时跳过。

### 14.5 Visio

| 用例 | 期望 | 状态 |
|---|---|---|
| V1 docx 里嵌入 Visio 对象 | `figures` 里有一条 `kind = visio`，`prog_id`、`part`、`preview`、图题、章节正确；预览图的新旧两种写法都能取到 | 定位部分已跑通（`test_figures`） |
| V2 `.vsdx` 解析 | JSON 的结构与流程图方案一致；每条边的方向由连接记录拼出；`direction_verified` 为 `xml` | 需要真实文件 |
| V3 泳道图 | `lanes` 按视觉顺序；节点的 `lane` 是泳道名称 | 需要真实文件 |
| V4 校验不过的 JSON | 不入库；`status` 为 `fallback`；日志有原因 | |
| V5 `.vsd`、`.bin` | `status` 为 `fallback`；预览图可取到 | 需要真实文件；`.bin` 的形态本身待验证 |
| V6 关闭回退 | `status` 为 `skipped`，不调用 VLM | |
| V7 多个嵌入对象、多页 | 全部处理，页序号正确 | |
| V8 未配置 `FlowSink` | 不报错；`report.flows` 有计数 | |

### 14.6 端到端

| 用例 | 期望 |
|---|---|
| E1 `.docx` 全流程 | 页面上传样例文档，问"XJ-200A 的额定功率是多少"，回答引用第 6 块；弹窗显示表格并高亮第 2–5 行；可下载原文件 |
| E2 `.doc` 全流程 | 用 LibreOffice 把样例文档转存为 `.doc` 后上传：转换成功，`report.format` 为 `doc`；表格数量、每张表的合并单元格与直接上传 docx 时一致；嵌入的 Visio 对象被识别为 `fallback` |
| E3 大表 | 问"省份 37 的销售额"，命中包含第 38 行的行块；追问"合计是多少"时模型用 `table` 回读整表 |

## 15. 实施步骤

按下面的顺序做，每一步都有可以单独验证的产出。

| 步骤 | 内容 | 完成标志 |
|---|---|---|
| 1 Python 解析器 | `requirements.txt` 加 `python-docx==1.2.0`；`parsers/word_table.py`（附录 A）、`parsers/word.py`（附录 B）；`__main__.py` 按 8.6 分发；`convert.py` | 附录 C、D 的测试通过 |
| 2 Go 切块 | `Chunk.Meta`；从 `splitMarkdown` 抽出 `cutLong`；`word.go` 的 `splitWord`、`wordPrefix`、`wordExactTerms` | 14.3 的单元测试通过。先按推演的期望写，Go 的实际结果与推演不一致时以 Go 为准修正本文 |
| 3 存储与入库 | `schema.sql`；`Repository` 的两个新方法和 `meta` 的读写；`Ingest` 的 Word 分支；`corpus` 接受 Word | 14.4 的 S1–S4、S8、S10、S11 |
| 4 HTTP 与页面 | 上传接口；`?view=table`、`?view=download`；导入表单；引用弹窗 | S7；E1 的人工检查 |
| 5 Agent | 证据的四个字段；`read_document` 的 `table` 参数；两句提示词 | S9 |
| 6 Visio | `parsers/visio.py`：适配 `vsdxkit==0.8.0`、形状映射、校验、回退；`FlowSink` 的空实现 | 14.5。**先做两个试验再往下写**：拿几份真实的 `.vsdx` 验证第 11.4 节的代码；拿一份嵌入 Visio 的 `.doc` 转换一次，确认嵌入对象变成什么形态（第 11.2 节） |
| 7 语料校准 | 抽样检查分类结果，调整第 16.1 节的参数 | 错分率可接受 |

第 1–5 步不依赖 Visio，可以先行交付。第 6 步在 `flow.enabled` 为 `false` 时完全不影响主流程。

**关于附录 A 和 D 的处理**。附录 A 原样保留了原方案的 `table_ref.py`，附录 B 从它导入表头判定、补空格、分类、线性化、摘要这些函数。A 里有五个函数已被 B 里的同名或等价实现取代，落地时删除：`process_table`（由 `table_units` 取代）、`iter_blocks`、`para_text`（由 `walk_blocks`、`paragraph_text` 取代）、`read_rows`、`marked_header_rows`（由 B 里接受行列表的版本取代）。相应地，附录 D 里针对 `process_table` 的断言（前缀、从 0 起的行号、不规则表单只有一个摘要）按本文规则改写，或者直接由附录 C 覆盖。

**测试的组织**：

- Python 测试不依赖 LibreOffice，任何装了 python-docx 的环境都能跑。
- Go 单元测试覆盖 `splitWord`，不碰数据库。
- 集成测试需要 Postgres、Redis 和 Python，与 Excel 的集成测试同一套环境。
- 需要 LibreOffice 的测试由 `SK_TEST_SOFFICE` 开关。

## 16. 校准参数与已知局限

### 16.1 需要在语料上校准的参数

| 参数 | 当前值 | 说明 |
|---|---|---|
| `SMALL_LIMIT` | 300 | 不超过预算。按"1 个字符 = 1 个 token"粗估，接入 embedding 模型后换成真实的分词统计 |
| `knowledge.chunk_runes` | 800 | 现有配置，Word 与 Markdown、Excel 共用。**注意**：项目用的 embedding 模型是 384 维的小模型，这类模型的输入上限通常是 512 个 token，中文大约 400–500 字。800 字的块在向量化时可能被截断。这是 Markdown 路径本来就有的问题，不是 Word 引入的，但 Word 的块普遍顶着预算，会更明显。接入真实模型后核对 |
| `prefixLevels` | 2 | 检索前缀里的章节层数 |
| `UNIT_RE` | 英文和符号、带"元 / 万 / 亿"的、常见中文单位 | 括号里是不是单位，按语料补充 |
| `GENERIC_RE` | 项目、参数、属性、指标、内容、说明、取值、数值、字段、要素、键、值 | 泛称表头的词表 |
| `SUBJECT_ROW_RE` | 型号、名称、编号、品名、编码、代码、全称 | 两列表里用来找主语的那一行 |
| `CAPTION_RE`、`FIGURE_CAPTION_RE` | "表 / 图 + 编号"开头，不超过 50 字 | 表题、图题的识别 |
| `_header_like` | 不超过 20 字，没有数字、日期、编号 | 表头判定 |
| `classify` 的不规则条件 | 至少 1 行横向合并多字；或没有表头且空格子不低于 50% | 不规则表单的判定 |
| `TOC_LINE_RE` | 点线 + 1–4 位页码 | 手工目录行 |
| 标题识别 | 样式链 3 层；大纲级别 0–8 | |
| `MaxWordBytes` | 32 MiB | 按实际文档大小调整 |
| 形状类型映射表 | 第 11.6 节 | 按 Visio 模板补充 |

### 16.2 已知局限

**继承自原方案**

- 标题的自动编号不在文字里。Word 用自动编号时，章节路径里只有标题文字，没有"3.2"这样的编号。
- 分类靠启发式规则，不是百分之百准确。上线前在语料上抽样检查 `kind` 的分布和错分情况。
- 只遍历正文：页眉页脚、脚注、文本框里的内容不处理。
- 修订痕迹：删除的文字不读，插入的文字正常读。

**本文新增或明确化的**

- 四个栏目全部填满、又没有任何多列合并的表单，会被当成普通数据表（第 6.9 节）。
- 手工目录行要求"点线 + 页码"。没有点线的手工目录会被当作正文。
- 列表编号忽略 `lvlRestart` 重启规则（第 5.6 节）。
- 版式表只认一列和一行两种形态。
- 嵌套表的行号指向外层的行，不能定位到内层表里的具体一行。
- `.doc` 的解析质量取决于 LibreOffice 的转换：标题样式、列表编号、嵌入对象的形态都可能和原文档不同。本期不做转换质量的抽查。
- `.doc` 转换之后嵌入的 Visio 对象是什么形态（`.bin` 还是别的），成稿时没有验证（第 11.2 节）。
- 同步入库的耗时。解析之后还有向量化，一份有几百张表的文档会产生上千个块，逐批向量化需要时间，上传请求会一直等着。Excel 有同样的问题；文档很大时需要考虑异步入库，本期不做。
- Visio 解析库还在快速迭代：最近两个月发了五个版本，Python 要求和导入名都变过。适配层必须固定版本（第 11.3 节）。
- 回退到 VLM 时用的是 docx 里的预览图，分辨率是插入时的显示尺寸，识别效果可能受影响。
- `FlowSink` 目前没有实现，Visio 的解析结果只进日志和报告。

## 17. 本期不处理的事项

| 事项 | 现状 | 后续要做时的思路 |
|---|---|---|
| 被拆成多张的同一张表（PDF 转 Word、手工拆分产生多个 `w:tbl`） | 每个 `w:tbl` 独立处理 | 三个信号一起判断：两张表之间只隔着分页符、空段落、"续表"；表头文字规范化后完全一致；列数和各列宽度一致。Word 原生的长表跨页在 XML 里仍是一个 `w:tbl`，不需要合并 |
| 其他形态的版式表（多行多列、框线不全、单元格内容不同构） | 走普通流程，可能产生没有意义的块 | 识别后转成普通文本 |
| 图片形式的表格、流程图（截图） | 不处理 | OCR 或版面分析；流程图可以交给流程图方案的 VLM 路径 |
| 图表的数据 | 只登记图表，不取数 | `word/charts/chartN.xml` 里的类别和数值可以提成文字 |
| 页眉页脚、脚注、尾注、批注、文本框、公式 | 不读 | 分别在各自的部件里；文本框在 `w:drawing` 里；公式是 OMML |
| 标题的自动编号 | 不还原 | 多级列表和标题样式的绑定；算错比没有更糟，要做就先在小样本上核对 |
| 证据点击定位到原文页面 | 只保证记录了块序号、表号和行号，弹窗能回看表格 | 取决于原文的展示方式，另行设计 |
| `.doc` 转换之后的补强 | 不做。标题按样式名和大纲级别识别；转换后的文件一律走同一套流程；不做质量抽查 | 扫描件按"文字量极少、图片占满"挑出来走 OCR；质量抽查：抽样对比转换前后的表格数量和合并单元格 |
| 聚合、筛选类问题的结构化路线 | 不处理 | 大表另存为结构化数据，走 text-to-SQL |
| rerank 模型 | 不加 | 三条来源共用的检索链路，要加整体加 |
| 碎块的合并 | 小节不合并 | 先在语料上看碎块的比例和检索表现，再决定是否引入"短小节并入上一小节"的规则 |
| `.vsd`、`.vdx` 的结构化解析 | 回退到预览图 | `.vsd` 可以试着用 LibreOffice 转成 `.odg` 后读连接件；`.vdx` 是 XML，可以自写读取器 |
| Visio 结果入库到图数据库 | `FlowSink` 为空实现 | 流程图方案的入库器就位后实现接口 |
| 异步入库 | 同步处理，大文档的上传请求会等很久 | 解析和向量化移到后台任务，上传立即返回 |

## 附录

四个文件放在同一目录，安装依赖后直接运行：

```
python -m pip install python-docx==1.2.0
python test_table_ref.py      # 附录 A 的验收用例
python test_word_ref.py       # 附录 B 的验收用例
```

### 附录 A：`table_ref.py`

原方案的表格参考实现，原样收录。表头判定、补空格、表头拼接、名称与单位、分类、线性化、摘要的函数都在这里，附录 B 从它导入这些函数。

```python
# -*- coding: utf-8 -*-
"""docx 表格 → 文本：参考实现（Python 3.8+）

依赖 python-docx 的只有两处：qn，以及遍历文档时用到的 doc.element.body。
其余函数都是纯函数，不装 python-docx 也能导入和测试。
"""
import re
from html import escape

try:
    from docx.oxml.ns import qn
except ImportError:  # 没装 python-docx 时用等价实现，便于单独测试纯函数
    _W = '{http://schemas.openxmlformats.org/wordprocessingml/2006/main}'

    def qn(tag):
        return _W + tag.split(':', 1)[1]


# ----------------------------- 可调参数 -----------------------------
SMALL_LIMIT = 300      # 整表线性化后不超过这个 token 数 → 整表一个 chunk（此处按 1 个字符 = 1 个 token 粗估）
PLACEHOLDERS = {'', '-', '—', '–', '／', '/', '--', 'N/A', 'n/a'}
NUM_RE = re.compile(r'^[+\-±]?[\d,，.]+$')
TAIL_RE = re.compile(r'^(.*?)[（(]([^（）()]{1,8})[）)]$')
UNIT_RE = re.compile(r'^(?:[元万亿%％℃°²³/·A-Za-z]+'
                     r'|人|台|套|件|个|次|年|月|日|天|岁|户|家|条|项|辆|间|升|斤|吨|米|公里|平方米|平米)$')
CELL_NUM_RE = re.compile(r'^[+\-±]?[\d,，.\s]*\d[\d,，.%％\s]*(元|万元|亿元|kg|g|mg|km|m|cm|mm|W|kW|V|A|mAh|%|％)?$')
CELL_DATE_RE = re.compile(r'\d{4}\s*[-/.年]\s*\d{1,2}')
MIXED_RE = re.compile(r'\d.*[A-Za-z]|[A-Za-z].*\d')          # 字母数字混排，像型号而不像列名
GENERIC_RE = re.compile(r'项目|参数|属性|指标|内容|说明|取值|数值|字段|要素|键|值')   # 泛称表头
SUBJECT_ROW_RE = re.compile(r'^(产品|设备|物料|项目|零件|仪器)?(型号|名称|编号|品名|编码|代码|全称)')
TOTAL_RE = re.compile(r'^(合计|总计|小计|共计|总额|总数)')
CAPTION_RE = re.compile(r'^\s*(?:续)?表\s*[0-9０-９一二三四五六七八九十百]+(?:[.\-－—–]\s*[0-9０-９]+)*.{0,50}$')
CAPTION_NO_RE = re.compile(r'^\s*(?:续)?表\s*[0-9０-９一二三四五六七八九十百]+(?:[.\-－—–]\s*[0-9０-９]+)*\s*')


# ----------------------------- 1. 文档遍历与上下文 -----------------------------
def iter_blocks(doc):
    """按文档顺序产出 ('p', 元素) 或 ('tbl', 元素)。只遍历 body 的直接子元素。"""
    for el in doc.element.body:              # 直接迭代子元素，lxml 和标准库都支持
        if el.tag == qn('w:p'):
            yield 'p', el
        elif el.tag == qn('w:tbl'):
            yield 'tbl', el


def para_text(p):
    return ''.join(t.text or '' for t in p.iter(qn('w:t'))).strip()


def heading_level(style_name):
    """由段落样式名得到标题级别 1–9；不是标题返回 None。python-docx 里取 paragraph.style.name。"""
    m = re.match(r'^(?:heading|标题)\s*([1-9])\s*$', (style_name or '').strip(), re.I)
    return int(m.group(1)) if m else None


def is_caption(text):
    """表标题：以'表3-1''表 一''续表2'这类编号开头，且不是一句正文。"""
    return bool(text) and bool(CAPTION_RE.match(text)) and not re.search(r'所示|列出|如下|见|从表', text)


def strip_caption_no(caption):
    """去掉表标题里的编号：'表3-1 XJ-200A 技术参数' → 'XJ-200A 技术参数'"""
    return CAPTION_NO_RE.sub('', caption or '', count=1).strip()


class ContextTracker:
    """边遍历文档边记录：当前章节路径、表格上方最近的表标题和引出段落。"""

    def __init__(self, doc_title=''):
        self.doc_title = doc_title or ''
        self.headings = []      # [(级别, 文本)]
        self.recent = []        # 表格上方最近几段非空正文

    def feed_paragraph(self, text, level=None):
        if not text:
            return
        if level:
            self.headings = [(l, t) for l, t in self.headings if l < level]
            self.headings.append((level, text))
            self.recent = []
            return
        self.recent = (self.recent + [text])[-3:]

    def context(self):
        caption = next((t for t in reversed(self.recent) if is_caption(t)), '')
        lead_in = next((t for t in reversed(self.recent) if t != caption), '')[:200]
        return {
            'doc_title': self.doc_title,
            'section_path': ' › '.join(t for _, t in self.headings),
            'caption': caption,
            'lead_in': lead_in,
        }


def make_prefix(ctx):
    """每句前面的短前缀：文档 › 最近两级章节 › 表标题。
    前缀要短：太长的话同一张表所有句子的向量都会差不多，反而分不出行。完整的章节路径留在元数据里。"""
    path = ctx.get('section_path', '').split(' › ')
    parts = [ctx.get('doc_title', ''), ' › '.join(path[-2:]), ctx.get('caption', '')]
    parts = [p for p in parts if p]
    return '【' + ' › '.join(parts) + '】' if parts else ''


# ----------------------------- 2. 读取表格结构 -----------------------------
def read_rows(tbl):
    """w:tbl → [[(text, gridSpan, vMerge), ...], ...]
    vMerge 取值：'restart' 合并起点 / 'continue' 延续 / None 没有纵向合并。
    只读单元格的直接子段落，嵌套在格子里的表格文字不在这里读。"""
    rows = []
    for tr in tbl.findall(qn('w:tr')):
        cells = []
        for tc in tr.findall(qn('w:tc')):
            pr = tc.find(qn('w:tcPr'))
            text = ' '.join(
                ''.join(t.text or '' for t in p.iter(qn('w:t'))) for p in tc.findall(qn('w:p'))
            ).strip()
            span, vmerge = 1, None
            if pr is not None:
                gs, vm = pr.find(qn('w:gridSpan')), pr.find(qn('w:vMerge'))
                if gs is not None:
                    span = int(gs.get(qn('w:val')) or 1)
                if vm is not None:
                    vmerge = 'restart' if vm.get(qn('w:val')) == 'restart' else 'continue'
            cells.append((text, span, vmerge))
        rows.append(cells)
    return rows


def marked_header_rows(tbl):
    """设置了'重复标题行'的行数（从第 0 行起连续计数）。XML 标记是 w:trPr/w:tblHeader。"""
    n = 0
    for tr in tbl.findall(qn('w:tr')):
        pr = tr.find(qn('w:trPr'))
        if pr is not None and pr.find(qn('w:tblHeader')) is not None:
            n += 1
        else:
            break
    return n


# ----------------------------- 3. 表头判定 -----------------------------
def _value_like(t):
    """像具体取值而不像列名：纯数字、带单位的数、日期、字母数字混排的编号"""
    return bool(CELL_NUM_RE.match(t) or CELL_DATE_RE.search(t) or MIXED_RE.search(t))


def _header_like(cells):
    """像表头：都是短文本，没有数字、日期、编号。空格子只允许出现在左上角，或本身是纵向合并的延续格。"""
    texts, col = [], 0
    for t, span, v in cells:
        t = t.strip()
        if t:
            texts.append(t)
        elif v != 'continue' and col != 0:
            return False
        col += span
    return bool(texts) and all(len(t) <= 20 for t in texts) and not any(_value_like(t) for t in texts)


def detect_header_rows(rows, marked=0):
    """返回表头行数 k。优先用 XML 标记；否则第 0 行像表头就是 1 行；
    上一层有横向合并、或本行有纵向合并延续，且本行也像表头，就再加一层。"""
    if not rows:
        return 0
    if marked:
        return min(marked, len(rows) - 1)
    if not _header_like(rows[0]):
        return 0
    k = 1
    while k < len(rows) - 1 and _header_like(rows[k]) and (
            any(s > 1 for _, s, _ in rows[k - 1]) or any(v == 'continue' for _, _, v in rows[k])):
        k += 1
    return k


# ----------------------------- 4. 规范化网格 -----------------------------
def normalize(rows, k):
    """纵向合并向下填充；横向合并在表头行复制到每一列，在数据行只放第一格。返回每行列数相同的二维数组。"""
    grid, above = [], {}
    for r, cells in enumerate(rows):
        row, col = [], 0
        for text, span, vmerge in cells:
            if vmerge == 'restart':
                above[col] = text
            elif vmerge == 'continue':
                text = above.get(col, '')
            row += [text] * span if r < k else [text] + [''] * (span - 1)
            col += span
        grid.append(row)
    width = max(map(len, grid))
    return [row + [''] * (width - len(row)) for row in grid]


def flatten_headers(grid, k):
    """多层表头：每列自上而下拼接表头文字，去掉重复。k = 0 时每列名字为空。"""
    if k == 0:
        return [''] * len(grid[0])
    headers = []
    for c in range(len(grid[0])):
        parts = []
        for r in range(k):
            t = grid[r][c].strip()
            if t and t not in parts:
                parts.append(t)
        headers.append(''.join(parts))
    return headers


# ----------------------------- 5. 名称与单位 -----------------------------
def split_name_unit(header):
    """'销售额（万元）' → ('销售额', '万元')；括号里不是单位就整体当名称。"""
    h = header.strip()
    m = TAIL_RE.match(h)
    if m and UNIT_RE.match(m.group(2).strip()):
        return m.group(1).strip(), m.group(2).strip()
    return h, ''


def with_unit(value, unit):
    """纯数字的值补单位；已带单位（1500W、+5%）或不是数字则原样。"""
    if unit and NUM_RE.match(value):
        return value + unit if unit in ('%', '％') else value + ' ' + unit
    return value


# ----------------------------- 6. 分类 -----------------------------
def classify(rows, grid, k):
    """按固定顺序判断：two_col 键值表 / entity 实体属性表 / irregular 不规则表单 / data 普通数据表"""
    n = len(grid[0]) if grid else 0
    if n == 2:
        return 'two_col'
    hdr = [h.strip() for h in grid[0]] if k else []
    first_col = [rows[r][0][2] for r in range(k, len(rows)) if rows[r]]     # 第一列的 vMerge 标记
    vm_ratio = first_col.count('continue') / len(first_col) if first_col else 0
    if n == 3 and (not k or (GENERIC_RE.search(hdr[1]) and GENERIC_RE.search(hdr[2]))
                   or (vm_ratio >= 0.5 and GENERIC_RE.search(hdr[1]))):
        return 'entity'
    # 不规则：数据区有'横向合并且一格多字'的行（合计行不算），或没有表头且一半以上是空格
    odd = 0
    for cells in rows[k:]:
        filled = [t.strip() for t, _, _ in cells if t.strip()]
        spans_any = any(s > 1 and not TOTAL_RE.match(t.strip()) for t, s, _ in cells)
        if len(filled) >= 2 and spans_any:
            odd += 1
    data_cells = [c for row in grid[k:] for c in row]
    empty_ratio = (data_cells.count('') / len(data_cells)) if data_cells else 0
    if odd >= 1 or (k == 0 and empty_ratio >= 0.5):
        return 'irregular'
    return 'data'


# ----------------------------- 7. 线性化 -----------------------------
def pick_subject_col(grid, k):
    """主语列：默认第 0 列。第 0 列是序号（列名叫'序号'，或值恰好是 1、2、3…）时改用第 1 列。"""
    if len(grid[0]) < 2:
        return 0
    name = grid[0][0].strip() if k else ''
    if re.fullmatch(r'序号|编号|项次|No\.?|#', name, re.I):
        return 1
    vals = [row[0].strip() for row in grid[k:]]
    if len(vals) >= 3 and all(v == str(i + 1) for i, v in enumerate(vals)):
        return 1
    return 0


def row_texts(grid, k, subject_col=None, skip=()):
    """普通数据表：主语列是主语，其余每列生成一段'名称 值'。
    返回 [(起始行, 结束行, 文本)]，行号是原始 w:tr 的序号。skip 里的行不生成（如含嵌套表的行）。"""
    if subject_col is None:
        subject_col = pick_subject_col(grid, k)
    headers = flatten_headers(grid, k)
    out = []
    for i, row in enumerate(grid[k:]):
        if k + i in skip:
            continue
        cells = [c.strip() for c in row]
        if not any(cells):
            continue                                   # 空行
        pairs = []
        for c, (header, value) in enumerate(zip(headers, cells)):
            if c <= subject_col or value in PLACEHOLDERS:
                continue                               # 跳过主语列及它前面的列、空格子和占位符
            name, unit = split_name_unit(header)
            piece = with_unit(value, unit)
            pairs.append(name + ' ' + piece if name else piece)
        subject, body = cells[subject_col], '，'.join(pairs)
        text = subject + '：' + body if subject and body else subject or body
        out.append((k + i, k + i, text))
    return out


def two_col_sentences(grid, k, caption='', skip=()):
    """两列表：左列是名称或属性名，右列是值。
    表头是泛称（项目/参数）或没有表头，且能找到主语（'型号'那一行或表标题）→ 整表一句；
    否则逐行：'左值：列名 右值'。skip 里的行不生成。"""
    rows = [(k + i, row[0].strip(), row[1].strip())
            for i, row in enumerate(grid[k:])
            if k + i not in skip and (row[0].strip() or row[1].strip())]
    if not rows:
        return []
    generic = k == 0 or all(GENERIC_RE.search(h) for h in grid[0][:2])
    subject_row = next(((r, b) for r, a, b in rows if SUBJECT_ROW_RE.match(a)), None)
    subject = subject_row[1] if subject_row else strip_caption_no(caption)
    if generic and subject:
        rest = [(r, a, b) for r, a, b in rows if not subject_row or r != subject_row[0]]
        text = subject + '：' + '，'.join(a + ' ' + b if b else a for _, a, b in rest)
        if len(text) <= SMALL_LIMIT:
            return [(rows[0][0], rows[-1][0], text)]
        return [(r, r, subject + '：' + a + ' ' + b) for r, a, b in rest if b]   # 太长：每行都带上主语
    name, unit = ('', '') if generic else split_name_unit(grid[0][1].strip())
    out = []
    for r, a, b in rows:
        piece = with_unit(b, unit)
        body = name + ' ' + piece if name else piece
        out.append((r, r, a + '：' + body if a and body else a or body))
    return out


def entity_sentences(grid, k, skip=()):
    """三列实体属性表：第一列实体（已向下填充），第二列属性名，第三列值。同一实体的连续行合成一句。"""
    groups = []                                        # [(实体, [(行号, 属性, 值)])]
    for i, row in enumerate(grid[k:]):
        if k + i in skip:
            continue
        e, a, v = (x.strip() for x in row[:3])
        if not (a or v):
            continue
        if e and groups and groups[-1][0] == e:
            groups[-1][1].append((k + i, a, v))
        else:
            groups.append((e, [(k + i, a, v)]))
    out = []
    for e, items in groups:
        parts = [a + ' ' + v if a else v for _, a, v in items]
        if e:
            out.append((items[0][0], items[-1][0], e + '：' + '，'.join(parts)))
        else:                                          # 第一列为空（没有合并信息）：退化为逐行
            out.extend((r, r, p) for (r, _, _), p in zip(items, parts))
    return out


# ----------------------------- 8. 表级摘要（模板拼接，不用 LLM） -----------------------------
def summary_text(ctx, headers, grid, k):
    """数据表的摘要：章节路径 + 表标题 + 列名 + 行数 + 主语列的取值（主语列是数字时不列取值）"""
    cols = '、'.join(h for h in headers if h)
    caption = ctx.get('caption', '')
    text = (caption + '。' if caption else '') + '列：' + cols + '。共 ' + str(len(grid) - k) + ' 行数据。'
    sc = pick_subject_col(grid, k)
    name = headers[sc] if headers and sc < len(headers) else ''
    vals = [row[sc].strip() for row in grid[k:] if row[sc].strip()]
    if name and vals and not all(NUM_RE.match(v) for v in vals):
        uniq = list(dict.fromkeys(vals))
        shown = '、'.join(uniq[:10]) + ('……' if len(uniq) > 10 else '')
        text += name + '取值：' + shown + '（共 ' + str(len(uniq)) + ' 个）。'
    return text


def field_labels(grid, k):
    """不规则表单里的字段名：第一列的短文本，或以冒号结尾的短文本"""
    seen = []
    for row in grid[k:]:
        for i, c in enumerate(row):
            t = c.strip()
            if t and len(t) <= 12 and (i == 0 or t.endswith(('：', ':'))) and t not in seen:
                seen.append(t)
    return seen[:15]


def irregular_summary(ctx, grid, k):
    caption = ctx.get('caption', '')
    labels = field_labels(grid, k)
    text = (caption + '。' if caption else '') + '表格字段：' + '、'.join(labels) + '。'
    return text


# ----------------------------- 9. 交给 LLM 的呈现 -----------------------------
def to_markdown(grid, k):
    """规范化网格 → Markdown 表。没有表头时把第一行当表头。"""
    start = k
    headers = flatten_headers(grid, k)
    if k == 0:
        headers, start = [c.strip() for c in grid[0]], 1

    def esc(s):
        s = ' '.join(s.split()).replace('|', '\\|')
        return s or ' '

    lines = ['| ' + ' | '.join(esc(h) for h in headers) + ' |',
             '| ' + ' | '.join(['---'] * len(headers)) + ' |']
    lines += ['| ' + ' | '.join(esc(c) for c in row) + ' |' for row in grid[start:]]
    return '\n'.join(lines)


def to_html(rows):
    """原始结构 → HTML（带 rowspan / colspan），保留合并关系，给不规则表单用。"""
    pos, at = [], {}
    for r, cells in enumerate(rows):
        col, lst = 0, []
        for cell in cells:
            lst.append((col, cell))
            at[(r, col)] = cell
            col += cell[1]
        pos.append(lst)
    out = ['<table>']
    for r, lst in enumerate(pos):
        out.append('  <tr>')
        for c, (text, span, vmerge) in lst:
            if vmerge == 'continue':
                continue
            rowspan = 1
            while at.get((r + rowspan, c), ('', 1, None))[2] == 'continue':
                rowspan += 1
            attrs = (' colspan="%d"' % span if span > 1 else '') + (' rowspan="%d"' % rowspan if rowspan > 1 else '')
            out.append('    <td%s>%s</td>' % (attrs, escape(' '.join(text.split()))))
        out.append('  </tr>')
    out.append('</table>')
    return '\n'.join(out)


# ----------------------------- 10. 一张表的完整处理 -----------------------------
def process_table(tbl, ctx, table_id):
    """处理一张表，返回 dict：
    kind: two_col / entity / data / irregular      n_header: 表头行数
    headers: 每列的名字                            chunks: 入库的 chunk 列表
    markdown / html: 交给 LLM 的两种呈现           grid: 规范化后的网格
    """
    rows = read_rows(tbl)
    empty = {'table_id': table_id, 'kind': 'empty', 'n_header': 0, 'headers': [],
             'chunks': [], 'grid': [], 'markdown': '', 'html': ''}
    if not rows:
        return empty
    k = detect_header_rows(rows, marked_header_rows(tbl))
    grid = normalize(rows, k)
    headers = flatten_headers(grid, k)
    kind = classify(rows, grid, k)
    chunks = []
    # 含嵌套表的行：外层这一行不单独成句（它的内容由内层表的句子带前缀表达）
    nested_rows = set()
    for r, tr in enumerate(tbl.findall(qn('w:tr'))):
        if any(tc.find(qn('w:tbl')) is not None for tc in tr.findall(qn('w:tc'))):
            nested_rows.add(r)

    def add(ctype, body, r0, r1, lead=''):
        pre = make_prefix(ctx)
        body = (lead + ' ' + body) if lead else body
        chunks.append({'chunk_type': ctype, 'table_id': table_id, 'kind': kind,
                       'row_start': r0, 'row_end': r1, 'body': body,
                       'text': pre + '\n' + body if pre else body})

    if kind == 'two_col':
        spans = two_col_sentences(grid, k, ctx.get('caption', ''), skip=nested_rows)
        single = len(grid) - k - len(nested_rows) == 1  # 只有一行数据：这一行就是整表
        for r0, r1, text in spans:
            add('table_row' if r0 == r1 and not single else 'table_whole', text, r0, r1)
    elif kind == 'entity':
        for r0, r1, text in entity_sentences(grid, k, skip=nested_rows):
            add('table_row', text, r0, r1)
    elif kind == 'irregular':
        add('table_summary', irregular_summary(ctx, grid, k), 0, len(rows) - 1)
    else:
        spans = row_texts(grid, k, skip=nested_rows)
        whole = '\n'.join(t for _, _, t in spans)
        if spans and len(make_prefix(ctx) + '\n' + whole) <= SMALL_LIMIT:
            add('table_whole', whole, spans[0][0], spans[-1][1])
        else:
            add('table_summary', summary_text(ctx, headers, grid, k), 0, len(rows) - 1)
            for r0, r1, text in spans:
                add('table_row', text, r0, r1)

    # 嵌套表：内层表按同样流程递归处理，外层单元格的值（和这一列的列名）加在内层每一句前面
    for r in sorted(nested_rows):
        if r < k or r >= len(grid):
            continue
        tr = tbl.findall(qn('w:tr'))[r]
        for ci, tc in enumerate(tr.findall(qn('w:tc'))):
            inner_tables = tc.findall(qn('w:tbl'))
            if not inner_tables:
                continue
            outer = [c for i, c in enumerate(grid[r]) if i != ci and c.strip()]
            col_name = headers[ci] if ci < len(headers) else ''
            lead = ' '.join(outer + ([col_name] if col_name else []))
            for n, inner in enumerate(inner_tables):
                sub = process_table(inner, ctx, '%s-%d-%d-%d' % (table_id, r, ci, n))
                for ch in sub['chunks']:
                    add(ch['chunk_type'], ch['body'], ch['row_start'], ch['row_end'], lead=lead)

    return {'table_id': table_id, 'kind': kind, 'n_header': k, 'headers': headers, 'grid': grid,
            'chunks': chunks, 'markdown': to_markdown(grid, k), 'html': to_html(rows)}
```

### 附录 B：`word_ref.py`

本文新增。在附录 A 之上补上正文、标题、列表、题注、图的处理，把整份文档装配成单元；`table_units` 取代了 A 里的 `process_table`，按第 6 节的调整产出表格单元。

```python
# -*- coding: utf-8 -*-
"""docx → 索引单元：参考实现（python-docx 1.2.0，Python 3.8+）

在 table_ref.py 之上补上正文、标题、列表、题注、图的处理，把整份文档变成按顺序排列的"单元"。
单元是最小的索引单位；把单元合并成 chunk 由 Go 侧按字符预算完成，这里不做。

依赖：python-docx（Document、Paragraph）和同目录的 table_ref.py。
"""
import io
import re

from docx import Document
from docx.oxml.ns import qn
from docx.text.paragraph import Paragraph

import table_ref as T

MC = 'http://schemas.openxmlformats.org/markup-compatibility/2006'
M = 'http://schemas.openxmlformats.org/officeDocument/2006/math'
O = 'urn:schemas-microsoft-com:office:office'
V = 'urn:schemas-microsoft-com:vml'
A = 'http://schemas.openxmlformats.org/drawingml/2006/main'
C = 'http://schemas.openxmlformats.org/drawingml/2006/chart'
R = 'http://schemas.openxmlformats.org/officeDocument/2006/relationships'


# ----------------------------- 可调参数 -----------------------------
UNITS_VERSION = 'word-units-v1'
MAX_SDT_DEPTH = 3            # 内容控件（w:sdt）最多展开几层
MAX_TEXT = 8 << 20           # 全文文字上限，与 Excel 解析一致
MAX_TABLES = 20_000
TITLE_RE = re.compile(r'^(?:title|文档标题)$', re.I)
SUBTITLE_RE = re.compile(r'^(?:subtitle|副标题)$', re.I)
CAPTION_STYLE_RE = re.compile(r'^(?:caption|题注)$', re.I)
TOC_STYLE_RE = re.compile(r'^(?:toc|目录|contents|table of contents)\s*\d*$|^(?:toc heading|目录标题)$', re.I)
TOC_TITLE_RE = re.compile(r'^\s*(?:目\s*录|contents|table of contents)\s*$', re.I)
TOC_LINE_RE = re.compile(r'.{2,}?(?:\.{3,}|…+|\.\s*\.\s*\.)\s*\d{1,4}\s*$')     # 手工目录行：点线 + 页码
LIST_STYLE_RE = re.compile(r'^(?:list paragraph|列表段落|list ?bullet|list ?number)', re.I)
FIGURE_CAPTION_RE = re.compile(r'^\s*(?:(?:续)?图|(?:fig\.?|figure)\s?)\s*[0-9０-９一二三四五六七八九十百]+'
                               r'(?:[.\-－—–]\s*[0-9０-９]+)*.{0,50}$', re.I)
SKIP_TAGS = {qn('w:pPr'), qn('w:del'), qn('w:moveFrom'), qn('w:drawing'), qn('w:pict'), qn('w:object'),
             qn('w:sectPr'), '{%s}oMath' % M, '{%s}oMathPara' % M, '{%s}Fallback' % MC}


# ----------------------------- 1. 文字 -----------------------------
ZERO_WIDTH = dict.fromkeys(map(ord, '\u200b\u200c\u200d\u2060\ufeff\u00ad'), None)
SPACES = {ord(c): ' ' for c in '\t\u00a0\u2000\u2001\u2002\u2003\u2004\u2005\u2006\u2007\u2008\u2009\u202f\u205f\u3000'}
BREAKS = {ord(c): '\n' for c in '\r\u2028\u2029'}
CTRL_RE = re.compile(r'[\x00-\x08\x0b\x0c\x0e-\x1f\x7f-\x9f]')


def clean_text(text, keep_newlines=True):
    """文字清洗：去零宽字符和控制字符，各种空白合并成一个空格，首尾去空白。
    不改全角半角、大小写和数字写法——型号、编码必须原样保留。"""
    text = text.replace('\x00', '\ufffd').translate(ZERO_WIDTH).translate(SPACES).translate(BREAKS)
    text = CTRL_RE.sub('', text)
    if not keep_newlines:
        text = text.replace('\n', ' ')
    lines = [' '.join(line.split()) for line in text.split('\n')]
    return '\n'.join(line for line in lines if line).strip()


def run_texts(node):
    """深度优先遍历段落内容，产出文字片段。
    读：run 里的 w:t、制表符、手动换行、不换行连字符，以及嵌套在超链接、智能标记、修订插入、
        行内内容控件、简单域里的 run。
    不读：修订删除的内容、域代码、隐藏文字、图和嵌入对象、脚注批注引用、公式。
    mc:AlternateContent 只走第一个 mc:Choice，避免预览图里的文字被读两遍。"""
    for child in node:
        tag = child.tag
        if tag == qn('w:r'):
            rpr = child.find(qn('w:rPr'))
            if rpr is not None and rpr.find(qn('w:vanish')) is not None:
                continue                                    # 隐藏文字
            for piece in child:
                t = piece.tag
                if t == qn('w:t'):
                    yield piece.text or ''
                elif t == qn('w:tab'):
                    yield ' '
                elif t in (qn('w:br'), qn('w:cr')) and piece.get(qn('w:type')) in (None, 'textWrapping'):
                    yield '\n'                               # 分页、分栏符不算换行
                elif t == qn('w:noBreakHyphen'):
                    yield '-'
        elif tag in SKIP_TAGS:
            continue
        elif tag == '{%s}AlternateContent' % MC:
            choices = child.findall('{%s}Choice' % MC)
            yield from run_texts(choices[0] if choices else child)
        else:
            yield from run_texts(child)


def paragraph_text(p, keep_newlines=True):
    return clean_text(''.join(run_texts(p)), keep_newlines)


def split_long(text, budget):
    """超过预算的一段文字按句读切开：从预算位置往回，在后半段里找 。？！； 或空白；找不到就按预算硬切。"""
    out, rest = [], text
    while len(rest) > budget:
        cut = budget
        for i in range(cut - 1, cut // 2, -1):
            if rest[i] in '。？！；' or rest[i].isspace():
                cut = i + 1
                break
        out.append(rest[:cut].strip())
        rest = rest[cut:].lstrip()
    if rest:
        out.append(rest)
    return out


# ----------------------------- 2. 样式 -----------------------------
def style_chain(paragraph):
    """段落样式及其基样式，最多 3 个。取不到样式时没有元素。"""
    style, hops = None, 0
    try:
        style = paragraph.style
    except Exception:
        return
    while style is not None and hops < 3:
        yield style
        try:
            style = style.base_style
        except Exception:
            return
        hops += 1


def style_name(paragraph):
    for style in style_chain(paragraph):
        return (style.name or '').strip()
    return ''


def outline_level(p):
    """段落设置里直接指定的大纲级别（w:pPr/w:outlineLvl，0–8 对应 1–9 级）。"""
    ppr = p.find(qn('w:pPr'))
    lvl = ppr.find(qn('w:outlineLvl')) if ppr is not None else None
    try:
        value = int(lvl.get(qn('w:val')))
    except (AttributeError, TypeError, ValueError):
        return None
    return value + 1 if 0 <= value <= 8 else None              # 9 表示"正文"，不是标题


def heading_level(paragraph):
    """标题级别 1–9，不是标题返回 None。先看样式名（含基样式），再看段落的大纲级别。"""
    for style in style_chain(paragraph):
        level = T.heading_level(style.name)
        if level:
            return level
    return outline_level(paragraph._p)


def num_pr(paragraph):
    """段落的编号定义 (numId, ilvl)。先看段落自己的设置，再沿样式链找。没有编号返回 None。"""
    ppr = paragraph._p.find(qn('w:pPr'))
    node = ppr.find(qn('w:numPr')) if ppr is not None else None
    if node is None:
        for style in style_chain(paragraph):
            sppr = style.element.find(qn('w:pPr'))
            node = sppr.find(qn('w:numPr')) if sppr is not None else None
            if node is not None:
                break
    if node is None:
        return None
    num_id, ilvl = node.find(qn('w:numId')), node.find(qn('w:ilvl'))

    def number(item, default):
        try:
            return int(item.get(qn('w:val')))
        except (AttributeError, TypeError, ValueError):
            return default
    return number(num_id, 0), max(0, min(8, number(ilvl, 0)))


# ----------------------------- 3. 列表编号 -----------------------------
class ListNumbering:
    """列表编号：按 numId 记计数器，还原段落文字里没有的序号或项目符号。
    不处理编号重启规则（w:lvlRestart），只认 w:startOverride。"""

    CN = '零一二三四五六七八九'

    def __init__(self, doc):
        self.nums, self.counters = {}, {}
        try:
            numbering = doc.part.numbering_part.element
        except Exception:
            return
        abstract = {}
        for a in numbering.findall(qn('w:abstractNum')):
            levels = {}
            for lvl in a.findall(qn('w:lvl')):
                fmt, text, start = lvl.find(qn('w:numFmt')), lvl.find(qn('w:lvlText')), lvl.find(qn('w:start'))
                fonts = lvl.find(qn('w:rPr') + '/' + qn('w:rFonts'))
                levels[self._int(lvl, 'ilvl', 0)] = {
                    'fmt': fmt.get(qn('w:val')) if fmt is not None else 'decimal',
                    'text': text.get(qn('w:val')) if text is not None else '',
                    'start': self._int(start, 'val', 1) if start is not None else 1,
                    'symbol': fonts is not None and (fonts.get(qn('w:ascii')) or '').lower() in
                              ('symbol', 'wingdings', 'wingdings 2', 'wingdings 3'),
                }
            abstract[a.get(qn('w:abstractNumId'))] = levels
        for n in numbering.findall(qn('w:num')):
            ref = n.find(qn('w:abstractNumId'))
            if ref is None:
                continue
            levels = dict(abstract.get(ref.get(qn('w:val')), {}))
            for over in n.findall(qn('w:lvlOverride')):
                start, ilvl = over.find(qn('w:startOverride')), self._int(over, 'ilvl', 0)
                if start is not None and ilvl in levels:
                    levels[ilvl] = dict(levels[ilvl], start=self._int(start, 'val', 1))
            self.nums[n.get(qn('w:numId'))] = levels

    @staticmethod
    def _int(node, attr, default):
        try:
            return int(node.get(qn('w:' + attr)))
        except (AttributeError, TypeError, ValueError):
            return default

    @classmethod
    def chinese(cls, n):
        """1 → 一，11 → 十一，21 → 二十一，105 → 一百零五。"""
        if n < 10:
            return cls.CN[n]
        if n < 100:
            return ('十' if n < 20 else cls.CN[n // 10] + '十') + (cls.CN[n % 10] if n % 10 else '')
        if n < 1000:
            return cls.CN[n // 100] + '百' + (cls.chinese(n % 100) if n % 100 >= 10 else
                                             '零' + cls.CN[n % 100] if n % 100 else '')
        return str(n)

    @classmethod
    def render(cls, fmt, n):
        if fmt in ('lowerLetter', 'upperLetter'):
            s = ''
            while n:
                n, r = divmod(n - 1, 26)
                s = chr(97 + r) + s
            return s.upper() if fmt == 'upperLetter' else s
        if fmt in ('lowerRoman', 'upperRoman'):
            out = ''
            for value, glyph in [(1000, 'm'), (900, 'cm'), (500, 'd'), (400, 'cd'), (100, 'c'), (90, 'xc'),
                                 (50, 'l'), (40, 'xl'), (10, 'x'), (9, 'ix'), (5, 'v'), (4, 'iv'), (1, 'i')]:
                while n >= value:
                    out, n = out + glyph, n - value
            return out.upper() if fmt == 'upperRoman' else out
        if fmt == 'decimalZero':
            return '%02d' % n
        if fmt in ('decimalFullWidth', 'decimalFullWidth2'):
            return str(n).translate(str.maketrans('0123456789', '０１２３４５６７８９'))
        if fmt in ('decimalEnclosedCircle', 'decimalEnclosedCircleChinese') and 1 <= n <= 20:
            return chr(0x245F + n)
        if fmt.startswith(('chinese', 'japanese', 'ideograph', 'taiwanese')):
            return cls.chinese(n)
        return str(n)

    def marker(self, num_id, ilvl):
        """这一项的编号标记（如 '1.'、'一、'、'①'、'1.1'、'•'），并推进计数器。没有编号定义时返回 ''。"""
        levels = self.nums.get(str(num_id))
        if not levels:
            return ''
        spec = levels.get(ilvl) or {'fmt': 'bullet', 'text': '•', 'start': 1, 'symbol': False}
        counter = self.counters.setdefault(str(num_id), {})
        counter[ilvl] = counter.get(ilvl, spec['start'] - 1) + 1
        for deeper in [i for i in counter if i > ilvl]:
            del counter[deeper]
        if spec['fmt'] == 'none':
            return ''
        if spec['fmt'] == 'bullet':
            glyph = spec['text'].strip()
            private = bool(glyph) and 0xE000 <= ord(glyph[0]) <= 0xF8FF      # Wingdings、Symbol 字体的字符
            return '•' if not glyph or spec['symbol'] or private or not glyph.isprintable() else glyph

        def number(level):
            other = levels.get(level) or spec
            return self.render(other['fmt'], counter.get(level, other['start']))
        return re.sub(r'%([1-9])', lambda m: number(int(m.group(1)) - 1), spec['text']).strip()


# ----------------------------- 4. 图和嵌入对象 -----------------------------
def find_objects(p, target):
    """段落里的图和嵌入对象，按出现顺序返回 [{kind, prog_id, part, preview}]。
    kind：visio（嵌入的 Visio 图）/ ole（其他嵌入对象）/ chart（图表）/ image（普通图片）。
    target(rId) 返回关系的 (目标, 类型)；目标是相对 word/ 目录的路径。"""
    def part(rId):
        return 'word/' + target(rId)[0] if rId and target(rId)[0] else ''

    def inside(node, tag):
        return any(a.tag == tag for a in node.iterancestors())

    out = []
    for obj in p.iter(qn('w:object')):
        ole = obj.find('{%s}OLEObject' % O)
        prog = (ole.get('ProgID') or '') if ole is not None else ''
        image, blip = obj.find('.//{%s}imagedata' % V), obj.find('.//{%s}blip' % A)
        out.append({'kind': 'visio' if prog.lower().startswith('visio.') else 'ole', 'prog_id': prog,
                    'part': part(ole.get('{%s}id' % R)) if ole is not None else '',
                    'preview': part(image.get('{%s}id' % R) if image is not None else
                                    blip.get('{%s}embed' % R) if blip is not None else '')})
    for drawing in p.iter(qn('w:drawing')):
        if inside(drawing, qn('w:object')):
            continue                                           # 嵌入对象的预览图，上面已经记过
        chart, blip = drawing.find('.//{%s}chart' % C), drawing.find('.//{%s}blip' % A)
        if chart is not None:
            out.append({'kind': 'chart', 'prog_id': '', 'part': part(chart.get('{%s}id' % R)), 'preview': ''})
        elif blip is not None:
            out.append({'kind': 'image', 'prog_id': '', 'part': '', 'preview': part(blip.get('{%s}embed' % R))})
    for pict in p.iter(qn('w:pict')):
        if inside(pict, qn('w:object')):
            continue
        image = pict.find('.//{%s}imagedata' % V)
        if image is not None:
            out.append({'kind': 'image', 'prog_id': '', 'part': '', 'preview': part(image.get('{%s}id' % R))})
    return out


# ----------------------------- 5. 按文档顺序遍历 -----------------------------
def walk_blocks(container, depth=0, in_toc=False, counter=None):
    """按文档顺序产出 ('p' | 'tbl', 元素, 块序号, 是否在目录里)。
    块序号从 1 起，只数 w:p 和 w:tbl。w:sdt（内容控件）展开它的 w:sdtContent，最多 MAX_SDT_DEPTH 层；
    目录内容控件里的段落标记为目录。"""
    if counter is None:
        counter = [0]
    for el in container:
        if el.tag in (qn('w:p'), qn('w:tbl')):
            counter[0] += 1
            yield 'p' if el.tag == qn('w:p') else 'tbl', el, counter[0], in_toc
        elif el.tag == qn('w:sdt') and depth < MAX_SDT_DEPTH:
            content = el.find(qn('w:sdtContent'))
            if content is not None:
                gallery = el.find(qn('w:sdtPr') + '/' + qn('w:docPartObj') + '/' + qn('w:docPartGallery'))
                name = gallery.get(qn('w:val'), '') if gallery is not None else ''
                yield from walk_blocks(content, depth + 1, in_toc or 'table of contents' in name.lower(), counter)


def is_figure_caption(text):
    return bool(text) and bool(FIGURE_CAPTION_RE.match(text)) and not re.search(r'所示|如下|见|从图|图中', text)


class ContextTracker(T.ContextTracker):
    """在 table_ref.ContextTracker 上补一条：一张表处理完后清空它上方记下的表标题和引出段落，
    免得上一张表的标题被下一张表沿用。"""

    def feed_table(self):
        self.recent = []


# ----------------------------- 6. 表格 → 单元 -----------------------------
def live_rows(tbl):
    """表格里有效的行：去掉带修订删除标记的行（w:trPr/w:del）。"""
    return [tr for tr in tbl.findall(qn('w:tr'))
            if tr.find(qn('w:trPr')) is None or tr.find(qn('w:trPr')).find(qn('w:del')) is None]


def read_rows(trs):
    """行列表 → [[(text, gridSpan, vMerge), ...], ...]，同 table_ref.read_rows，
    区别是接受行列表，单元格文字改用 paragraph_text（不读隐藏文字和修订删除的内容）。"""
    rows = []
    for tr in trs:
        cells = []
        for tc in tr.findall(qn('w:tc')):
            pr = tc.find(qn('w:tcPr'))
            text = ' '.join(paragraph_text(p, keep_newlines=False) for p in tc.findall(qn('w:p'))).strip()
            span, vmerge = 1, None
            if pr is not None:
                gs, vm = pr.find(qn('w:gridSpan')), pr.find(qn('w:vMerge'))
                try:
                    span = int(gs.get(qn('w:val'))) if gs is not None else 1
                except (TypeError, ValueError):
                    span = 1
                if vm is not None:
                    vmerge = 'restart' if vm.get(qn('w:val')) == 'restart' else 'continue'
            cells.append((text, max(1, span), vmerge))
        rows.append(cells)
    return rows


def marked_header_rows(trs):
    """设置了'重复标题行'的行数（从第 0 行起连续计数）。XML 标记是 w:trPr/w:tblHeader。"""
    n = 0
    for tr in trs:
        pr = tr.find(qn('w:trPr'))
        if pr is not None and pr.find(qn('w:tblHeader')) is not None:
            n += 1
        else:
            break
    return n


def analyze(trs):
    """一张表的结构：rows / k / grid / headers / kind。不规则表单一律按没有表头处理——
    已填写的表单第一行全是短文字时会被误判成表头，这一行的填写内容就会丢。"""
    rows = read_rows(trs)
    k = min(T.detect_header_rows(rows, marked_header_rows(trs)), max(0, len(rows) - 1))
    grid = T.normalize(rows, k)
    kind = T.classify(rows, grid, k)
    if kind == 'irregular':
        k, grid = 0, T.normalize(rows, 0)
    return rows, k, grid, T.flatten_headers(grid, k), kind


def form_lines(grid, k, skip, budget):
    """不规则表单的逐行文本，产出 (行号, 文本)。每行非空格子用 ' | ' 连接，标签和填写值原样保留。
    一行超过预算时先按格子拆开，再对超长的格子按句读切，每一行都带上这一行第一格的文字。"""
    for i, row in enumerate(grid[k:]):
        if k + i in skip:
            continue
        filled = [c.strip() for c in row if c.strip()]
        if not filled:
            continue
        line = ' | '.join(filled)
        if len(line) <= budget:
            yield k + i, line
            continue
        label = filled[0]
        for cell in filled[1:] if len(filled) > 1 else filled:
            if len(filled) == 1 or len(label) + 3 >= budget:
                for piece in split_long(cell, budget):
                    yield k + i, piece
            else:
                for piece in split_long(cell, budget - len(label) - 3):
                    yield k + i, label + ' | ' + piece


def summary_text(ctx, headers, grid, k, budget):
    """数据表的摘要。完整摘要超过预算时去掉主语列的取值。"""
    full = T.summary_text(ctx, headers, grid, k)
    if len(full) <= budget:
        return full
    caption = ctx.get('caption', '')
    return (caption + '。' if caption else '') + '列：' + '、'.join(h for h in headers if h) + \
        '。共 ' + str(len(grid) - k) + ' 行数据。'


def irregular_summary(ctx, grid, k):
    """不规则表单的摘要：表标题 + 字段名。找不到字段名时只报行列数，不产出空的字段列表。"""
    caption, labels = ctx.get('caption', ''), T.field_labels(grid, k)
    head = caption + '。' if caption else ''
    if labels:
        return head + '表格字段：' + '、'.join(labels) + '。'
    return head + '共 %d 行 %d 列的表格。' % (len(grid) - k, len(grid[0]))


def table_units(tbl, ctx, section, table_id, block, budget):
    """一张表 → (单元列表, 概要)。规则同 table_ref.process_table，产出的是单元而不是 chunk：
    - 不加前缀：文档标题、章节、表标题由 Go 侧统一加；
    - 行号对外 1 起始（row_start、row_end 是原始 w:tr 的序号，含表头行）；
    - 不规则表单除了摘要，再产出逐行文本（table_text），填写的内容不丢。"""
    trs = live_rows(tbl)
    rows = read_rows(trs)
    info = {'table_id': table_id, 'block': block, 'kind': 'empty', 'n_header': 0, 'rows': len(rows),
            'cols': max([sum(c[1] for c in cells) for cells in rows] or [0]), 'nested': 0}
    if not any(t.strip() for cells in rows for t, _, _ in cells):
        return [], info                                       # 没有文字的表（占位、纯图片）：不产出单元
    nested = {i for i, tr in enumerate(trs) if any(tc.find(qn('w:tbl')) is not None for tc in tr.findall(qn('w:tc')))}
    if not nested and (info['cols'] == 1 or len(rows) == 1):
        info['kind'] = 'layout'                               # 版式表：加框的段落、签署栏。当文本处理，每格一行
        lines = [' | '.join(t.strip() for t, _, _ in cells if t.strip()) for cells in rows]
        return [{'type': 'text', 'text': text, 'block': block, 'section_path': list(section), 'role': 'body'}
                for text in lines if text], info
    rows, k, grid, headers, kind = analyze(trs)
    out = []

    def add(utype, text, r0, r1):
        out.append({'type': utype, 'text': text, 'block': block, 'table_id': table_id, 'kind': kind,
                    'row_start': r0 + 1, 'row_end': r1 + 1, 'n_header': k,
                    'caption': ctx.get('caption', ''), 'section_path': list(section)})

    if kind == 'two_col':
        spans = T.two_col_sentences(grid, k, ctx.get('caption', ''), skip=nested)
        single = len(grid) - k - len(nested) == 1            # 只有一行数据：这一行就是整表
        for r0, r1, text in spans:
            add('table_row' if r0 == r1 and not single else 'table_whole', text, r0, r1)
    elif kind == 'entity':
        for r0, r1, text in T.entity_sentences(grid, k, skip=nested):
            add('table_row', text, r0, r1)
    elif kind == 'irregular':
        add('table_summary', irregular_summary(ctx, grid, k), 0, len(rows) - 1)
        part, size, start, last = [], 0, None, 0             # 逐行文本按预算切分，每段是一个 table_text
        for r, text in form_lines(grid, k, nested, budget):
            if part and size + 1 + len(text) > budget:
                add('table_text', '\n'.join(part), start, last)
                part, size, start = [], 0, None
            if start is None:
                start = r
            size += len(text) + (1 if part else 0)
            part.append(text)
            last = r
        if part:
            add('table_text', '\n'.join(part), start, last)
    else:
        spans = T.row_texts(grid, k, skip=nested)
        whole = '\n'.join(t for _, _, t in spans)
        if spans and len(whole) <= min(T.SMALL_LIMIT, budget):
            add('table_whole', whole, spans[0][0], spans[-1][1])
        else:
            add('table_summary', summary_text(ctx, headers, grid, k, budget), 0, len(rows) - 1)
            for r0, r1, text in spans:
                add('table_row', text, r0, r1)

    # 嵌套表：内层表递归按同样流程处理，外层单元格的值（和这一列的列名）加在内层每一句前面
    for r in sorted(nested):
        if r < k or r >= len(grid):
            continue
        col = 0
        for ci, tc in enumerate(trs[r].findall(qn('w:tc'))):
            span = rows[r][ci][1] if ci < len(rows[r]) else 1
            inner_tables = tc.findall(qn('w:tbl'))
            col += span
            if not inner_tables:
                continue
            outer = [c for i, c in enumerate(grid[r]) if c.strip() and not col - span <= i < col]
            col_name = headers[col - span] if col - span < len(headers) else ''
            lead = ' '.join(outer + ([col_name] if col_name else []))
            for inner in inner_tables:
                for unit in table_units(inner, ctx, section, table_id, block, budget)[0]:
                    unit['text'] = (lead + ' ' + unit['text']).strip()
                    if unit['type'] != 'text':
                        unit.update(row_start=r + 1, row_end=r + 1)   # 引用定位指到外层这一行
                    out.append(unit)
    info.update(kind=kind, n_header=k, nested=len(nested))
    return out, info


# ----------------------------- 7. 整份文档 → 单元 -----------------------------
def build_units(doc, budget=800, doc_title=''):
    """整份 docx → dict：version / title / units / tables / figures / warnings。
    units 按文档顺序排列，分文本单元和表格单元两种形状：
      文本：{type: 'text', text, block, section_path, role}
      表格：{type: table_whole | table_row | table_summary | table_text, text, block, table_id, kind,
             row_start, row_end, n_header, caption, section_path}"""
    tracker, numbering = ContextTracker(doc_title), ListNumbering(doc)
    out = {'version': UNITS_VERSION, 'title': '', 'property_title': (doc.core_properties.title or '').strip(),
           'units': [], 'tables': [], 'figures': [], 'warnings': []}
    state = {'size': 0, 'tables': 0, 'title_seen': False}
    section = lambda: [t for _, t in tracker.headings]
    rels = doc.part.rels
    rel_target = lambda rId: (rels[rId].target_ref, rels[rId].reltype) if rId in rels else ('', '')

    def check(text):
        state['size'] += len(text)
        if state['size'] > MAX_TEXT:
            raise ValueError('document exceeds the extracted text limit')

    for kind, el, block, in_toc in walk_blocks(doc.element.body):
        if kind == 'tbl':
            state['tables'] += 1
            if state['tables'] > MAX_TABLES:
                raise ValueError('document exceeds the table limit')
            units, info = table_units(el, tracker.context(), section(), state['tables'], block, budget)
            out['tables'].append(info)
            out['units'].extend(units)
            for unit in units:
                check(unit['text'])
            if info['kind'] == 'empty':
                out['warnings'].append('表格 %d 没有内容' % info['table_id'])
            tracker.feed_table()
            continue
        para, text = Paragraph(el, doc), paragraph_text(el)
        name = style_name(para)
        if in_toc or TOC_STYLE_RE.match(name) or TOC_TITLE_RE.match(text) or TOC_LINE_RE.fullmatch(text):
            continue                                           # 目录不进索引
        if TITLE_RE.match(name) and not state['title_seen'] and not tracker.headings:
            state['title_seen'], out['title'] = True, text     # 文档标题不产出单元，标题文字由 Go 侧统一加
            continue
        level = heading_level(para)
        if level:
            if text:
                tracker.feed_paragraph(text.replace('\n', ' '), level)
            continue                                           # 标题本身不产出单元，文字进入章节路径
        for obj in find_objects(el, rel_target):
            out['figures'].append(dict(obj, index=len(out['figures']) + 1, block=block,
                                       section_path=section(), caption=''))
        if not text:
            continue                                           # 空段落、只有图的段落
        pr, marker = num_pr(para), ''
        if CAPTION_STYLE_RE.match(name) or T.is_caption(text) or is_figure_caption(text):
            role = 'caption'
        elif pr is not None or LIST_STYLE_RE.match(name):
            role = 'list'
            marker = numbering.marker(*pr) if pr is not None else ''
        elif SUBTITLE_RE.match(name):
            role = 'subtitle'
        else:
            role = 'body'
        emit = (marker + ' ' + text) if marker else text
        out['units'].append({'type': 'text', 'text': emit, 'block': block, 'section_path': section(), 'role': role})
        check(emit)
        tracker.feed_paragraph(text)

    captions = [(u['block'], u['text']) for u in out['units']
                if u['type'] == 'text' and u.get('role') == 'caption' and is_figure_caption(u['text'])]
    for fig in out['figures']:                                 # 图题：先找图的下一段，再找上一段
        below = [t for b, t in captions if b == fig['block'] + 1]
        above = [t for b, t in captions if b == fig['block'] - 1]
        fig['caption'] = (below or above or [''])[0]
    return out


def parse_document(payload, budget=800, doc_title=''):
    """docx 字节 → 单元 dict。"""
    return build_units(Document(io.BytesIO(payload)), budget, doc_title)


def table_structure(doc, table_id):
    """第 table_id 张顶层表的结构，给引用回看用：headers / grid / cells（带合并信息）/ markdown。"""
    trs, n = None, 0
    for kind, el, _, _ in walk_blocks(doc.element.body):
        if kind == 'tbl':
            n += 1
            if n == table_id:
                trs = live_rows(el)
                break
    if trs is None:
        raise ValueError('table %d not found' % table_id)
    rows = read_rows(trs)
    if not rows:
        return {'table_id': table_id, 'kind': 'empty', 'n_header': 0, 'headers': [], 'grid': [], 'cells': [], 'markdown': ''}
    _, k, grid, headers, kind = analyze(trs)
    at = {}
    for r, cells_row in enumerate(rows):                       # 先记下每个格子的起点，算纵向合并时要往下看
        col = 0
        for cell in cells_row:
            at[(r, col)] = cell
            col += cell[1]
    cells = []
    for r, cells_row in enumerate(rows):                       # 还原 rowspan / colspan，跳过纵向合并的延续格
        shown, col = [], 0
        for cell in cells_row:
            if cell[2] != 'continue':
                rowspan = 1
                while at.get((r + rowspan, col), ('', 1, None))[2] == 'continue':
                    rowspan += 1
                shown.append({'text': cell[0], 'colspan': cell[1], 'rowspan': rowspan})
            col += cell[1]
        cells.append(shown)
    return {'table_id': table_id, 'kind': kind, 'n_header': k, 'headers': headers, 'grid': grid, 'cells': cells,
            'markdown': T.to_markdown(grid, k)}


if __name__ == '__main__':
    import json
    import sys

    with open(sys.argv[1], 'rb') as handle:
        print(json.dumps(parse_document(handle.read(), int(sys.argv[2]) if len(sys.argv) > 2 else 800),
                         ensure_ascii=False, indent=1))
```

### 附录 C：`test_word_ref.py`

附录 B 的验收用例，对应第 14.1、14.2 节。用 python-docx 在内存里生成真实的 docx，不依赖 LibreOffice。

```python
# -*- coding: utf-8 -*-
"""word_ref.py 的验收用例。用 python-docx 在内存里生成真实的 docx，解析后核对单元。
运行方式：python test_word_ref.py，每个用例输出一行 PASS。"""
import io
import json
import re
import struct
import zipfile
import zlib

from docx import Document
from docx.enum.style import WD_STYLE_TYPE
from docx.oxml import parse_xml
from docx.oxml.ns import nsdecls

import word_ref as W

NS = (nsdecls('w', 'r') + ' xmlns:mc="http://schemas.openxmlformats.org/markup-compatibility/2006"'
      ' xmlns:v="urn:schemas-microsoft-com:vml"')


def build(setup):
    doc = Document()
    setup(doc)
    buf = io.BytesIO()
    doc.save(buf)
    return buf.getvalue()


def units(result, table=False):
    return [u for u in result['units'] if (u['type'] != 'text') == table]


def texts(result):
    return [u['text'] for u in units(result)]


def png():
    def chunk(tag, data):
        return struct.pack('>I', len(data)) + tag + data + struct.pack('>I', zlib.crc32(tag + data) & 0xffffffff)
    return (b'\x89PNG\r\n\x1a\n' + chunk(b'IHDR', struct.pack('>IIBBBBB', 1, 1, 8, 2, 0, 0, 0)) +
            chunk(b'IDAT', zlib.compress(b'\x00\xff\x00\x00')) + chunk(b'IEND', b''))


def raw_paragraph(doc, inner):
    p = doc.add_paragraph()
    p._p.getparent().replace(p._p, parse_xml('<w:p %s>%s</w:p>' % (NS, inner)))


def table(doc, rows, merges=(), deleted_rows=()):
    t = doc.add_table(rows=len(rows), cols=len(rows[0]))
    for r, row in enumerate(rows):
        for c, value in enumerate(row):
            t.cell(r, c).text = value
    for (r0, c0), (r1, c1) in merges:
        t.cell(r0, c0).merge(t.cell(r1, c1))
    for r in deleted_rows:
        t.rows[r]._tr.get_or_add_trPr().append(
            parse_xml('<w:del %s w:id="%d" w:author="a" w:date="2020-01-01T00:00:00Z"/>' % (nsdecls('w'), 100 + r)))
    return t


SALES = [
    ['大区', '省份', '销售额（万元）', '同比'],
    ['华东', '江苏', '100', '+5%'],
    ['', '浙江', '200', '-'],
    ['华南', '广东', '600', '+6%'],
    ['合计', '', '900', '+5%'],
    ['注：以上数据为初步统计。', '', '', ''],
]
SALES_MERGES = [((1, 0), (2, 0)), ((4, 0), (4, 1)), ((5, 0), (5, 3))]
SALES_LINES = [
    '华东：省份 江苏，销售额 100 万元，同比 +5%',
    '华东：省份 浙江，销售额 200 万元',
    '华南：省份 广东，销售额 600 万元，同比 +6%',
    '合计：销售额 900 万元，同比 +5%',
    '注：以上数据为初步统计。',
]
CTX = dict(caption='表3-1 各省销售额', section_path=['第三部分 经营情况', '3.2 分省销售'])


def lead_in(doc):
    doc.add_paragraph('XX公司2024年销售报告', style='Title')
    doc.add_paragraph('第三部分 经营情况', style='Heading 1')
    doc.add_paragraph('3.2 分省销售', style='Heading 2')
    doc.add_paragraph('')
    doc.add_paragraph('各省销售情况如下表所示。')
    doc.add_paragraph('表3-1 各省销售额')


def test_order_and_roles():
    def setup(doc):
        lead_in(doc)
        table(doc, SALES, SALES_MERGES)
        doc.add_paragraph('数据来源：财务部。')
    result = W.parse_document(build(setup))
    assert result['title'] == 'XX公司2024年销售报告'
    assert [(u['block'], u['role']) for u in units(result)] == [(5, 'body'), (6, 'caption'), (8, 'body')]
    assert all(u['section_path'] == ['第三部分 经营情况', '3.2 分省销售'] for u in result['units'])
    tb = units(result, table=True)
    assert [u['type'] for u in tb] == ['table_whole'], tb
    got = tb[0]
    assert (got['block'], got['table_id'], got['row_start'], got['row_end'], got['n_header'], got['kind'],
            got['caption']) == (7, 1, 2, 6, 1, 'data', '表3-1 各省销售额'), got
    assert got['text'].split('\n') == SALES_LINES, got['text']
    assert result['tables'] == [{'table_id': 1, 'block': 7, 'kind': 'data', 'n_header': 1, 'rows': 6, 'cols': 4, 'nested': 0}]
    json.dumps(result, ensure_ascii=False)


def test_text_extraction():
    def setup(doc):
        raw_paragraph(doc, '\n'.join([
            '<w:r><w:t xml:space="preserve">A\u00a0B\u3000 C</w:t><w:tab/><w:t>D\u200bE</w:t><w:br/><w:t>F</w:t></w:r>',
            '<w:r><w:br w:type="page"/></w:r>',
            '<w:r><w:t>G</w:t><w:instrText> PAGE </w:instrText></w:r>',
            '<w:r><w:fldChar w:fldCharType="begin"/></w:r><w:r><w:instrText>PAGE</w:instrText></w:r>'
            '<w:r><w:fldChar w:fldCharType="separate"/></w:r><w:r><w:t>12</w:t></w:r>'
            '<w:r><w:fldChar w:fldCharType="end"/></w:r>',
            '<w:r><w:rPr><w:vanish/></w:rPr><w:t>隐藏文字</w:t></w:r>',
            '<w:del w:id="1" w:author="a" w:date="2020-01-01T00:00:00Z"><w:r><w:delText>旧文字</w:delText></w:r></w:del>',
            '<w:ins w:id="2" w:author="a" w:date="2020-01-01T00:00:00Z"><w:r><w:t>新文字</w:t></w:r></w:ins>',
            '<w:hyperlink r:id="rId99"><w:r><w:t>链接文字</w:t></w:r></w:hyperlink>',
            '<mc:AlternateContent><mc:Choice Requires="wps"><w:r><w:t>图形文字</w:t></w:r></mc:Choice>'
            '<mc:Fallback><w:pict><v:shape><v:textbox><w:txbxContent><w:p><w:r><w:t>图形文字</w:t></w:r></w:p>'
            '</w:txbxContent></v:textbox></v:shape></w:pict></mc:Fallback></mc:AlternateContent>',
        ]))
    result = W.parse_document(build(setup))
    assert texts(result) == ['A B C DE\nFG12新文字链接文字图形文字'], texts(result)
    assert W.clean_text('  甲\u3000\u3000乙  \n\n  丙  ', keep_newlines=False) == '甲 乙 丙'
    assert W.clean_text('x\u200by\u00adz') == 'xyz'
    assert W.clean_text('x\x00y') == 'x\ufffdy' and W.clean_text('a\u00a0b\u2028c') == 'a b\nc'


def test_toc_skipped():
    def setup(doc):
        doc.add_paragraph('第一章 总则', style='Heading 1')
        doc.add_paragraph('目录', style='Heading 1')
        doc.add_paragraph('第一章 总则………………1')
        doc.add_paragraph('第二章 细则.......3')
        names = [style.name for style in doc.styles]
        for name, text in [('toc 1', '第一章 总则\t1'), ('toc 2', '1.1 目的\t1')]:
            style = doc.styles[name] if name in names else doc.styles.add_style(name, WD_STYLE_TYPE.PARAGRAPH)
            doc.add_paragraph(text, style=style)
        sdt = parse_xml('<w:sdt %s><w:sdtPr><w:docPartObj><w:docPartGallery w:val="Table of Contents"/>'
                        '<w:docPartUnique/></w:docPartObj></w:sdtPr><w:sdtContent><w:p><w:r><w:t>第三章 附则 9</w:t>'
                        '</w:r></w:p></w:sdtContent></w:sdt>' % nsdecls('w'))
        doc.element.body.insert(len(doc.element.body) - 1, sdt)
        content = parse_xml('<w:sdt %s><w:sdtPr/><w:sdtContent><w:p><w:r><w:t>内容控件里的正文。</w:t></w:r></w:p>'
                            '</w:sdtContent></w:sdt>' % nsdecls('w'))
        doc.element.body.insert(len(doc.element.body) - 1, content)
        doc.add_paragraph('增长率达到……')
        doc.add_paragraph('详见第三章。')
    result = W.parse_document(build(setup))
    assert texts(result) == ['内容控件里的正文。', '增长率达到……', '详见第三章。'], texts(result)
    assert all(u['section_path'] == ['第一章 总则'] for u in result['units'])


def test_outline_and_base_styles():
    def setup(doc):
        doc.add_paragraph('系统概述', style='Heading 1')
        p = doc.add_paragraph('部署要求')
        p._p.get_or_add_pPr().append(parse_xml('<w:outlineLvl %s w:val="1"/>' % nsdecls('w')))
        doc.add_paragraph('正文一')
        custom = doc.styles.add_style('节标题', WD_STYLE_TYPE.PARAGRAPH)
        custom.base_style = doc.styles['Heading 1']
        doc.add_paragraph('接口说明', style=custom)
        doc.add_paragraph('正文二')
        p = doc.add_paragraph('大纲级别 9 是正文')
        p._p.get_or_add_pPr().append(parse_xml('<w:outlineLvl %s w:val="9"/>' % nsdecls('w')))
    result = W.parse_document(build(setup))
    assert [u['section_path'] for u in units(result)] == [['系统概述', '部署要求'], ['接口说明'], ['接口说明']]
    assert units(result)[0]['block'] == 3 and units(result)[2]['block'] == 6


def add_numbering(doc, abstract_id, num_id, levels):
    numbering = doc.part.numbering_part.element
    lvls = ''
    for ilvl, fmt, text, fonts in levels:
        lvls += '<w:lvl w:ilvl="%d"><w:start w:val="1"/><w:numFmt w:val="%s"/><w:lvlText w:val="%s"/>%s</w:lvl>' % (
            ilvl, fmt, text, '<w:rPr><w:rFonts w:ascii="%s"/></w:rPr>' % fonts if fonts else '')
    first_num = numbering.find('{%s}num' % 'http://schemas.openxmlformats.org/wordprocessingml/2006/main')
    numbering.insert(list(numbering).index(first_num), parse_xml(
        '<w:abstractNum %s w:abstractNumId="%d">%s</w:abstractNum>' % (nsdecls('w'), abstract_id, lvls)))
    numbering.append(parse_xml('<w:num %s w:numId="%d"><w:abstractNumId w:val="%d"/></w:num>' % (nsdecls('w'), num_id, abstract_id)))


def numbered(doc, text, num_id, ilvl=0):
    p = doc.add_paragraph(text)
    p._p.get_or_add_pPr().append(parse_xml(
        '<w:numPr %s><w:ilvl w:val="%d"/><w:numId w:val="%d"/></w:numPr>' % (nsdecls('w'), ilvl, num_id)))
    return p


def test_list_numbering():
    def setup(doc):
        for text in ['打开应用', '选择文件', '点击导入']:
            doc.add_paragraph(text, style='List Number')
        for text in ['第一条要点', '第二条要点']:
            doc.add_paragraph(text, style='List Bullet')
        add_numbering(doc, 90, 90, [(0, 'chineseCounting', '%1、', ''), (1, 'decimal', '(%2)', '')])
        add_numbering(doc, 91, 91, [(0, 'decimal', '%1.', ''), (1, 'decimal', '%1.%2', '')])
        add_numbering(doc, 92, 92, [(0, 'decimalEnclosedCircle', '%1', '')])
        add_numbering(doc, 93, 93, [(0, 'bullet', '\uf0b7', 'Symbol')])
        add_numbering(doc, 94, 94, [(0, 'bullet', '○', '')])
        add_numbering(doc, 95, 95, [(0, 'none', '', '')])
        numbered(doc, '申请', 90)
        numbered(doc, '部门审核', 90, 1)
        numbered(doc, '复核', 90)
        numbered(doc, '总则', 91)
        numbered(doc, '范围', 91, 1)
        numbered(doc, '术语', 91, 1)
        numbered(doc, '职责', 91)
        numbered(doc, '复核', 92)
        numbered(doc, '归档', 92)
        numbered(doc, '符号项目', 93)
        numbered(doc, '圆圈项目', 94)
        numbered(doc, '无编号', 95)
        numbered(doc, 'numId 为 0', 0)
    result = W.parse_document(build(setup))
    assert texts(result) == [
        '1. 打开应用', '2. 选择文件', '3. 点击导入',
        '• 第一条要点', '• 第二条要点',
        '一、 申请', '(1) 部门审核', '二、 复核',
        '1. 总则', '1.1 范围', '1.2 术语', '2. 职责',
        '① 复核', '② 归档',
        '• 符号项目', '○ 圆圈项目', '无编号', 'numId 为 0',
    ], texts(result)
    assert all(u['role'] == 'list' for u in units(result))


def inject_ole(data, prog_id='Visio.Drawing.15', drawing=False):
    """把占位段落换成真实的 w:object（嵌入对象），并补上关系、部件和内容类型。"""
    marker = '<w:p><w:r><w:t>__OLE__</w:t></w:r></w:p>'
    preview = ('<w:drawing><wp:inline><wp:extent cx="1" cy="1"/><wp:docPr id="99" name="Object 1"/>'
               '<a:graphic><a:graphicData><pic:pic><a:blip r:embed="rId101"/></pic:pic></a:graphicData>'
               '</a:graphic></wp:inline></w:drawing>') if drawing else (
        '<v:shape id="_x0000_i1025" type="#_x0000_t75"><v:imagedata r:id="rId101" o:title=""/></v:shape>')
    namespaces = ' '.join('xmlns:%s="%s"' % pair for pair in [
        ('wp', 'http://schemas.openxmlformats.org/drawingml/2006/wordprocessingDrawing'),
        ('a', 'http://schemas.openxmlformats.org/drawingml/2006/main'),
        ('pic', 'http://schemas.openxmlformats.org/drawingml/2006/picture'),
        ('v', 'urn:schemas-microsoft-com:vml'), ('o', 'urn:schemas-microsoft-com:office:office')])
    obj = ('<w:p><w:r><w:object %s>%s<o:OLEObject Type="Embed" ProgID="%s" ShapeID="_x0000_i1025" '
           'DrawAspect="Content" ObjectID="_123" r:id="rId100"/></w:object></w:r></w:p>') % (namespaces, preview, prog_id)
    rels = ('<Relationship Id="rId100" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/package" '
            'Target="embeddings/Microsoft_Visio_Drawing1.vsdx"/>'
            '<Relationship Id="rId101" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/image" '
            'Target="media/ole_preview.png"/>')
    src, out = zipfile.ZipFile(io.BytesIO(data)), io.BytesIO()
    with zipfile.ZipFile(out, 'w', zipfile.ZIP_DEFLATED) as z:
        for item in src.infolist():
            content = src.read(item.filename)
            if item.filename == 'word/document.xml':
                xml = content.decode('utf-8')
                assert xml.count(marker) == 1, 'placeholder paragraph not found'
                content = xml.replace(marker, obj).encode('utf-8')
            elif item.filename == 'word/_rels/document.xml.rels':
                content = content.decode('utf-8').replace('</Relationships>', rels + '</Relationships>').encode('utf-8')
            elif item.filename == '[Content_Types].xml':
                content = content.decode('utf-8').replace(
                    '</Types>', '<Default Extension="vsdx" ContentType="application/vnd.ms-visio.drawing"/>'
                                '<Default Extension="png" ContentType="image/png"/></Types>'
                ).encode('utf-8')
            z.writestr(item, content)
        z.writestr('word/embeddings/Microsoft_Visio_Drawing1.vsdx', b'PK\x03\x04 dummy vsdx')
        z.writestr('word/media/ole_preview.png', png())
    return out.getvalue()


def test_figures():
    def setup(doc):
        doc.add_paragraph('3.3 流程说明', style='Heading 1')
        doc.add_picture(io.BytesIO(png()))
        doc.add_paragraph('图1 系统架构')
        doc.add_paragraph('流程如下图所示。')
        doc.add_paragraph('__OLE__')
        doc.add_paragraph('图2 审批流程')
        doc.add_paragraph('流程图', style='Caption')
    for drawing in (False, True):
        data = inject_ole(build(setup), drawing=drawing)
        result = W.parse_document(data)
        figures = [{k: f[k] for k in ('index', 'block', 'kind', 'prog_id', 'part', 'preview', 'caption')} for f in result['figures']]
        assert figures == [
            {'index': 1, 'block': 2, 'kind': 'image', 'prog_id': '', 'part': '', 'preview': 'word/media/image1.png',
             'caption': '图1 系统架构'},
            {'index': 2, 'block': 5, 'kind': 'visio', 'prog_id': 'Visio.Drawing.15',
             'part': 'word/embeddings/Microsoft_Visio_Drawing1.vsdx', 'preview': 'word/media/ole_preview.png',
             'caption': '图2 审批流程'},
        ], figures
        assert texts(result) == ['图1 系统架构', '流程如下图所示。', '图2 审批流程', '流程图'], texts(result)
        assert [u['role'] for u in units(result)] == ['caption', 'body', 'caption', 'caption']
        assert result['figures'][1]['section_path'] == ['3.3 流程说明']
    other = W.parse_document(inject_ole(build(lambda doc: doc.add_paragraph('__OLE__')), prog_id='Excel.Sheet.12'))
    assert other['figures'][0]['kind'] == 'ole' and other['figures'][0]['prog_id'] == 'Excel.Sheet.12'


def test_tables():
    def setup(doc):
        lead_in(doc)
        table(doc, SALES, SALES_MERGES)                                               # 1 整表
        large = [['序号', '省份', '销售额（万元）']] + [[str(i), '省份%d' % i, str(i * 10)] for i in range(1, 61)]
        doc.add_paragraph('表3-2 明细')
        table(doc, large)                                                             # 2 大表
        doc.add_paragraph('表3-3 型号参数对比')
        entity = [['型号', '项目', '参数'], ['XJ-200A', '额定功率', '1500W'], ['', '额定电压', '220V'],
                  ['XJ-200B', '额定功率', '2000W'], ['', '额定电压', '220V']]
        table(doc, entity, [((1, 0), (2, 0)), ((3, 0), (4, 0))])                     # 3 实体属性表
        doc.add_paragraph('附件3 项目立项申请表')
        form = [['项目名称', '', '申请部门', ''], ['预算总额', '', '申请日期', ''],
                ['项目简介', '', '', ''], ['审批意见', '部门意见： 签字： 日期：', '', '公司领导： 签字： 日期：']]
        table(doc, form, [((2, 1), (2, 3)), ((3, 1), (3, 2))])                        # 4 空白表单
        filled = [row[:] for row in form]
        filled[0][1], filled[0][3], filled[1][1], filled[1][3] = 'ERP 系统升级', '信息技术部', '85 万元', '2026-03-01'
        filled[2][1] = '对现有财务系统做升级，替换过期的中间件。'
        table(doc, filled, [((2, 1), (2, 3)), ((3, 1), (3, 2))])                      # 5 已填写的表单
        doc.add_paragraph('表3-4 部门联系人')
        outer = table(doc, [['部门', '联系人'], ['售后部', '']])
        inner = outer.cell(1, 1).add_table(3, 2)                                      # 6 嵌套表
        for r, row in enumerate([['姓名', '电话'], ['张三', '13800000001'], ['李四', '13900000002']]):
            for c, value in enumerate(row):
                inner.cell(r, c).text = value
        table(doc, SALES, SALES_MERGES, deleted_rows=(3,))                            # 7 带修订删除行
        table(doc, [['']])                                                            # 8 空表
        doc.add_paragraph('第九章 附则', style='Heading 1')
        table(doc, [['注意：本制度自发布之日起执行。'], ['解释权归财务部。']])                    # 9 版式表：一列
        table(doc, [['编制：财务部', '审核：办公室', '批准：总经理']])                         # 10 版式表：一行
    result = W.parse_document(build(setup))
    tb = units(result, table=True)
    by_table = {}
    for unit in tb:
        by_table.setdefault(unit['table_id'], []).append(unit)
    tail = units(result)[-3:]                                                           # 版式表当文本处理，属于"第九章 附则"
    assert [(u['block'], u['text'], u['section_path']) for u in tail] == [
        (20, '注意：本制度自发布之日起执行。', ['第九章 附则']), (20, '解释权归财务部。', ['第九章 附则']),
        (21, '编制：财务部 | 审核：办公室 | 批准：总经理', ['第九章 附则'])], tail
    assert [u['type'] for u in by_table[1]] == ['table_whole'] and by_table[1][0]['text'].split('\n') == SALES_LINES
    assert by_table[1][0]['caption'] == '表3-1 各省销售额'

    assert [u['type'] for u in by_table[2]] == ['table_summary'] + ['table_row'] * 60
    assert by_table[2][0]['text'] == ('表3-2 明细。列：序号、省份、销售额（万元）。共 60 行数据。'
                                      '省份取值：省份1、省份2、省份3、省份4、省份5、省份6、省份7、省份8、省份9、省份10……（共 60 个）。')
    assert by_table[2][1]['text'] == '省份1：销售额 10 万元' and (by_table[2][1]['row_start'], by_table[2][1]['row_end']) == (2, 2)
    assert by_table[2][-1]['row_end'] == 61

    assert [(u['type'], u['text'], u['row_start'], u['row_end']) for u in by_table[3]] == [
        ('table_row', 'XJ-200A：额定功率 1500W，额定电压 220V', 2, 3),
        ('table_row', 'XJ-200B：额定功率 2000W，额定电压 220V', 4, 5)], by_table[3]

    assert [u['type'] for u in by_table[4]] == ['table_summary', 'table_text']
    assert by_table[4][0]['text'] == '表格字段：项目名称、预算总额、项目简介、审批意见。'
    assert by_table[4][1]['text'] == ('项目名称 | 申请部门\n预算总额 | 申请日期\n项目简介\n'
                                      '审批意见 | 部门意见： 签字： 日期： | 公司领导： 签字： 日期：'), by_table[4][1]['text']
    assert by_table[4][1]['kind'] == 'irregular' and (by_table[4][1]['row_start'], by_table[4][1]['row_end']) == (1, 4)

    assert [u['type'] for u in by_table[5]] == ['table_summary', 'table_text']
    assert by_table[5][0]['text'] == '表格字段：项目名称、预算总额、项目简介、审批意见。'   # 已填写的表单：第一行不再被当成表头
    assert by_table[5][1]['text'].split('\n')[0] == '项目名称 | ERP 系统升级 | 申请部门 | 信息技术部', by_table[5][1]['text']
    assert '85 万元' in by_table[5][1]['text'] and '替换过期的中间件' in by_table[5][1]['text']

    assert [(u['type'], u['text'], u['row_start'], u['row_end'], u['table_id']) for u in by_table[6]] == [
        ('table_row', '售后部 联系人 张三：电话 13800000001', 2, 2, 6),
        ('table_row', '售后部 联系人 李四：电话 13900000002', 2, 2, 6)], by_table[6]

    assert [u['type'] for u in by_table[7]] == ['table_whole'] and by_table[7][0]['text'].split('\n') == [
        SALES_LINES[0], SALES_LINES[1], SALES_LINES[3], SALES_LINES[4]], by_table[7]
    assert (by_table[7][0]['row_start'], by_table[7][0]['row_end']) == (2, 5)

    assert 8 not in by_table and result['warnings'] == ['表格 8 没有内容']
    assert [(t['table_id'], t['kind'], t['nested']) for t in result['tables']] == [
        (1, 'data', 0), (2, 'data', 0), (3, 'entity', 0), (4, 'irregular', 0), (5, 'irregular', 0), (6, 'two_col', 1),
        (7, 'data', 0), (8, 'empty', 0), (9, 'layout', 0), (10, 'layout', 0)]
    assert [(t['table_id'], t['rows'], t['cols']) for t in result['tables'][-3:]] == [(8, 1, 1), (9, 2, 1), (10, 1, 3)]
    captions = [u['text'] for u in units(result) if u['role'] == 'caption']
    assert captions == ['表3-1 各省销售额', '表3-2 明细', '表3-3 型号参数对比', '表3-4 部门联系人'], captions


def test_multilevel_header_and_key_value():
    def setup(doc):
        doc.add_paragraph('大区')
        doc.add_paragraph('表1 年度对比')
        yearly = [['大区', '2023年', '', '2024年', ''], ['', '销售额（万元）', '同比', '销售额（万元）', '同比'],
                  ['华东', '300', '+4%', '330', '+10%'], ['华南', '250', '-2%', '260', '+4%']]
        table(doc, yearly, [((0, 1), (0, 2)), ((0, 3), (0, 4)), ((0, 0), (1, 0))])
        doc.add_paragraph('表2 XJ-200A 技术参数')
        table(doc, [['项目', '参数'], ['额定功率', '1500W'], ['净重', '12.5 kg']])
        table(doc, [['产品型号', 'XJ-200A'], ['额定电压', '220V']])
    result = W.parse_document(build(setup))
    tb = units(result, table=True)
    assert [(u['type'], u['n_header'], u['row_start'], u['row_end']) for u in tb[:2]] == [('table_whole', 2, 3, 4), ('table_whole', 1, 2, 3)]
    assert tb[0]['text'] == ('华东：2023年销售额 300 万元，2023年同比 +4%，2024年销售额 330 万元，2024年同比 +10%\n'
                             '华南：2023年销售额 250 万元，2023年同比 -2%，2024年销售额 260 万元，2024年同比 +4%'), tb[0]['text']
    assert tb[1]['text'] == 'XJ-200A 技术参数：额定功率 1500W，净重 12.5 kg'
    assert (tb[2]['type'], tb[2]['n_header'], tb[2]['text'], tb[2]['row_start']) == ('table_whole', 0, 'XJ-200A：额定电压 220V', 1)


def test_budget_and_limits():
    def setup(doc):
        lead_in(doc)
        table(doc, SALES, SALES_MERGES)
        doc.add_paragraph('附件 项目立项申请表')
        form = [['项目名称', '', '申请部门', ''], ['审批意见', '同意' * 40, '', '按计划执行' * 20]]
        table(doc, form, [((1, 1), (1, 2))])
    data = build(setup)
    result = W.parse_document(data, budget=60)
    tb = units(result, table=True)
    assert [u['type'] for u in tb] == (['table_summary'] + ['table_row'] * 5 +       # 5 行数据，整表超过 60 字：摘要 + 逐行
                                       ['table_summary'] + ['table_text'] * 5), [u['type'] for u in tb]
    form_text = [u['text'] for u in tb if u['type'] == 'table_text']
    assert all(len(u['text']) <= 60 for u in tb if u['type'] != 'table_summary'), [(u['type'], len(u['text'])) for u in tb]
    assert tb[0]['text'] == '表3-1 各省销售额。列：大区、省份、销售额（万元）、同比。共 5 行数据。'   # 预算小：摘要去掉取值
    assert form_text[0] == '项目名称 | 申请部门'
    assert form_text[1].startswith('审批意见 | 同意') and form_text[3].startswith('审批意见 | 按计划执行'), form_text
    assert ''.join(t[len('审批意见 | '):] for t in form_text[1:3]) == '同意' * 40            # 拆开不丢字
    assert ''.join(t[len('审批意见 | '):] for t in form_text[3:]) == '按计划执行' * 20
    assert (tb[-5]['row_start'], tb[-5]['row_end']) == (1, 1) and all(u['row_start'] == 2 for u in tb[-4:])
    assert W.parse_document(data)['units'][2]['type'] == 'table_whole'        # 默认预算 800：小表整表一个单元
    saved = W.MAX_TEXT
    W.MAX_TEXT = 20
    try:
        W.parse_document(data)
        raise AssertionError('limit not enforced')
    except ValueError as exc:
        assert 'text limit' in str(exc)
    finally:
        W.MAX_TEXT = saved


def test_table_structure():
    def setup(doc):
        lead_in(doc)
        table(doc, SALES, SALES_MERGES)
        table(doc, [['甲', '乙'], ['1', '2']])
    doc = Document(io.BytesIO(build(setup)))
    view = W.table_structure(doc, 1)
    assert view['kind'] == 'data' and view['n_header'] == 1
    assert view['headers'] == ['大区', '省份', '销售额（万元）', '同比']
    assert view['cells'][1][0] == {'text': '华东', 'colspan': 1, 'rowspan': 2}
    assert view['cells'][4][0] == {'text': '合计', 'colspan': 2, 'rowspan': 1}
    assert view['cells'][5][0]['colspan'] == 4 and len(view['grid']) == 6
    assert view['markdown'].split('\n')[0] == '| 大区 | 省份 | 销售额（万元） | 同比 |'
    assert W.table_structure(doc, 2)['headers'] == ['甲', '乙']
    assert W.table_structure(Document(io.BytesIO(build(lambda doc: doc.add_table(rows=0, cols=2)))), 1)['kind'] == 'empty'
    assert W.parse_document(build(lambda doc: doc.add_table(rows=0, cols=2)))['warnings'] == ['表格 1 没有内容']


if __name__ == '__main__':
    for name, fn in sorted(globals().items()):
        if name.startswith('test_'):
            fn()
            print('PASS', name)
```

### 附录 D：`test_table_ref.py`

原方案的验收用例，原样收录。它针对的是附录 A 里未被取代的那些函数，以及 A 原来的 `process_table`。后者已被 `table_units` 取代，相关的断言（前缀、从 0 起的行号、不规则表单只有一个摘要）以附录 C 为准，说明见第 15 节。

```python
# -*- coding: utf-8 -*-
"""table_ref.py 的验收用例。不依赖 python-docx：用标准库 XML 解析器构造 w:tbl / w:body。"""
import xml.etree.ElementTree as ET
from types import SimpleNamespace

import table_ref as T

NS = 'xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main"'


def tc(text, span=None, vm=None):
    pr = ''
    if span or vm:
        pr = '<w:tcPr>'
        if span:
            pr += '<w:gridSpan w:val="%d"/>' % span
        if vm == 'restart':
            pr += '<w:vMerge w:val="restart"/>'
        elif vm == 'continue':
            pr += '<w:vMerge/>'
        pr += '</w:tcPr>'
    return '<w:tc>%s<w:p><w:r><w:t xml:space="preserve">%s</w:t></w:r></w:p></w:tc>' % (pr, text)


def tbl(*trs, **kw):
    marks = kw.get('header_marks', 0)
    rows = ['<w:tr>' + ('<w:trPr><w:tblHeader/></w:trPr>' if i < marks else '') + ''.join(cells) + '</w:tr>'
            for i, cells in enumerate(trs)]
    return ET.fromstring('<w:tbl %s>%s</w:tbl>' % (NS, ''.join(rows)))


CTX = {'doc_title': 'XX公司2024年销售报告', 'section_path': '第三部分 经营情况 › 3.2 分省销售',
       'caption': '表3-1 各省销售额', 'lead_in': '各省销售情况如下表所示。'}

A = tbl(
    [tc('大区'), tc('省份'), tc('销售额（万元）'), tc('同比')],
    [tc('华东', vm='restart'), tc('江苏'), tc('100'), tc('+5%')],
    [tc('', vm='continue'), tc('浙江'), tc('200'), tc('-')],
    [tc('华南'), tc('广东'), tc('600'), tc('+6%')],
    [tc('合计', span=2), tc('900'), tc('+5%')],
    [tc('注：以上数据为初步统计。', span=4)],
)
A_XML = ET.tostring(A, encoding='unicode')


def bodies(result):
    return [c['body'] for c in result['chunks']]


def test_regular():
    r = T.process_table(A, CTX, 1)
    assert (r['kind'], r['n_header']) == ('data', 1), r['kind']
    assert [c['chunk_type'] for c in r['chunks']] == ['table_whole']
    assert bodies(r)[0].split('\n') == [
        '华东：省份 江苏，销售额 100 万元，同比 +5%',
        '华东：省份 浙江，销售额 200 万元',              # 占位符 '-' 被跳过
        '华南：省份 广东，销售额 600 万元，同比 +6%',
        '合计：销售额 900 万元，同比 +5%',               # 横向合并留下的空格子被跳过
        '注：以上数据为初步统计。',                      # 跨整行的备注原样输出
    ], bodies(r)[0]
    c = r['chunks'][0]
    assert (c['row_start'], c['row_end']) == (1, 5)
    assert c['text'].startswith('【XX公司2024年销售报告 › 第三部分 经营情况 › 3.2 分省销售 › 表3-1 各省销售额】\n')
    assert r['headers'] == ['大区', '省份', '销售额（万元）', '同比']
    print(r['chunks'][0]['text'])
    print()
    print(r['markdown'])
    print()
    print(r['html'])


def test_multilevel_header():
    B = tbl(
        [tc('大区', vm='restart'), tc('2023年', span=2), tc('2024年', span=2)],
        [tc('', vm='continue'), tc('销售额（万元）'), tc('同比'), tc('销售额（万元）'), tc('同比')],
        [tc('华东'), tc('300'), tc('+4%'), tc('330'), tc('+10%')],
        [tc('华南'), tc('250'), tc('-2%'), tc('260'), tc('+4%')],
    )
    r = T.process_table(B, CTX, 2)
    assert r['n_header'] == 2, r['n_header']
    assert r['headers'] == ['大区', '2023年销售额（万元）', '2023年同比', '2024年销售额（万元）', '2024年同比']
    assert bodies(r)[0].split('\n') == [
        '华东：2023年销售额 300 万元，2023年同比 +4%，2024年销售额 330 万元，2024年同比 +10%',
        '华南：2023年销售额 250 万元，2023年同比 -2%，2024年销售额 260 万元，2024年同比 +4%',
    ], bodies(r)


def test_key_value():
    kv_ctx = {'doc_title': 'XJ系列说明书', 'section_path': '3.1 技术参数', 'caption': '表3-1', 'lead_in': ''}
    KV = tbl([tc('项目'), tc('参数')], [tc('产品型号'), tc('XJ-200A')], [tc('额定功率'), tc('1500W')],
             [tc('额定电压'), tc('220V')], [tc('净重'), tc('12.5 kg')])
    r = T.process_table(KV, kv_ctx, 3)
    assert (r['kind'], r['n_header']) == ('two_col', 1)
    assert [c['chunk_type'] for c in r['chunks']] == ['table_whole']
    assert bodies(r) == ['XJ-200A：额定功率 1500W，额定电压 220V，净重 12.5 kg'], bodies(r)
    assert (r['chunks'][0]['row_start'], r['chunks'][0]['row_end']) == (1, 4)

    # 没有表头的键值表：第 0 行就是'产品型号 | XJ-200A'，不能被当成表头
    KV2 = tbl([tc('产品型号'), tc('XJ-200A')], [tc('额定功率'), tc('1500W')])
    r2 = T.process_table(KV2, kv_ctx, 4)
    assert r2['n_header'] == 0, r2['n_header']
    assert bodies(r2) == ['XJ-200A：额定功率 1500W'], bodies(r2)

    # 没有'型号'行：主语取表标题（去掉编号）
    KV3 = tbl([tc('项目'), tc('参数')], [tc('额定功率'), tc('1500W')], [tc('净重'), tc('12.5 kg')])
    r3 = T.process_table(KV3, dict(kv_ctx, caption='表3-1 XJ-200A 技术参数'), 5)
    assert bodies(r3) == ['XJ-200A 技术参数：额定功率 1500W，净重 12.5 kg'], bodies(r3)

    # 两列的普通数据表（表头具体）：逐行，带上列名和单位
    D2 = tbl([tc('省份'), tc('销售额（万元）')], [tc('江苏'), tc('100')], [tc('浙江'), tc('200')])
    r4 = T.process_table(D2, CTX, 6)
    assert r4['kind'] == 'two_col'
    assert bodies(r4) == ['江苏：销售额 100 万元', '浙江：销售额 200 万元'], bodies(r4)
    assert [c['chunk_type'] for c in r4['chunks']] == ['table_row', 'table_row']


def test_entity():
    E = tbl([tc('型号'), tc('项目'), tc('参数')],
            [tc('XJ-200A', vm='restart'), tc('额定功率'), tc('1500W')],
            [tc('', vm='continue'), tc('额定电压'), tc('220V')],
            [tc('XJ-200B', vm='restart'), tc('额定功率'), tc('2000W')],
            [tc('', vm='continue'), tc('额定电压'), tc('220V')])
    r = T.process_table(E, {'doc_title': 'd', 'section_path': 's', 'caption': '表3-1 型号参数对比', 'lead_in': ''}, 7)
    assert r['kind'] == 'entity', r['kind']
    assert bodies(r) == ['XJ-200A：额定功率 1500W，额定电压 220V', 'XJ-200B：额定功率 2000W，额定电压 220V'], bodies(r)
    assert [(c['row_start'], c['row_end']) for c in r['chunks']] == [(1, 2), (3, 4)]

    # 三列普通数据表，第一列也有纵向合并：表头具体，不能被当成实体属性表
    D3 = tbl([tc('大区'), tc('省份'), tc('销售额（万元）')],
             [tc('华东', vm='restart'), tc('江苏'), tc('100')],
             [tc('', vm='continue'), tc('浙江'), tc('200')],
             [tc('华南'), tc('广东'), tc('600')])
    r2 = T.process_table(D3, CTX, 8)
    assert r2['kind'] == 'data', r2['kind']
    assert bodies(r2)[0].split('\n') == ['华东：省份 江苏，销售额 100 万元', '华东：省份 浙江，销售额 200 万元',
                                         '华南：省份 广东，销售额 600 万元'], bodies(r2)


def test_irregular():
    F = tbl(
        [tc('项目名称'), tc(''), tc('申请部门'), tc('')],
        [tc('预算总额'), tc(''), tc('申请日期'), tc('')],
        [tc('项目简介'), tc('', span=3)],
        [tc('审批意见'), tc('部门意见： 签字： 日期：', span=2), tc('公司领导： 签字： 日期：')],
    )
    r = T.process_table(F, {'doc_title': 'XX公司管理制度', 'section_path': '附件3 项目立项申请表',
                            'caption': '', 'lead_in': ''}, 9)
    assert (r['kind'], r['n_header']) == ('irregular', 0), (r['kind'], r['n_header'])
    assert bodies(r) == ['表格字段：项目名称、预算总额、项目简介、审批意见。'], bodies(r)
    assert r['chunks'][0]['text'].startswith('【XX公司管理制度 › 附件3 项目立项申请表】\n')
    assert 'colspan="3"' in r['html'] and 'colspan="2"' in r['html']


def test_nested():
    inner = ('<w:tbl><w:tr>' + tc('姓名') + tc('电话') + '</w:tr>'
             '<w:tr>' + tc('张三') + tc('13800000001') + '</w:tr>'
             '<w:tr>' + tc('李四') + tc('13900000002') + '</w:tr></w:tbl>')
    cell = '<w:tc>' + inner + '</w:tc>'                 # 外层第 2 格：里面只有一张嵌套表
    N = tbl([tc('部门'), tc('联系人')], [tc('售后部'), cell])
    r = T.process_table(N, {'doc_title': 'd', 'section_path': 's', 'caption': '', 'lead_in': ''}, 10)
    assert bodies(r) == ['售后部 联系人 张三：电话 13800000001', '售后部 联系人 李四：电话 13900000002'], bodies(r)


def test_large_table():
    L = tbl([tc('序号'), tc('省份'), tc('销售额（万元）')], *[[tc(str(i)), tc('省份%d' % i), tc(str(i * 10))] for i in range(1, 61)])
    r = T.process_table(L, CTX, 11)
    assert len(r['chunks']) == 61, len(r['chunks'])
    assert r['chunks'][0]['chunk_type'] == 'table_summary'
    assert r['chunks'][0]['body'] == ('表3-1 各省销售额。列：序号、省份、销售额（万元）。共 60 行数据。'
                                      '省份取值：省份1、省份2、省份3、省份4、省份5、省份6、省份7、省份8、省份9、省份10……（共 60 个）。'), r['chunks'][0]['body']
    assert r['chunks'][1]['chunk_type'] == 'table_row'
    assert r['chunks'][1]['body'] == '省份1：销售额 10 万元', r['chunks'][1]['body']     # 序号列不当主语
    assert (r['chunks'][1]['row_start'], r['chunks'][1]['row_end']) == (1, 1)


def test_summary_values():
    r = T.process_table(A, CTX, 12)
    assert T.summary_text(CTX, r['headers'], r['grid'], 1) == (
        '表3-1 各省销售额。列：大区、省份、销售额（万元）、同比。共 5 行数据。'
        '大区取值：华东、华南、合计、注：以上数据为初步统计。（共 4 个）。')


def test_header_mark():
    M = tbl([tc('2024Q1'), tc('2024Q2')], [tc('100'), tc('120')], header_marks=1)
    r = T.process_table(M, {'doc_title': 'd', 'section_path': '', 'caption': '', 'lead_in': ''}, 13)
    assert r['n_header'] == 1, r['n_header']
    assert bodies(r) == ['100：2024Q2 120'], bodies(r)          # 两列表按逐行处理：左值：列名 右值


def test_context():
    def p(text, style=None):
        pr = '<w:pPr><w:pStyle w:val="%s"/></w:pPr>' % style if style else ''
        return '<w:p>%s<w:r><w:t>%s</w:t></w:r></w:p>' % (pr, text)
    body = ET.fromstring('<w:body %s>%s</w:body>' % (NS, ''.join([
        p('XX公司2024年销售报告', 'Title'), p('第三部分 经营情况', '1'), p('3.2 分省销售', '2'), p(''),
        p('各省销售情况如下表所示。'), p('表3-1 各省销售额'), A_XML, p('数据来源：财务部。')])))
    doc = SimpleNamespace(element=SimpleNamespace(body=body))
    names = {'Title': 'Title', '1': 'Heading 1', '2': 'Heading 2'}      # 模拟 python-docx 的 paragraph.style.name
    tracker = T.ContextTracker('XX公司2024年销售报告')
    kinds, ctx_at_table = [], None
    for kind, el in T.iter_blocks(doc):
        kinds.append(kind)
        if kind == 'p':
            style = el.find('.//' + T.qn('w:pStyle'))
            name = names.get(style.get(T.qn('w:val'))) if style is not None else None   # None = Normal
            tracker.feed_paragraph(T.para_text(el), T.heading_level(name))
        elif ctx_at_table is None:
            ctx_at_table = tracker.context()
    assert kinds == ['p'] * 6 + ['tbl', 'p'], kinds
    assert ctx_at_table == {'doc_title': 'XX公司2024年销售报告', 'section_path': '第三部分 经营情况 › 3.2 分省销售',
                            'caption': '表3-1 各省销售额', 'lead_in': '各省销售情况如下表所示。'}, ctx_at_table


def test_small_helpers():
    for text, want in [('表3-1 各省销售额', True), ('表 一 基本配置', True), ('续表4-1', True),
                       ('表面处理工艺', False), ('表2列出了各省数据', False), ('表示同意', False)]:
        assert T.is_caption(text) is want, text
    assert T.strip_caption_no('表3-1 XJ-200A 技术参数') == 'XJ-200A 技术参数'
    for name, want in [('Heading 1', 1), ('heading 2', 2), ('标题 3', 3), ('Normal', None), ('Title', None)]:
        assert T.heading_level(name) == want, name
    for h, want in [('销售额（万元）', ('销售额', '万元')), ('功率(W)', ('功率', 'W')), ('人数（人）', ('人数', '人')),
                    ('同比(%)', ('同比', '%')), ('同比（与上年相比）', ('同比（与上年相比）', '')), ('同比', ('同比', ''))]:
        assert T.split_name_unit(h) == want, h
    for v, u, want in [('1500W', 'W', '1500W'), ('8', '%', '8%'), ('100', '万元', '100 万元'), ('abc', '元', 'abc')]:
        assert T.with_unit(v, u) == want
    md = T.to_markdown(T.normalize(T.read_rows(A), 1), 1)
    assert md.split('\n')[0] == '| 大区 | 省份 | 销售额（万元） | 同比 |'
    assert md.split('\n')[3] == '| 华东 | 浙江 | 200 | - |'
    html = T.to_html(T.read_rows(A))
    assert '<td rowspan="2">华东</td>' in html and '<td colspan="2">合计</td>' in html
    assert html.count('<tr>') == html.count('</tr>') == 6


if __name__ == '__main__':
    for name, fn in sorted(globals().items()):
        if name.startswith('test_'):
            fn()
            print('PASS', name)
```
