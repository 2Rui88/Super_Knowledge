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
<article id="response" hidden>
  <h2>回答</h2><p id="asked"></p><div id="answer" aria-live="polite"></div>
  <details><summary>检索过程</summary><ol id="steps"></ol></details>
</article>
<dialog id="source"><button id="dismiss" type="button">关闭</button><h2 id="source-title"></h2><p id="source-position"></p><p id="source-body"></p></dialog>
</main>
<script src="/app.js" defer></script>
</html>
`)
