// Citations carry names. The cited chunk limits candidates to the shapes it actually contains.
function citedFlowIDs(nodes, citations, chunkNodes) {
  const allowed = Array.isArray(chunkNodes) && chunkNodes.length
    ? new Set(chunkNodes.map(node => node.id)) : null;
  const highlighted = new Set();
  for (const citation of citations || []) {
    const candidates = nodes.filter(node => (!allowed || allowed.has(node.id)) &&
      (node.id === citation || node.name === citation));
    if (candidates.length === 1) highlighted.add(candidates[0].id);
  }
  return highlighted;
}

function renderVisioOriginal(target, flow, citedNames, chunkNodes, url, regions, caption) {
  const nodes = flow?.nodes || [];
  const cited = citedFlowIDs(nodes, citedNames, chunkNodes);
  const marked = nodes.filter(node => {
    const box = regions?.[node.id];
    return cited.has(node.id) && Array.isArray(box) && box.length === 4 &&
      box.every(value => Number.isFinite(value) && value >= 0 && value <= 1) &&
      box[0] < box[2] && box[1] < box[3];
  });

  const shell = document.createElement("section");
  shell.className = "flow-viewer";
  shell.setAttribute("aria-label", "Visio 原图");
  const toolbar = document.createElement("header");
  toolbar.className = "flow-toolbar";
  const title = document.createElement("strong");
  title.textContent = "Visio 原图";
  const viewport = document.createElement("div");
  viewport.className = "flow-viewport flow-original-viewport";
  viewport.tabIndex = 0;
  viewport.setAttribute("aria-label", "可缩放的 Visio 原图");
  const stage = document.createElement("div");
  stage.className = "flow-original-stage";
  const image = new Image();
  image.alt = caption || "Visio 原图";
  image.draggable = false;
  stage.append(image);
  viewport.append(stage);

  const note = document.createElement("p");
  note.className = "flow-note";
  note.textContent = marked.length ? "已在原图高亮 " + marked.length + " 个引用节点" :
    citedNames?.length ? "此引用的节点暂无法在原图上定位。" : "这条引用没有指定节点。";
  if (marked.length && marked.length < cited.size) note.textContent += "，部分节点无法在原图上定位。";

  const button = (label, action) => {
    const control = document.createElement("button");
    control.type = "button";
    control.textContent = label;
    control.addEventListener("click", action);
    return control;
  };
  const chips = document.createElement("div");
  chips.className = "flow-node-links";
  chips.hidden = !marked.length;

  let zoom = 1;
  const maxZoom = 2;
  const fitZoom = () => Math.min(1, viewport.clientWidth / image.naturalWidth,
    viewport.clientHeight / image.naturalHeight);
  const setView = (scale, x, y) => {
    if (!image.naturalWidth || !viewport.clientWidth) return;
    zoom = Math.max(fitZoom(), Math.min(maxZoom, scale));
    stage.style.width = image.naturalWidth * zoom + "px";
    stage.style.height = image.naturalHeight * zoom + "px";
    viewport.scrollTo({
      left: x * stage.offsetWidth - viewport.clientWidth / 2,
      top: y * stage.offsetHeight - viewport.clientHeight / 2
    });
    zoomOut.disabled = zoom <= fitZoom();
    zoomIn.disabled = zoom >= maxZoom;
  };
  const zoomAroundCenter = (scale) => {
    if (!stage.offsetWidth || !stage.offsetHeight) return;
    setView(scale, (viewport.scrollLeft + viewport.clientWidth / 2) / stage.offsetWidth,
      (viewport.scrollTop + viewport.clientHeight / 2) / stage.offsetHeight);
  };
  const focus = boxes => {
    if (!boxes.length) return setView(fitZoom(), .5, .5);
    const left = Math.min(...boxes.map(box => box[0]));
    const top = Math.min(...boxes.map(box => box[1]));
    const right = Math.max(...boxes.map(box => box[2]));
    const bottom = Math.max(...boxes.map(box => box[3]));
    const scale = Math.min(1, (viewport.clientWidth - 44) / ((right - left) * image.naturalWidth),
      (viewport.clientHeight - 44) / ((bottom - top) * image.naturalHeight));
    setView(scale, (left + right) / 2, (top + bottom) / 2);
  };

  const reset = button("看整张", () => setView(fitZoom(), .5, .5));
  const zoomOut = button("缩小", () => zoomAroundCenter(zoom / 1.25));
  const zoomIn = button("放大", () => zoomAroundCenter(zoom * 1.25));
  const locate = button("定位引用", () => focus(marked.map(node => regions[node.id])));
  locate.hidden = !marked.length;
  toolbar.append(title, reset, zoomOut, zoomIn, locate);
  for (const node of marked) {
    const box = regions[node.id];
    const [left, top, right, bottom] = box;
    const mark = document.createElement("span");
    mark.className = "flow-original-highlight";
    mark.dataset.nodeId = node.id;
    mark.title = node.name || node.id;
    mark.setAttribute("aria-hidden", "true");
    mark.style.left = left * 100 + "%";
    mark.style.top = top * 100 + "%";
    mark.style.width = (right - left) * 100 + "%";
    mark.style.height = (bottom - top) * 100 + "%";
    stage.append(mark);
    chips.append(button(node.name || node.id, () => focus([box])));
  }
  shell.append(toolbar, chips, viewport, note);
  if (flow?.warnings?.length) {
    const warnings = document.createElement("p");
    warnings.className = "flow-note";
    warnings.textContent = flow.warnings.join(" ");
    shell.append(warnings);
  }
  target.replaceChildren(shell);
  image.addEventListener("load", () => {
    if (shell.isConnected) focus(marked.map(node => regions[node.id]));
  }, { once: true });
  image.addEventListener("error", () => {
    if (!shell.isConnected) return;
    viewport.hidden = chips.hidden = true;
    toolbar.querySelectorAll("button").forEach(control => control.hidden = true);
    note.textContent = "原图暂不可预览。";
  }, { once: true });
  image.src = url;
}
