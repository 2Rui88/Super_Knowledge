const element = (id) => document.getElementById(id);
const token = element("token");
token.value = sessionStorage.getItem("sk-token") || "";
let session = sessionStorage.getItem("sk-session") || crypto.randomUUID();
let active = null;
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
    const destination = element("workbook-library");
    destination.replaceChildren();
    const wordDestination = element("word-library");
    wordDestination.replaceChildren();
    element("pdf-library").replaceChildren();
    for (const label of group.querySelectorAll("label")) label.remove();
    for (const lib of info.libraries) {
      const label = document.createElement("label");
      const input = document.createElement("input");
      input.type = "checkbox";
      input.value = lib.id;
      input.checked = true;
      label.append(input, " " + lib.name);
      group.append(label);
      if (lib.keyword && lib.embedding_model) destination.add(new Option(lib.name, lib.id));
      if (lib.keyword || lib.embedding_model) element("pdf-library").add(new Option(lib.name, lib.id));
      if (lib.keyword || lib.embedding_model) wordDestination.add(new Option(lib.name, lib.id));
    }
    element("workbook-submit").disabled = destination.length === 0;
    element("word-submit").disabled = wordDestination.length === 0;
    const uploadStatus = element("workbook-status");
    const noDestination = "当前没有同时启用关键词和向量索引的知识库。";
    if (!destination.length) uploadStatus.textContent = noDestination;
    else if (uploadStatus.textContent === noDestination) uploadStatus.textContent = "";
    element("connection").textContent = "模型 · " + info.model;
  } catch (error) {
    element("connection").textContent = error.message;
  }
}
token.addEventListener("change", () => {
  sessionStorage.setItem("sk-token", token.value);
  libraries();
});

element("workbook-upload").addEventListener("submit", async (event) => {
  event.preventDefault();
  const file = element("workbook-file").files[0];
  const library = element("workbook-library").value;
  if (!file || !library) return;
  const button = element("workbook-submit");
  const status = element("workbook-status");
  button.disabled = true;
  status.textContent = "正在解析并建立索引…";
  try {
    const filename = new TextEncoder().encode(file.name.normalize("NFC"));
    const digest = new Uint8Array(await crypto.subtle.digest("SHA-256", filename));
    const id = "excel-" + Array.from(digest, (byte) => byte.toString(16).padStart(2, "0")).join("");
    const form = new FormData();
    form.append("file", file);
    form.append("header_row", element("workbook-header").value);
    const response = await request("/api/knowledge-bases/" + encodeURIComponent(library) + "/workbooks/" + id,
      { method: "PUT", body: form });
    const result = await response.json();
    status.textContent = "已导入 " + result.chunks + " 个检索块。";
  } catch (error) {
    status.textContent = error.message;
  } finally {
    button.disabled = false;
  }
});

element("word-upload").addEventListener("submit", async (event) => {
  event.preventDefault();
  const file = element("word-file").files[0];
  const library = element("word-library").value;
  if (!file || !library) return;
  const button = element("word-submit");
  const status = element("word-status");
  button.disabled = true;
  status.textContent = "正在解析并建立索引…";
  try {
    const name = new TextEncoder().encode(file.name.normalize("NFC"));
    const digest = new Uint8Array(await crypto.subtle.digest("SHA-256", name));
    const id = "word-" + Array.from(digest, (byte) => byte.toString(16).padStart(2, "0")).join("");
    const form = new FormData();
    form.append("file", file);
    const response = await request("/api/knowledge-bases/" + encodeURIComponent(library) + "/word/" + id,
      { method: "PUT", body: form });
    const result = await response.json();
    status.textContent = "已导入 " + result.chunks + " 个检索块。" +
      (result.word?.warnings?.length ? " " + result.word.warnings.slice(0, 4).join("；") : "");
  } catch (error) {
    status.textContent = error.message;
  } finally {
    button.disabled = false;
  }
});

let pdfMonitor = 0;
element("pdf-upload").addEventListener("submit", async (event) => {
  event.preventDefault();
  const ticket = ++pdfMonitor;
  const status = element("pdf-status");
  const path = "/api/knowledge-bases/" + encodeURIComponent(element("pdf-library").value) + "/pdfs";
  const form = new FormData();
  form.append("file", element("pdf-file").files[0]);
  const open = element("pdf-open");
  open.hidden = true;
  status.textContent = "正在上传…";
  try {
    const queued = await (await request(path, {method:"POST", body:form})).json();
    if (ticket !== pdfMonitor) return;
    open.hidden = false;
    open.onclick = async () => {
      const tab = window.open("about:blank");
      if (!tab) return;
      tab.opener = null;
      try {
        const response = await request(path + "/" + queued.document + "/original");
        const url = URL.createObjectURL(await response.blob());
        tab.location.replace(url);
        setTimeout(() => URL.revokeObjectURL(url), 60000);
      } catch (error) { tab.close(); status.textContent = error.message; }
    };
    while (ticket === pdfMonitor) {
      const {status:job, vision_enabled:enabled} = await (await request(path + "/" + queued.document)).json();
      if (ticket !== pdfMonitor) return;
      status.textContent = "可检索片段 " + job.chunks + "，待解析页面 " + job.pending +
        "，待识别图片 " + job.waiting_vision + "，失败任务 " + job.failed +
        (job.error ? "。" + job.error + "。重新上传同一文件可重试。" : "");
      if (!job.pending && job.waiting_vision && !enabled) status.textContent += "。等待配置视觉服务。";
      if (!job.pending && (!job.waiting_vision || !enabled)) break;
      await new Promise(resolve => setTimeout(resolve, 1500));
    }
  } catch (error) { if (ticket === pdfMonitor) status.textContent = error.message; }
});

let sourceImageURL = null;
element("source").addEventListener("close", () => {
  if (sourceImageURL) URL.revokeObjectURL(sourceImageURL);
  sourceImageURL = null;
});

async function showSource(reference) {
  const path = "/api/citations/" + encodeURIComponent(reference.id);
  const source = await (await request(path)).json();
  const preview = element("source-worksheet");
  const position = element("source-position");
  const download = element("source-download");
  element("source-title").textContent = source.title;
  element("source-body").textContent = source.content;
  preview.replaceChildren();
  download.hidden = !source.sheet && !source.word;
  download.onclick = null;
  position.textContent = source.sheet
    ? "工作表「" + source.sheet + "」 · 第 " + source.rows.join("、") + " 行"
    : (source.section ? source.section + " · " : "") + "原文第 " + source.start_line + "–" + source.end_line + " 行";
  if (source.sheet || source.word) {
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
        setTimeout(() => URL.revokeObjectURL(url), 1000);
      } catch (error) {
        preview.textContent = error.message;
      }
    };
    if (source.sheet) preview.textContent = "正在核对原表位置…";
  }
  const dialog = element("source");
  dialog.dataset.citation = path;
  dialog.showModal();
  if (source.pdf) {
    position.textContent = "第 " + source.pdf.page + " 页";
    download.hidden = false;
    download.textContent = "打开 PDF 原页";
    try {
      const image = await (await request(path + "?view=page")).blob();
      if (!dialog.open || dialog.dataset.citation !== path) return;
      if (sourceImageURL) URL.revokeObjectURL(sourceImageURL);
      sourceImageURL = URL.createObjectURL(image);
      const previewImage = document.createElement("img");
      previewImage.className = "source-image";
      previewImage.alt = "PDF 引用区域";
      previewImage.src = sourceImageURL;
      preview.replaceChildren(previewImage);
    } catch { preview.textContent = "可打开 PDF 原页核对。"; }
    download.onclick = async () => {
      try {
        const blob = await (await request(path + "?view=pdf")).blob();
        if (!dialog.open || dialog.dataset.citation !== path) return;
        if (sourceImageURL) URL.revokeObjectURL(sourceImageURL);
        sourceImageURL = URL.createObjectURL(blob);
        const viewer = document.createElement("iframe");
        viewer.title = source.title;
        viewer.width = "100%";
        viewer.height = "480";
        viewer.src = sourceImageURL + "#page=" + source.pdf.page;
        preview.replaceChildren(viewer);
      } catch (error) { preview.textContent = error.message; }
    };
    return;
  }
  if (source.word) {
    const word = source.word;
    const loc = word.figure_id ? "图片 " + word.figure_id :
      word.table_id ? "表 " + word.table_id :
      "正文块 " + source.start_line + "–" + source.end_line;
    position.textContent = (source.section ? source.section + " · " : "") + loc;
    const current = () => dialog.open && dialog.dataset.citation === path;
    try {
      if (word.figure_id) {
        const meta = await (await request(path + "?view=figure")).json();
        if (!current()) return;
        position.textContent += " · 锚定正文块 " + meta.figure.block;
        if (meta.figure.caption) position.textContent += " · " + meta.figure.caption;
        if (!meta.available) { preview.textContent = "原图暂不可预览。"; return; }
        const blob = await (await request(path + "?view=image")).blob();
        if (!current()) return;
        if (sourceImageURL) URL.revokeObjectURL(sourceImageURL);
        sourceImageURL = URL.createObjectURL(blob);
        const image = document.createElement("img");
        image.className = "source-image";
        image.alt = meta.figure.caption || loc;
        image.src = sourceImageURL;
        preview.replaceChildren(image);
      } else if (word.table_id) {
        const table = await (await request(path + "?view=table")).json();
        if (!current()) return;
        renderWordTable(preview, table, word.row_ranges || []);
      }
    } catch (error) {
      if (current()) preview.textContent = error.message;
    }
    return;
  }
  if (!source.sheet) return;
  try {
    const sheet = await (await request(path + "?view=worksheet")).json();
    if (dialog.open && dialog.dataset.citation === path) {
      renderWorksheet(preview, sheet.records);
    }
  } catch {
    if (dialog.open && dialog.dataset.citation === path) {
      position.textContent = "无法核对工作表「" + source.sheet + "」的原表位置。";
      preview.replaceChildren();
    }
  }
}

function renderWordTable(target, data, ranges) {
  const table = document.createElement("table");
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
    const values = new Map(record.fields.map((field) => [field.column, field.value]));
    row.insertCell().textContent = record.row;
    for (const [column] of ordered) row.insertCell().textContent = values.get(column) ?? "";
  }
  target.replaceChildren(table);
}

function showAnswer(text, citations) {
  const target = element("answer");
  const byHandle = new Map(citations.map((item, index) => [item.handle, [item, index + 1]]));
  target.replaceChildren();
  const marker = /<ref id="(chunk:\/\/[0-9]+)"\/>/g;
  let after = 0;
  for (const match of text.matchAll(marker)) {
    target.append(text.slice(after, match.index));
    const entry = byHandle.get(match[1]);
    if (entry) {
      const [reference, index] = entry;
      const button = document.createElement("button");
      button.type = "button";
      button.textContent = "[" + index + "]";
      button.title = reference.title;
      button.addEventListener("click", async () => {
        try {
          await showSource(reference);
        } catch (error) {
          element("status").textContent = error.message;
        }
      });
      target.append(button);
    }
    after = match.index + match[0].length;
  }
  target.append(text.slice(after));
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
        await new Promise((resolve) => setTimeout(resolve, 400));
      }
    }
  }
}

function update(state, kind, data) {
  if (kind === "answer_delta") {
    state.text += data.text;
    showAnswer(state.text, []);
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
    showAnswer(data.answer || "", data.citations || []);
    element("status").textContent = {
      completed: "回答已保存", stopped: "已停止", failed: "回答中断，可重新提问"
    }[data.status] || "";
  }
}

function controls(busy) {
  element("send").disabled = busy;
  element("stop").disabled = !busy || !active;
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
  element("response").hidden = false;
  element("asked").textContent = run.question;
  element("steps").replaceChildren();
  showAnswer("", []);
  try {
    for (let attempt = 0; !state.done; attempt++) {
      try {
        await stream(state);
      } catch (error) {
        if (active !== state || attempt >= 3) throw error;
        element("status").textContent = "连接中断，正在恢复…";
        await new Promise((resolve) => setTimeout(resolve, 500 * (attempt + 1)));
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
  element("status").textContent = "";
});
element("dismiss").addEventListener("click", () => element("source").close());
libraries();
try {
  const run = JSON.parse(sessionStorage.getItem("sk-run"));
  if (run?.id) attach(run).catch((error) => { element("status").textContent = error.message; });
} catch {
  sessionStorage.removeItem("sk-run");
}
