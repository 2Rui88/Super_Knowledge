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

function edgeBox(points) {
  const xs = points.map(point => point[0]);
  const ys = points.map(point => point[1]);
  return [Math.min(...xs), Math.min(...ys), Math.max(...xs), Math.max(...ys)];
}

function edgeMidpoint(points, width, height) {
  const lengths = points.slice(1).map(([x, y], i) =>
    Math.hypot((x - points[i][0]) * width, (y - points[i][1]) * height));
  let remaining = lengths.reduce((sum, length) => sum + length, 0) / 2;
  for (const [i, length] of lengths.entries()) {
    if (length && remaining <= length) {
      return points[i].map((value, axis) => value + (points[i + 1][axis] - value) * remaining / length);
    }
    remaining -= length;
  }
  return points[0];
}

function drawVisioEdges(stage, edges, width, height) {
  if (!edges.length) return;
  const svg = (name, attributes) => {
    const el = document.createElementNS("http://www.w3.org/2000/svg", name);
    for (const [key, value] of Object.entries(attributes)) el.setAttribute(key, value);
    return el;
  };
  const id = "visio-arrow-" + crypto.randomUUID();
  const layer = svg("svg", {class: "flow-original-edges", viewBox: "0 0 " + width + " " + height,
    preserveAspectRatio: "none", "aria-hidden": "true"});
  const defs = svg("defs", {});
  const arrow = svg("marker", {id, viewBox: "0 0 12 12", refX: 8, refY: 6,
    markerWidth: 11, markerHeight: 11, markerUnits: "userSpaceOnUse", orient: "auto"});
  arrow.append(svg("path", {d: "M0 0 L12 6 L0 12 Z", class: "flow-edge-arrow"}));
  defs.append(arrow);
  layer.append(defs);
  for (const {edge, points} of edges) {
    const line = svg("polyline", {class: "flow-original-edge", "data-edge-id": edge.id,
      points: points.map(([x, y]) => x * width + "," + y * height).join(" "),
      "marker-end": "url(#" + id + ")"});
    layer.append(line);
    if (!edge.condition) continue;
    const label = document.createElement("span");
    const [x, y] = edgeMidpoint(points, width, height);
    label.className = "flow-edge-label";
    label.textContent = edge.condition;
    label.style.left = x * 100 + "%";
    label.style.top = y * 100 + "%";
    stage.append(label);
  }
  stage.append(layer);
}

function renderVisioOriginal(target, flow, citedNames, citedEdges, chunkNodes, url, regions, routes, caption) {
  const nodes = flow?.nodes || [];
  const cited = citedFlowIDs(nodes, citedNames, chunkNodes);
  const requested = new Set(citedEdges);
  const edges = (flow?.edges || []).flatMap(edge => {
    const points = routes?.[edge.id];
    if (!requested.has(edge.id) || !Array.isArray(points) || points.length < 2 ||
        !points.every(point => Array.isArray(point) && point.length === 2 &&
          point.every(value => Number.isFinite(value) && value >= 0 && value <= 1))) return [];
    cited.add(edge.source);
    cited.add(edge.target);
    return [{edge, points}];
  });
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
  if (edges.length) note.textContent += " · " + edges.length + " 条引用连线";
  const focused = [...marked.map(node => regions[node.id]), ...edges.map(({points}) => edgeBox(points))];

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
  const locate = button("定位引用", () => focus(focused));
  locate.hidden = !focused.length;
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
    if (!shell.isConnected) return;
    drawVisioEdges(stage, edges, image.naturalWidth, image.naturalHeight);
    focus(focused);
  }, { once: true });
  image.addEventListener("error", () => {
    if (!shell.isConnected) return;
    viewport.hidden = chips.hidden = true;
    toolbar.querySelectorAll("button").forEach(control => control.hidden = true);
    note.textContent = "原图暂不可预览。";
  }, { once: true });
  image.src = url;
}
