package httpapp

var html = []byte(`<!doctype html>
<html lang="zh-CN">
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>Super Knowledge · 知识问答</title>
<link rel="stylesheet" href="/styles.css">

<div class="workspace">
  <aside class="rail" aria-label="工作区">
    <a class="brand" href="/" aria-label="Super Knowledge 首页">
      <span class="brand-mark" aria-hidden="true"><i></i><i></i><i></i></span>
      <span><strong>Super Knowledge</strong><small>知识工作台</small></span>
    </a>
    <div class="rail-main">
      <button id="new" class="new-button" type="button"><span aria-hidden="true">＋</span> 新会话</button>
      <button id="open-imports" class="rail-button" type="button"><span aria-hidden="true">▤</span> 导入资料</button>
      <div class="rail-rule"></div>
      <fieldset id="libraries">
        <legend>知识库</legend>
        <p id="library-empty">连接后显示可用知识库</p>
      </fieldset>
    </div>
    <details id="connection-settings" class="connection">
      <summary><span class="connection-indicator" aria-hidden="true"></span> 连接设置</summary>
      <label for="token">访问令牌</label>
      <input id="token" type="password" autocomplete="off" placeholder="输入访问令牌">
      <button id="connect" type="button">连接</button>
      <p id="connection" role="status"></p>
    </details>
  </aside>

  <main class="main">
    <header class="topbar">
      <div><p class="breadcrumb">工作台 <span aria-hidden="true">/</span> 知识问答</p><h1 id="conversation-title">知识问答</h1></div>
      <div class="top-actions">
        <button id="copy-answer" type="button" hidden>复制回答</button>
        <button id="show-sources" type="button" hidden>查看出处</button>
      </div>
    </header>
    <div id="conversation" class="conversation">
      <section id="welcome" class="welcome" aria-labelledby="welcome-title">
        <div class="welcome-symbol" aria-hidden="true"><span></span><span></span><span></span></div>
        <h2 id="welcome-title">从资料中找到答案</h2>
        <p>选择知识库后提问，点击回答中的引用可核对原文、表格或流程图节点。</p>
        <div class="suggestions" aria-label="试试这些提问">
          <button type="button" data-question="境内差旅的报销上限是多少？">差旅报销上限</button>
          <button type="button" data-question="订单退款需要满足哪些条件？">订单退款条件</button>
          <button type="button" data-question="物流赔付需要提供哪些资料？">物流赔付材料</button>
        </div>
      </section>
      <section id="prior-turns" aria-label="之前的对话"></section>
      <section id="response" class="turn" hidden>
        <div class="user-row"><p id="asked"></p></div>
        <article class="reply" aria-label="知识库回答">
          <header class="reply-header"><span class="reply-mark" aria-hidden="true">S</span><strong>知识库回答</strong></header>
          <div id="answer" class="answer" aria-live="polite"></div>
          <div id="inline-source" class="inline-source" hidden></div>
          <div id="answer-sources" class="answer-sources" hidden></div>
          <details class="trace"><summary>检索过程</summary><ol id="steps"></ol></details>
        </article>
      </section>
    </div>
    <div class="compose-area">
      <form id="chat" class="composer">
        <label for="question" class="visually-hidden">你的问题</label>
        <textarea required id="question" rows="2" placeholder="输入问题，或继续追问…"></textarea>
        <div class="composer-actions">
          <p id="status" role="status"></p>
          <button type="button" id="stop" hidden disabled>停止生成</button>
          <button type="submit" id="send" class="primary">发送</button>
        </div>
      </form>
    </div>
  </main>
</div>

<dialog id="imports" class="imports" aria-labelledby="imports-title">
  <header class="panel-head"><h2 id="imports-title">导入资料</h2><button id="close-imports" type="button">关闭</button></header>
  <div class="import-content">
    <div class="import-tabs" aria-label="文档类型">
      <button type="button" data-import="word" aria-pressed="true">Word</button>
      <button type="button" data-import="workbook" aria-pressed="false">Excel</button>
      <button type="button" data-import="pdf" aria-pressed="false">PDF</button>
    </div>
    <form id="word-upload" class="import-form">
      <label for="word-library">目标知识库</label><select id="word-library" required></select>
      <label for="word-file">Word 文件</label><input id="word-file" type="file" accept=".doc,.docx" required>
      <button type="submit" id="word-submit" class="primary" disabled>导入 Word</button>
      <p id="word-status" role="status"></p>
    </form>
    <form id="workbook-upload" class="import-form" hidden>
      <label for="workbook-library">目标知识库</label><select id="workbook-library" required></select>
      <label for="workbook-file">Excel 文件</label><input id="workbook-file" type="file" accept=".xlsx,.xls" required>
      <label for="workbook-header">表头行号</label><input id="workbook-header" type="number" min="1" max="1048576" value="1" required>
      <button type="submit" id="workbook-submit" class="primary" disabled>导入 Excel</button>
      <p id="workbook-status" role="status"></p>
    </form>
    <form id="pdf-upload" class="import-form" hidden>
      <label for="pdf-library">目标知识库</label><select id="pdf-library" required></select>
      <label for="pdf-file">PDF 文件</label><input id="pdf-file" type="file" accept=".pdf" required>
      <div class="panel-actions"><button type="submit" id="pdf-submit" class="primary" disabled>导入 PDF</button><button type="button" id="pdf-open" hidden>打开原件</button></div>
      <p id="pdf-status" role="status"></p>
    </form>
  </div>
</dialog>
<dialog id="catalog" class="catalog-panel" aria-labelledby="catalog-heading">
  <header class="panel-head"><div><h2 id="catalog-heading">知识库文档</h2><p id="catalog-library"></p></div><button id="close-catalog" type="button">关闭</button></header>
  <div class="catalog-main">
    <div class="catalog-tools">
      <button id="catalog-back" type="button" hidden>返回文档</button>
      <h3 id="catalog-title"></h3>
      <button id="catalog-refresh" type="button">刷新</button>
    </div>
    <p id="catalog-status" role="status"></p>
    <div id="catalog-items"></div>
    <nav id="catalog-pages" aria-label="分页" hidden></nav>
  </div>
</dialog>
<dialog id="source" class="source-panel" aria-labelledby="source-heading">
  <header class="panel-head"><div><h2 id="source-heading">原文出处</h2><p id="source-index"></p></div><button id="dismiss" type="button">关闭</button></header>
  <div class="source-main">
    <nav id="source-tabs" class="source-tabs" aria-label="切换引用" hidden></nav>
    <h3 id="source-title"></h3><p id="source-position"></p>
    <div id="source-worksheet"></div>
    <section id="source-excerpt" hidden aria-labelledby="source-excerpt-title">
      <h4 id="source-excerpt-title">原文片段</h4><div id="source-body"></div>
    </section>
  </div>
  <footer class="source-footer"><button id="source-download" type="button" hidden>下载原文</button></footer>
</dialog>
<script src="/flow.js" defer></script>
<script src="/markdown-it.js" defer></script>
<script src="/catalog.js" defer></script>
<script src="/app.js" defer></script>
</html>
`)
