let catalogRequestID = 0;

function catalogButton(label, action) {
  const button = document.createElement("button");
  button.type = "button";
  button.textContent = label;
  button.addEventListener("click", action);
  return button;
}

function openCatalog(library, name) {
  const panel = element("catalog");
  element("catalog-library").textContent = name;
  if (!panel.open) panel.showModal();
  loadCatalogDocuments(library);
}

async function loadCatalogPage(url, offset, load, render, empty) {
  const ticket = ++catalogRequestID;
  const panel = element("catalog");
  const current = () => panel.open && ticket === catalogRequestID;
  const status = element("catalog-status");
  const items = element("catalog-items");
  const pages = element("catalog-pages");
  status.textContent = "正在加载…";
  items.replaceChildren();
  pages.replaceChildren();
  pages.hidden = true;
  panel.querySelector(".catalog-main").scrollTop = 0;
  try {
    const query = new URLSearchParams(url.search);
    query.set("offset", String(offset));
    const page = await (await request(url.pathname + "?" + query)).json();
    if (!current()) return;
    status.textContent = page.items.length ? "" : empty;
    items.append(...page.items.map(render));
    if (page.previous_offset !== undefined || page.next_offset) {
      const previous = catalogButton("上一页", () => load(page.previous_offset));
      previous.disabled = page.previous_offset === undefined;
      const next = catalogButton("下一页", () => load(page.next_offset));
      next.disabled = !page.next_offset;
      pages.append(previous, next);
      pages.hidden = false;
    }
  } catch (error) {
    if (current()) status.textContent = error.message;
  }
}

function loadCatalogDocuments(library, offset = 0) {
  const back = element("catalog-back");
  back.hidden = true;
  back.onclick = null;
  element("catalog-title").textContent = "文档列表";
  const load = (next) => loadCatalogDocuments(library, next);
  element("catalog-refresh").onclick = () => load(0);
  const url = new URL(libraryPath(library) + "/documents", location.origin);
  return loadCatalogPage(url, offset, load, doc => renderCatalogDocument(library, doc, offset), "这个知识库还没有文档。");
}

function renderCatalogDocument(library, doc, listOffset) {
  const entry = document.createElement("article");
  entry.className = "catalog-document";
  const heading = document.createElement("h4");
  heading.textContent = doc.filename || doc.title;
  const details = document.createElement("p");
  const format = { word: "Word", excel: "Excel", pdf: "PDF", markdown: "Markdown" }[doc.format] || doc.format;
  const status = {
    done: "已入库", queued: "等待入库", running: "入库中", waiting: "等待子任务",
    retry: "等待重试", failed: "入库失败", dead: "入库失败", cancelled: "已取消"
  }[doc.state] || doc.state;
  const count = doc.version
    ? (doc.state === "done" ? "" : "当前已发布版本 ") + doc.chunk_count + " 个分块"
    : "暂无分块";
  const time = doc.uploaded_at ? new Date(doc.uploaded_at).toLocaleString("zh-CN") : "";
  details.textContent = [format, status, count, time].filter(Boolean).join(" · ");
  const info = document.createElement("div");
  info.append(heading, details);
  entry.append(info);
  if (doc.version && doc.chunk_count > 0) {
    const button = catalogButton("查看分块", () => loadCatalogChunks(library, doc, listOffset));
    button.setAttribute("aria-label", "查看 " + heading.textContent + " 的分块");
    entry.append(button);
  }
  return entry;
}

function loadCatalogChunks(library, doc, listOffset, offset = 0) {
  const back = element("catalog-back");
  back.hidden = false;
  back.onclick = () => loadCatalogDocuments(library, listOffset);
  element("catalog-title").textContent = (doc.filename || doc.title) + " · " + doc.chunk_count + " 个分块";
  const load = (next) => loadCatalogChunks(library, doc, listOffset, next);
  element("catalog-refresh").onclick = () => load(offset);
  const url = new URL(libraryPath(library) + "/documents/" + encodeURIComponent(doc.id) + "/chunks", location.origin);
  url.searchParams.set("version", doc.version);
  return loadCatalogPage(url, offset, load, renderCatalogChunk, "本页没有分块。");
}

function catalogChunkLocation(chunk) {
  const range = (start, end) => start === end ? String(start) : start + "–" + end;
  if (chunk.pdf) return "PDF 第 " + chunk.pdf.page + " 页";
  if (chunk.sheet) {
    const rows = (chunk.rows || []).join("、");
    return "工作表「" + chunk.sheet + "」" + (rows ? " · 第 " + rows + " 行" : "");
  }
  const word = chunk.word;
  if (word?.figure_id) return "图片或流程图 " + word.figure_id;
  if (word?.table_id) {
    const rows = (word.row_ranges || []).map(([start, end]) => range(start, end)).join("、");
    return "表 " + word.table_id + (rows ? " · 第 " + rows + " 行" : "");
  }
  return (word ? "正文块 " : "原文第 ") + range(chunk.start_line, chunk.end_line) + (word ? "" : " 行");
}

function renderCatalogChunk(chunk) {
  const entry = document.createElement("details");
  entry.className = "catalog-chunk";
  const label = document.createElement("summary");
  const heading = document.createElement("strong");
  heading.textContent = "分块 " + chunk.chunk_index;
  const position = document.createElement("span");
  position.textContent = [chunk.section, catalogChunkLocation(chunk)].filter(Boolean).join(" · ");
  const text = document.createElement("pre");
  text.textContent = chunk.content;
  label.append(heading, position);
  entry.append(label, text);
  return entry;
}
