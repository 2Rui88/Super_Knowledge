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
    }
    element("workbook-submit").disabled = destination.length === 0;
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

async function showSource(reference) {
  const path = "/api/citations/" + encodeURIComponent(reference.id);
  const source = await (await request(path)).json();
  const preview = element("source-worksheet");
  const position = element("source-position");
  const download = element("source-download");
  element("source-title").textContent = source.title;
  element("source-body").textContent = source.content;
  preview.replaceChildren();
  download.hidden = !source.sheet;
  download.onclick = null;
  position.textContent = source.sheet
    ? "工作表「" + source.sheet + "」 · 第 " + source.rows.join("、") + " 行"
    : (source.section ? source.section + " · " : "") + "原文第 " + source.start_line + "–" + source.end_line + " 行";
  if (source.sheet) {
    download.onclick = async () => {
      try {
        const response = await request(path + "?view=download");
        const link = document.createElement("a");
        const url = URL.createObjectURL(await response.blob());
        link.href = url;
        link.download = source.title;
        link.click();
        setTimeout(() => URL.revokeObjectURL(url), 1000);
      } catch (error) {
        preview.textContent = error.message;
      }
    };
    preview.textContent = "正在核对原表位置…";
  }
  const dialog = element("source");
  dialog.dataset.citation = path;
  dialog.showModal();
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
