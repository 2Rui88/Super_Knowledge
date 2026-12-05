<h1 align="center">Super Knowledge</h1>

<p align="center">
  <a href="README.en.md"><img src="docs/badges/readme-en.svg" alt="English"></a>
  <a href="README.md"><img src="docs/badges/readme-zh-cn.svg" alt="简体中文（当前语言）"></a>
</p>

**流程图有几十个步骤，问一句，就能顺着答案回到原图，核对该走哪条箭头。**

碰到「进入施工阶段后，接下来做什么？」这类问题，搜到「施工阶段」几个字只是开始。Super Knowledge 会读取 Word 内嵌 Visio 图里的步骤、箭头方向和分支条件。回答给出步骤，点击引用就能在原图上核对先后顺序。

下面的截图来自同一份工程设计 Word（.doc）文档在工作台里的真实问答。图头的单位名称已隐藏。

## 过程控制 · 从 56 条连线里找到施工分支

完整流程有 **53 个步骤、56 条连线**。问施工阶段的下一步，回答会指出先「组织实施工地服务（370）」，再到「工代服务（380）」。引用可以放大来看对应的箭头。

**完整原图**

![工程设计过程控制的完整 Visio 原图，包含多个岗位和设计、施工、投产后的分支。](docs/screenshots/word-workflow/process-control-original.png)

**实际问答**

![工作台回答施工阶段后的两个步骤，并提供可点击的引用编号。](docs/screenshots/word-workflow/process-control-conversation.png)

**打开引用**

![原图定位到施工阶段分支，蓝色标出从判断阶段走向组织实施工地服务的箭头。](docs/screenshots/word-workflow/process-control-citation.png)

## 设计更改 · 找准小型变更的校核路线

这张图有 **21 个步骤、21 条连线**。一般和重大变更在图上走另一条分支。问小型变更校核通过后去哪一步，就能核对「校核（070）→ 审核（080）」这段路线。

**完整原图**

![设计和开发更改的完整 Visio 原图，包含小型、一般和重大设计变更的分支。](docs/screenshots/word-workflow/design-change-original.png)

**实际问答**

![工作台回答小型设计变更进入校核 070，通过后进入审核 080。](docs/screenshots/word-workflow/design-change-conversation.png)

**打开引用**

![同一张 Visio 图中，小型设计变更分支的校核和审核连线已高亮。](docs/screenshots/word-workflow/design-change-citation.png)

## 例外转呈设计 · 看清要改什么、结果填在哪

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
