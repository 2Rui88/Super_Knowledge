const element = (id) => document.getElementById(id);
const token = element("token");
token.value = sessionStorage.getItem("sk-token") || "";
let session = sessionStorage.getItem("sk-session") || crypto.randomUUID();
let active = null;
let lastAnswer = "";
let lastCitations = [];
sessionStorage.setItem("sk-session", session);

async function request(path, options = {}) {
  const headers = new Headers(options.headers);
  if (token.value) headers.set("Authorization", "Bearer " + token.value);
  const response = await fetch(path, { ...options, headers });
  if (!response.ok) {
    const error = await response.json().catch(() => ({}));
    throw new Error(error.error || "请求失败");
  }
  return response;
}

async function libraries() {
  try {
    const info = await (await request("/api/knowledge-bases")).json();
    const group = element("libraries");
    const remembered = new Map(Array.from(group.querySelectorAll("input"), item => [item.value, item.checked]));
    const destination = element("workbook-library");
    destination.replaceChildren();
    const wordDestination = element("word-library");
    wordDestination.replaceChildren();
    element("pdf-library").replaceChildren();
    for (const item of group.querySelectorAll(".library-item")) item.remove();
    element("library-empty").hidden = info.libraries.length > 0;
    element("library-empty").textContent = "当前没有可用知识库";
    for (const lib of info.libraries) {
      const row = document.createElement("div");
      row.className = "library-item";
      const label = document.createElement("label");
      const input = document.createElement("input");
      input.type = "checkbox";
      input.value = lib.id;
      input.checked = remembered.get(lib.id) ?? true;
      label.append(input, " " + lib.name);
      const documents = document.createElement("button");
      documents.type = "button";
      documents.className = "library-documents";
      documents.textContent = "文档";
      documents.setAttribute("aria-label", "查看" + lib.name + "的文档");
      documents.addEventListener("click", () => openCatalog(lib.id, lib.name));
      row.append(label, documents);
      group.append(row);
      if (lib.keyword && lib.embedding_model) destination.add(new Option(lib.name, lib.id));
      if (lib.keyword || lib.embedding_model) element("pdf-library").add(new Option(lib.name, lib.id));
      if (lib.keyword || lib.embedding_model) wordDestination.add(new Option(lib.name, lib.id));
    }
    element("workbook-submit").disabled = destination.length === 0;
    element("word-submit").disabled = wordDestination.length === 0;
    element("pdf-submit").disabled = element("pdf-library").length === 0;
    const uploadStatus = element("workbook-status");
    const noDestination = "当前没有同时启用关键词和向量索引的知识库。";
    if (!destination.length) uploadStatus.textContent = noDestination;
    else if (uploadStatus.textContent === noDestination) uploadStatus.textContent = "";
    element("connection").textContent = "模型 · " + info.model;
    element("connection-settings").dataset.state = "ready";
  } catch (error) {
    element("connection").textContent = error.message;
    element("connection-settings").dataset.state = "error";
    if (!token.value) element("connection-settings").open = true;
  }
}
function connect() {
  sessionStorage.setItem("sk-token", token.value);
  return libraries();
}
token.addEventListener("change", connect);
element("connect").addEventListener("click", connect);
token.addEventListener("keydown", event => {
  if (event.key === "Enter") { event.preventDefault(); connect(); }
});
element("open-imports").addEventListener("click", () => element("imports").showModal());
element("close-imports").addEventListener("click", () => element("imports").close());
element("close-catalog").addEventListener("click", () => element("catalog").close());
for (const button of document.querySelectorAll("[data-import]")) {
  button.addEventListener("click", () => {
    for (const tab of document.querySelectorAll("[data-import]")) {
      const selected = tab === button;
      tab.setAttribute("aria-pressed", String(selected));
      element(tab.dataset.import + "-upload").hidden = !selected;
    }
  });
}
for (const button of document.querySelectorAll("[data-question]")) {
  button.addEventListener("click", () => {
    const question = element("question");
    question.value = button.dataset.question;
    question.focus();
  });
}

const delay = (ms) => new Promise(resolve => setTimeout(resolve, ms));
const libraryPath = (library) => "/api/knowledge-bases/" + encodeURIComponent(library);
const terminalIngestion = new Set(["done", "failed", "dead", "cancelled"]);

async function monitorIngestion(library, job, status, button) {
  const base = libraryPath(library) + "/ingestions/";
  while (!terminalIngestion.has(job.state)) {
    if (job.state === "retry") {
      const next = job.next_attempt_at ? "，下次尝试 " + new Date(job.next_attempt_at).toLocaleTimeString() : "";
      status.textContent = "重试中" + next;
    } else if (job.pdf?.pages) {
      status.textContent = "共 " + job.pdf.pages + " 页，待解析 " + job.pdf.pending + " 页，待识别 " + job.pdf.waiting_vision + " 张图片。";
      if (job.pdf.retrying) {
        const next = job.pdf.next_attempt_at ? "，下次尝试 " + new Date(job.pdf.next_attempt_at).toLocaleTimeString() : "";
        status.append(job.pdf.retrying + " 个任务重试中" + next + "。");
      }
    } else if (job.kind === "doc.convert" && job.state !== "waiting") {
      status.textContent = "等待转换或转换中…";
    } else {
      status.textContent = job.state === "queued" ? "等待处理…" : "正在解析并建立索引…";
    }
    await delay(browserSettings.ingestionPoll);
    job = await (await request(base + encodeURIComponent(job.id))).json();
  }
  const failedPages = job.pdf?.failed_pages || [];
  if (job.state === "done") {
    status.textContent = "已导入 " + (job.pdf?.chunks ?? job.result?.chunks ?? 0) + " 个检索块。";
    if (failedPages.length) status.append("有 " + failedPages.length + " 页处理失败（" + failedPages.join("、") + "）。");
    if (job.pdf && !job.pdf.vision_enabled) status.append("未启用图片识别。");
    if (job.result?.word?.warnings?.length) status.append(" " + job.result.word.warnings.slice(0, 4).join("；"));
  } else {
    status.textContent = job.error || (job.state === "cancelled" ? "任务已取消。" : "入库失败。");
  }
  if (job.state !== "done" || failedPages.length) {
    const retry = document.createElement("button");
    retry.type = "button";
    retry.textContent = failedPages.length ? "重试失败页" : "重试";
    retry.onclick = async () => {
      button.disabled = retry.disabled = true;
      try {
        const next = await (await request(base + encodeURIComponent(job.id) + "/retry", { method: "POST" })).json();
        await monitorIngestion(library, next, status, button);
      } catch (error) {
        status.textContent = error.message + " ";
        status.append(retry);
        retry.disabled = false;
      } finally {
        button.disabled = false;
      }
    };
    status.append(" ", retry);
  }
  const documents = document.createElement("button");
  documents.type = "button";
  documents.textContent = "查看知识库文档";
  documents.onclick = () => {
    const name = [...element("libraries").querySelectorAll("input")]
      .find(input => input.value === library)?.parentElement.textContent.trim();
    element("imports").close();
    openCatalog(library, name || library);
  };
  status.append(" ", documents);
}

async function uploadDocument(prefix, route, event) {
  event.preventDefault();
  const file = element(prefix + "-file").files[0];
  const library = element(prefix + "-library").value;
  if (!file || !library) return;
  const button = element(prefix + "-submit");
  const status = element(prefix + "-status");
  button.disabled = true;
  status.textContent = "正在上传…";
  try {
    const filename = new TextEncoder().encode(file.name.normalize("NFC"));
    const digest = new Uint8Array(await crypto.subtle.digest("SHA-256", filename));
    const hash = Array.from(digest, byte => byte.toString(16).padStart(2, "0")).join("");
    const id = (prefix === "workbook" ? "excel" : "word") + "-" + hash;
    const form = new FormData();
    form.append("file", file);
    if (prefix === "workbook") form.append("header_row", element("workbook-header").value);
    const response = await request(libraryPath(library) + "/" + route + "/" + id, { method: "PUT", body: form });
    await monitorIngestion(library, await response.json(), status, button);
  } catch (error) {
    status.textContent = error.message;
  } finally {
    button.disabled = false;
  }
}

element("workbook-upload").addEventListener("submit", event => uploadDocument("workbook", "workbooks", event));
element("word-upload").addEventListener("submit", event => uploadDocument("word", "word", event));
element("pdf-upload").addEventListener("submit", async (event) => {
  event.preventDefault();
  const file = element("pdf-file").files[0];
  const library = element("pdf-library").value;
  if (!file || !library) return;
  const button = event.currentTarget.querySelector('button[type="submit"]');
  const status = element("pdf-status");
  const path = libraryPath(library) + "/pdfs";
  const form = new FormData();
  form.append("file", file);
  const open = element("pdf-open");
  open.hidden = true;
  button.disabled = true;
  status.textContent = "正在上传…";
  try {
    const job = await (await request(path, { method: "POST", body: form })).json();
    open.hidden = false;
    open.onclick = async () => {
      const tab = window.open("about:blank");
      if (!tab) return;
      tab.opener = null;
      try {
        const response = await request(path + "/" + encodeURIComponent(job.id) + "/original");
        const url = URL.createObjectURL(await response.blob());
        tab.location.replace(url);
        setTimeout(() => URL.revokeObjectURL(url), browserSettings.pdfURLLifetime);
      } catch (error) { tab.close(); status.textContent = error.message; }
    };
    await monitorIngestion(library, job, status, button);
  } catch (error) {
    status.textContent = error.message;
  } finally {
    button.disabled = false;
  }
});

let sourceImageURL = null;
let sourceRequest = 0;
const sourcePanel = element("source");
const clearSourceURL = () => {
  if (sourceImageURL) URL.revokeObjectURL(sourceImageURL);
  sourceImageURL = null;
};
sourcePanel.addEventListener("close", () => {
  if (sourcePanel.open) return;
  sourceRequest++;
  document.body.classList.remove("source-open");
  clearSourceURL();
  for (const button of document.querySelectorAll(".citation-button.active")) button.classList.remove("active");
});
document.addEventListener("keydown", event => {
  if (event.key === "Escape" && sourcePanel.open && !element("imports").open && !element("catalog").open) sourcePanel.close();
});

function renderInlineTable(inline, title, render) {
  if (!inline?.isConnected) return;
  const heading = document.createElement("h3");
  heading.textContent = "原文表格 · " + title;
  const table = document.createElement("div");
  table.className = "inline-table";
  render(table);
  inline.classList.add("table-preview");
  inline.replaceChildren(heading, table);
  inline.hidden = false;
}

function renderSourceExcerpt(target, content, names) {
  target.replaceChildren();
  const cited = new Set(names || []);
  const lines = String(content || "").split("\n");
  lines.forEach((line, index) => {
    const name = line.trimStart().match(/^「([^」]+)」/)?.[1];
    if (name && cited.has(name)) {
      const marked = document.createElement("mark");
      marked.textContent = line;
      target.append(marked);
    } else {
      target.append(line);
    }
    if (index < lines.length - 1) target.append("\n");
  });
}

async function showSource(reference, references = [reference], inline = element("inline-source")) {
  const ticket = ++sourceRequest;
  const current = () => sourcePanel.open && ticket === sourceRequest;
  const path = "/api/citations/" + encodeURIComponent(reference.id);
  const preview = element("source-worksheet");
  const position = element("source-position");
  const download = element("source-download");
  const excerpt = element("source-excerpt");
  const sourceBody = element("source-body");
  const tabs = element("source-tabs");
  const sourceIndex = Math.max(0, references.findIndex(item => item.id === reference.id));
  if (inline) {
    inline.classList.remove("table-preview");
    inline.replaceChildren();
    inline.hidden = true;
  }
  clearSourceURL();
  element("source-title").textContent = reference.title || "原文出处";
  element("source-index").textContent = "第 " + (sourceIndex + 1) + " 条，共 " + references.length + " 条";
  position.textContent = "正在加载原文…";
  sourceBody.textContent = "";
  excerpt.hidden = true;
  preview.replaceChildren();
  download.hidden = true;
  download.onclick = null;
  tabs.replaceChildren();
  tabs.hidden = references.length < 2;
  references.forEach((item, index) => {
    const button = document.createElement("button");
    button.type = "button";
    button.textContent = "引用 " + (index + 1);
    button.setAttribute("aria-current", String(item.id === reference.id));
    button.addEventListener("click", () => showSource(item, references, inline));
    tabs.append(button);
  });
  for (const button of document.querySelectorAll(".citation-button")) {
    button.classList.toggle("active", button.dataset.citationId === reference.id);
  }
  if (!sourcePanel.open) {
    if (matchMedia("(min-width:75rem)").matches) sourcePanel.show();
    else sourcePanel.showModal();
  }
  document.body.classList.add("source-open");
  sourcePanel.querySelector(".source-main").scrollTop = 0;
  try {
    const source = await (await request(path)).json();
    if (!current()) return;
    element("source-title").textContent = source.title || reference.title;
    const showExcerpt = () => {
      if (!source.content) return;
      renderSourceExcerpt(sourceBody, source.content, source.citation_nodes);
      excerpt.hidden = false;
    };
    if (!source.word?.figure_id) showExcerpt();
    position.textContent = source.sheet
      ? "工作表「" + source.sheet + "」 · 第 " + (source.rows || []).join("、") + " 行"
      : (source.section ? source.section + " · " : "") + "原文第 " + source.start_line + "–" + source.end_line + " 行";
    if (source.sheet || source.word) {
      download.hidden = false;
      download.textContent = source.word ? "下载原 Word 文档" : "下载原工作簿";
      download.onclick = async () => {
        try {
          const response = await request(path + "?view=download");
          const link = document.createElement("a");
          const url = URL.createObjectURL(await response.blob());
          link.href = url;
          const disposition = response.headers.get("Content-Disposition") || "";
          const encoded = disposition.match(/filename\*=UTF-8''([^;]+)/i);
          const plain = disposition.match(/filename="?([^";]+)/i);
          link.download = encoded ? decodeURIComponent(encoded[1]) : plain?.[1] || source.title;
          link.click();
          setTimeout(() => URL.revokeObjectURL(url), browserSettings.downloadURLLifetime);
        } catch (error) {
          if (current()) position.textContent = error.message;
        }
      };
    }
    if (source.pdf) {
      position.textContent = "PDF 第 " + source.pdf.page + " 页";
      download.hidden = false;
      download.textContent = "打开 PDF 原页";
      download.onclick = async () => {
        try {
          const blob = await (await request(path + "?view=pdf")).blob();
          if (!current()) return;
          clearSourceURL();
          sourceImageURL = URL.createObjectURL(blob);
          const viewer = document.createElement("iframe");
          viewer.title = source.title;
          viewer.width = "100%";
          viewer.height = "480";
          viewer.src = sourceImageURL + "#page=" + source.pdf.page;
          preview.replaceChildren(viewer);
        } catch (error) {
          if (current()) position.textContent = error.message;
        }
      };
      try {
        const image = await (await request(path + "?view=page")).blob();
        if (!current() || sourceImageURL) return;
        sourceImageURL = URL.createObjectURL(image);
        const img = new Image();
        img.className = "source-image";
        img.alt = "PDF 引用区域";
        img.src = sourceImageURL;
        preview.replaceChildren(img);
      } catch {
        if (current() && !sourceImageURL) preview.textContent = "可打开 PDF 原页核对。";
      }
      return;
    }
    if (source.word) {
      const word = source.word;
      const loc = word.figure_id ? "图片 " + word.figure_id : word.table_id ? "表 " + word.table_id :
        "正文块 " + source.start_line + "–" + source.end_line;
      position.textContent = (source.section ? source.section + " · " : "") + loc;
      if (word.figure_id) {
        const meta = await (await request(path + "?view=figure")).json();
        if (!current()) return;
        const visio = meta.figure?.kind === "visio" || Boolean(meta.flow);
        if (!visio) showExcerpt();
        if (meta.figure?.caption) position.textContent += " · " + meta.figure.caption;
        const parsedFlow = meta.flow?.status === "parsed" && meta.flow.nodes?.length;
        if (meta.figure?.visio_format === "vsd" && !parsedFlow) {
          position.textContent += " · 连线结构未能确认";
        }
        if (!meta.available) {
          preview.textContent = "原图暂不可预览。";
          return;
        }
        try {
          const blob = await (await request(path + "?view=image")).blob();
          if (!current()) return;
          sourceImageURL = URL.createObjectURL(blob);
          const caption = meta.figure?.caption || loc;
          if (visio) {
            const render = target => renderVisioOriginal(target, meta.flow, source.citation_nodes,
              source.citation_edges, word.nodes, sourceImageURL, meta.figure?.preview_regions,
              meta.figure?.preview_routes, caption);
            render(preview);
            if (inline?.isConnected) {
              inline.hidden = false;
              render(inline);
            }
          } else {
            const img = new Image();
            img.className = "source-image";
            img.alt = caption;
            img.src = sourceImageURL;
            preview.replaceChildren(img);
          }
        } catch {
          if (current()) preview.textContent = "原图暂不可预览。";
        }
      } else if (word.table_id) {
        const table = await (await request(path + "?view=table")).json();
        if (current()) {
          renderWordTable(preview, table, word.row_ranges || []);
          renderInlineTable(inline, source.title, target => renderWordTable(target, table, word.row_ranges || []));
        }
      }
      return;
    }
    if (source.sheet) {
      const sheet = await (await request(path + "?view=worksheet")).json();
      if (current()) {
        renderWorksheet(preview, sheet.records);
        renderInlineTable(inline, source.title, target => renderWorksheet(target, sheet.records));
      }
    }
  } catch (error) {
    if (current()) position.textContent = error.message;
  }
}

function renderWordTable(target, data, ranges) {
  const table = document.createElement("table");
  table.className = "reference-table";
  const body = table.createTBody();
  for (const [index, cells] of data.cells.entries()) {
    const row = body.insertRow();
    if (ranges.some(([start, end]) => start <= index + 1 && index + 1 <= end)) {
      row.className = "source-highlight";
    }
    for (const cell of cells) {
      const element = document.createElement(index < data.n_header ? "th" : "td");
      element.rowSpan = cell.rowspan;
      element.colSpan = cell.colspan;
      element.textContent = cell.text;
      row.append(element);
    }
  }
  target.replaceChildren(table);
}

function renderWorksheet(target, records) {
  const columns = new Map();
  for (const row of records) {
    for (const field of row.fields) columns.set(field.column, field.name);
  }
  const ordered = Array.from(columns.entries()).sort((a, b) => a[0] - b[0]);
  const table = document.createElement("table");
  table.className = "reference-table";
  const header = table.createTHead().insertRow();
  for (const name of ["Excel 行号", ...ordered.map(([, name]) => name)]) {
    const cell = document.createElement("th");
    cell.scope = "col";
    cell.textContent = name;
    header.append(cell);
  }
  const body = table.createTBody();
  for (const record of records) {
    const row = body.insertRow();
    row.className = "source-highlight";
    const values = new Map(record.fields.map((field) => [field.column, field.value]));
    row.insertCell().textContent = record.row;
    for (const [column] of ordered) row.insertCell().textContent = values.get(column) ?? "";
  }
  target.replaceChildren(table);
}

const answerMarkdown = window.markdownit({ html: false, breaks: true });
const eastAsianLetter = /[\p{Script=Han}\p{Script=Hiragana}\p{Script=Katakana}\p{Script=Hangul}]/u;
const openingPunctuation = /[\p{Ps}\p{Pi}"']/u;
const closingPunctuation = /[\p{Pe}\p{Pf}"'。！？：；，、]/u;

// Allow bold CJK phrases with adjacent quotes, such as 按**「正文」**执行.
answerMarkdown.inline.State = class extends answerMarkdown.inline.State {
  scanDelims(start, canSplitWord) {
    const delimiter = super.scanDelims(start, canSplitWord);
    if (this.src[start] === "*" && delimiter.length >= 2) {
      const before = this.src[start - 1] || "";
      const after = this.src[start + delimiter.length] || "";
      if (eastAsianLetter.test(before) && openingPunctuation.test(after)) delimiter.can_open = true;
      if (closingPunctuation.test(before) && eastAsianLetter.test(after)) delimiter.can_close = true;
    }
    return delimiter;
  }
};

answerMarkdown.inline.ruler.before("autolink", "answer_reference", (state, silent) => {
  if (!state.src.startsWith('<ref id="', state.pos)) return false;
  const match = /^<ref id="(chunk:\/\/[0-9]+)"\/>/.exec(state.src.slice(state.pos, state.posMax));
  if (!match) return false;
  if (!silent) state.push("answer_reference", "", 0).content = match[1];
  state.pos += match[0].length;
  return true;
});
answerMarkdown.renderer.rules.answer_reference = (tokens, index) =>
  `<span data-answer-reference="${tokens[index].content}"></span>`;
answerMarkdown.renderer.rules.image = (tokens, index) => answerMarkdown.utils.escapeHtml(tokens[index].content);
answerMarkdown.renderer.rules.table_open = () => '<div class="answer-table"><table>\n';
answerMarkdown.renderer.rules.table_close = () => "</table></div>\n";
answerMarkdown.renderer.rules.text = (tokens, index, _options, env) => {
  const text = tokens[index].content;
  return answerMarkdown.utils.escapeHtml(env.streaming ? text.replace(/\*{2,}/g, "") : text);
};

function renderAnswer(target, text, citations, inline, streaming = false) {
  const byHandle = new Map(citations.map((item, index) => [item.handle, [item, index + 1]]));
  // The parser escapes raw HTML and filters unsafe link destinations.
  target.innerHTML = answerMarkdown.render(text, { streaming });
  for (const placeholder of target.querySelectorAll("[data-answer-reference]")) {
    const entry = byHandle.get(placeholder.dataset.answerReference);
    if (!entry) {
      placeholder.remove();
      continue;
    }
    const [reference, index] = entry;
    const button = document.createElement("button");
    button.type = "button";
    button.className = "citation-button";
    button.dataset.citationId = reference.id;
    button.textContent = String(index);
    button.title = reference.title;
    button.setAttribute("aria-label", "引用 " + index + "，" + (reference.title || "打开原文"));
    button.addEventListener("click", () => showSource(reference, citations, inline));
    // Keep the citation operable when the model places it inside a Markdown link.
    const link = placeholder.closest("a");
    if (link) {
      link.after(button);
      placeholder.remove();
    } else {
      placeholder.replaceWith(button);
    }
  }
}

function showAnswer(text, citations, streaming = false) {
  const inline = element("inline-source");
  renderAnswer(element("answer"), text, citations, inline, streaming);
  const sources = element("answer-sources");
  sources.hidden = !citations.length;
  sources.replaceChildren();
  citations.forEach((reference, index) => {
    const button = document.createElement("button");
    button.type = "button";
    button.textContent = (index + 1) + " · " + (reference.title || "原文出处");
    button.addEventListener("click", () => showSource(reference, citations, inline));
    sources.append(button);
  });
}

function archiveTurn() {
  if (!lastAnswer) return;
  const oldTurn = document.createElement("section");
  oldTurn.className = "turn";
  const question = document.createElement("div");
  question.className = "user-row";
  const text = document.createElement("p");
  text.textContent = element("asked").textContent;
  question.append(text);
  const reply = document.createElement("article");
  reply.className = "reply";
  const header = element("response").querySelector(".reply-header").cloneNode(true);
  const answer = document.createElement("div");
  answer.className = "answer";
  const inline = document.createElement("div");
  inline.className = "inline-source";
  inline.hidden = true;
  renderAnswer(answer, lastAnswer, lastCitations, inline);
  reply.append(header, answer, inline);
  oldTurn.append(question, reply);
  element("prior-turns").append(oldTurn);
}

async function stream(state) {
  while (active === state && !state.done) {
    const response = await request("/api/agent-runs/" + state.id + "/events?after=" + state.cursor);
    const reader = response.body.getReader();
    const decoder = new TextDecoder();
    let buffer = "";
    try {
      while (active === state && !state.done) {
        const { value, done } = await reader.read();
        if (done) break;
        buffer += decoder.decode(value, { stream: true });
        let end;
        while ((end = buffer.indexOf("\n\n")) >= 0) {
          const message = buffer.slice(0, end);
          buffer = buffer.slice(end + 2);
          const id = Number(message.match(/^id: (\d+)$/m)?.[1]);
          const kind = message.match(/^event: (.+)$/m)?.[1];
          const data = message.match(/^data: (.+)$/m)?.[1];
          if (id > state.cursor && kind && data) {
            update(state, kind, JSON.parse(data));
            state.cursor = id;
          }
        }
      }
    } finally {
      await reader.cancel().catch(() => {});
    }
    if (!state.done) {
      const current = await (await request("/api/agent-runs/" + state.id)).json();
      if (["completed", "stopped", "failed"].includes(current.status)) {
        update(state, "complete", current);
      } else {
        await delay(browserSettings.streamPoll);
      }
    }
  }
}

function update(state, kind, data) {
  if (kind === "answer_delta") {
    state.text += data.text;
    showAnswer(state.text, [], true);
  } else if (kind === "answer_reset") {
    state.text = "";
    showAnswer("", []);
  } else if (kind === "tool_result") {
    const li = document.createElement("li");
    const name = data.tool === "search_knowledge" ? "搜索知识库" : "补读原文";
    li.textContent = name + " · " + data.matches + " 个片段 · " + data.took_ms + " ms";
    element("steps").append(li);
    element("status").textContent = "正在核对资料…";
  } else if (["complete", "stopped", "error"].includes(kind)) {
    state.done = true;
    lastAnswer = data.answer || "";
    lastCitations = data.citations || [];
    showAnswer(lastAnswer, lastCitations);
    element("copy-answer").hidden = !lastAnswer;
    element("show-sources").hidden = !lastCitations.length;
    element("status").textContent = {
      completed: "回答已保存", stopped: "已停止", failed: "回答中断，可重新提问"
    }[data.status] || "";
  }
}

function controls(busy) {
  element("send").disabled = busy;
  element("stop").disabled = !busy || !active;
  element("stop").hidden = !busy || !active;
  element("send").hidden = busy && !!active;
  element("new").disabled = busy;
}

element("chat").addEventListener("submit", async (event) => {
  event.preventDefault();
  const question = element("question").value.trim();
  if (!question) return;
  controls(true);
  element("status").textContent = "正在创建回答…";
  const libraries = Array.from(element("libraries").querySelectorAll("input:checked"), (input) => input.value);
  if (element("libraries").querySelector("input") && libraries.length === 0) {
    element("status").textContent = "请至少选择一个知识库。";
    controls(false);
    return;
  }
  try {
    const response = await request("/api/sessions/" + session + "/agent-runs", {
      method: "POST", headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ question, client_request_id: crypto.randomUUID(), knowledge_base_ids: libraries })
    });
    const run = await response.json();
    const resume = { id: run.run_id, question };
    sessionStorage.setItem("sk-run", JSON.stringify(resume));
    archiveTurn();
    element("question").value = "";
    await attach(resume);
  } catch (error) {
    element("status").textContent = error.message;
  } finally {
    controls(false);
  }
});

async function attach(run) {
  const state = { id: run.id, cursor: 0, done: false, text: "" };
  active = state;
  controls(true);
  lastAnswer = "";
  lastCitations = [];
  element("copy-answer").hidden = true;
  element("show-sources").hidden = true;
  element("welcome").hidden = true;
  element("conversation-title").textContent = run.question;
  element("inline-source").hidden = true;
  element("inline-source").classList.remove("table-preview");
  element("inline-source").replaceChildren();
  if (sourcePanel.open) sourcePanel.close();
  element("response").hidden = false;
  element("asked").textContent = run.question;
  element("steps").replaceChildren();
  showAnswer("", []);
  requestAnimationFrame(() => element("response").scrollIntoView({block:"end"}));
  try {
    for (let attempt = 0; !state.done; attempt++) {
      try {
        await stream(state);
      } catch (error) {
        if (active !== state || attempt >= browserSettings.reconnectTries) throw error;
        element("status").textContent = "连接中断，正在恢复…";
        await delay(browserSettings.reconnectDelay * (attempt + 1));
      }
    }
  } finally {
    if (active === state) active = null;
    controls(false);
  }
}

element("stop").addEventListener("click", async () => {
  if (!active) return;
  try { await request("/api/agent-runs/" + active.id + "/stop", { method: "POST" }); }
  catch (error) { element("status").textContent = error.message; }
});
element("new").addEventListener("click", () => {
  session = crypto.randomUUID();
  sessionStorage.setItem("sk-session", session);
  sessionStorage.removeItem("sk-run");
  element("question").value = "";
  element("response").hidden = true;
  element("prior-turns").replaceChildren();
  element("welcome").hidden = false;
  element("conversation-title").textContent = "知识问答";
  element("copy-answer").hidden = true;
  element("show-sources").hidden = true;
  lastAnswer = "";
  lastCitations = [];
  if (sourcePanel.open) sourcePanel.close();
  element("status").textContent = "";
  element("question").focus();
});
element("dismiss").addEventListener("click", () => sourcePanel.close());
element("copy-answer").addEventListener("click", async () => {
  try {
    await navigator.clipboard.writeText(lastAnswer.replace(/<ref id="chunk:\/\/\d+"\/>/g, ""));
    element("status").textContent = "已复制回答";
  } catch {
    element("status").textContent = "无法访问剪贴板，请选中文本后复制。";
  }
});
element("show-sources").addEventListener("click", () => {
  if (lastCitations.length) showSource(lastCitations[0], lastCitations);
});
libraries().then(() => {
  try {
    const run = JSON.parse(sessionStorage.getItem("sk-run"));
    if (run?.id) attach(run).catch(error => { element("status").textContent = error.message; });
  } catch {
    sessionStorage.removeItem("sk-run");
  }
});
