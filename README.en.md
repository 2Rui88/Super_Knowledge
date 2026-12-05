<h1 align="center">Super Knowledge</h1>

<p align="center">
  <a href="README.en.md"><img src="docs/badges/readme-en.svg" alt="English (current language)"></a>
  <a href="README.md"><img src="docs/badges/readme-zh-cn.svg" alt="简体中文"></a>
</p>

**Ask what happens next in a flowchart. Click a citation to see the exact arrow on the original diagram.**

Suppose you ask, “What happens once the project enters construction?” Finding the words “construction phase” only gets you so far. Super Knowledge reads the steps, arrow directions, and branch conditions in supported Visio diagrams embedded in Word. The answer tells you what happens next, and the citation lets you verify the sequence on the diagram itself.

The screenshots below show real conversations in the workbench using one engineering design document in the Word `.doc` format. The interface and source material are in Chinese. Organization names in the diagram headers are hidden.

## Process control · Find the construction branch among 56 connections

The full diagram has **53 steps and 56 connections**. Ask what happens in the construction phase, and the answer points to “Organize on-site services” (370), followed by “Provide on-site design support” (380). Open the citation to zoom in on the relevant arrow.

**Full original diagram**

![Original Visio diagram for engineering design process control, with roles and branches for design, construction, and post-commissioning.](docs/screenshots/word-workflow/process-control-original.png)

**Question and answer**

![The workbench shows the two steps after entering construction, with clickable citations.](docs/screenshots/word-workflow/process-control-conversation.png)

**Open the citation**

![The original diagram zooms in on the construction branch. A blue highlight marks the arrow from the phase decision to the step for organizing on-site services.](docs/screenshots/word-workflow/process-control-citation.png)

## Design changes · Follow the review path for a minor change

This diagram has **21 steps and 21 connections**. Standard and major changes follow a separate branch. Ask what happens after a minor change passes its check, then verify the route from “Check” (070) to “Review” (080).

**Full original diagram**

![Original Visio diagram for design changes, showing branches for minor, standard, and major changes.](docs/screenshots/word-workflow/design-change-original.png)

**Question and answer**

![The workbench explains that a minor design change goes to Check 070 and then to Review 080 if it passes.](docs/screenshots/word-workflow/design-change-conversation.png)

**Open the citation**

![The original diagram highlights the minor-change branch and its connections to the check and review steps.](docs/screenshots/word-workflow/design-change-citation.png)

## Design with provisional inputs · Check what to revise and where to record the result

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
