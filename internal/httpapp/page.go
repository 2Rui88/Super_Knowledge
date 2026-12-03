package httpapp

var html = []byte(`<!doctype html>
<html lang="zh-CN">
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>Super Knowledge</title>
<link rel="stylesheet" href="/styles.css">
<main>
<header>
  <div><h1>Super Knowledge</h1><p>知识库智能推理</p></div>
  <button id="new" type="button">新会话</button>
</header>
<form id="chat">
  <details><summary>资料范围与连接</summary>
    <label for="token">访问令牌</label><input id="token" type="password" autocomplete="off">
    <fieldset id="libraries"><legend>知识库</legend></fieldset>
    <p id="connection" role="status"></p>
  </details>
  <label for="question">你的问题</label>
  <textarea required id="question" rows="4" placeholder="例如：报销上限是多少？"></textarea>
  <div class="actions"><button type="submit" id="send">提问</button><button type="button" id="stop" disabled>停止</button></div>
</form>
<p id="status" role="status"></p>
<details>
  <summary>导入 Excel</summary>
  <form id="workbook-upload">
    <label for="workbook-library">知识库</label><select id="workbook-library" required></select>
    <label for="workbook-file">工作簿</label><input id="workbook-file" type="file" accept=".xlsx,.xls" required>
    <label for="workbook-header">表头行号</label><input id="workbook-header" type="number" min="1" max="1048576" value="1" required>
    <button type="submit" id="workbook-submit">导入</button>
    <p id="workbook-status" role="status"></p>
  </form>
</details>
<details>
  <summary>导入 Word</summary>
  <form id="word-upload">
    <label for="word-library">知识库</label><select id="word-library" required></select>
    <label for="word-file">Word 文件</label><input id="word-file" type="file" accept=".doc,.docx" required>
    <button type="submit" id="word-submit">导入</button>
    <p id="word-status" role="status"></p>
  </form>
</details>
<details><summary>导入 PDF</summary>
  <form id="pdf-upload"><label for="pdf-library">知识库</label><select id="pdf-library" required></select>
  <label for="pdf-file">PDF 文件</label><input id="pdf-file" type="file" accept=".pdf" required>
  <button id="pdf-submit" type="submit">导入</button><button type="button" id="pdf-open" hidden>打开原件</button><p id="pdf-status" role="status"></p></form>
</details>
<article id="response" hidden>
  <h2>回答</h2><p id="asked"></p><div id="answer" aria-live="polite"></div>
  <details><summary>检索过程</summary><ol id="steps"></ol></details>
</article>
<dialog id="source"><button id="dismiss" type="button">关闭</button><h2 id="source-title"></h2><p id="source-position"></p><div id="source-worksheet"></div><p id="source-body"></p><button id="source-download" type="button" hidden>下载原工作簿</button></dialog>
</main>
<script src="/app.js" defer></script>
</html>
`)
