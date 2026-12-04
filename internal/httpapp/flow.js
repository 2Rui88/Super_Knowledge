// Citations carry names. The cited chunk supplies the stable IDs, so a node with
// the same name elsewhere in the diagram cannot be highlighted accidentally.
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

function flowLayout(nodes, edges) {
  const byID = new Map(nodes.map(node => [node.id, node]));
  const incoming = new Map(nodes.map(node => [node.id, 0]));
  const next = new Map(nodes.map(node => [node.id, []]));
  const depth = new Map();
  for (const edge of edges) {
    if (!byID.has(edge.source) || !byID.has(edge.target)) continue;
    next.get(edge.source).push(edge.target);
    incoming.set(edge.target, incoming.get(edge.target) + 1);
  }
  const walk = root => {
    depth.set(root, 0);
    const queue = [root];
    for (let i = 0; i < queue.length; i++) {
      const id = queue[i];
      for (const target of next.get(id)) {
        if (depth.has(target)) continue;
        depth.set(target, depth.get(id) + 1);
        queue.push(target);
      }
    }
  };
  for (const node of nodes) {
    if (!depth.has(node.id) && (node.type === "startEvent" || !incoming.get(node.id))) walk(node.id);
  }
  for (const node of nodes) {
    if (!depth.has(node.id)) walk(node.id);
  }
  const groups = new Map();
  for (const node of nodes) {
    const row = depth.get(node.id);
    if (!groups.has(row)) groups.set(row, []);
    groups.get(row).push(node);
  }
  const rows = [];
  for (const level of [...groups.keys()].sort((a, b) => a - b)) {
    const group = groups.get(level);
    for (let start = 0; start < group.length; start += 4) rows.push(group.slice(start, start + 4));
  }
  const width = Math.max(2, ...rows.map(row => row.length)) * 216 + 64;
  const positions = new Map();
  rows.forEach((row, index) => {
    row.forEach((node, column) => {
      const x = width / 2 + (column - (row.length - 1) / 2) * 216;
      positions.set(node.id, { x, y: 64 + 116 * index });
    });
  });
  return { width, height: rows.length * 116 + 32, positions };
}

function drawFlowEdges(stage, layout, edges, highlighted) {
  const { width, height, positions } = layout;
  const tileHeight = 1100;
  for (let top = 0; top < height; top += tileHeight) {
    const canvas = document.createElement("canvas");
    canvas.className = "flow-edges";
    canvas.setAttribute("aria-hidden", "true");
    canvas.width = width;
    canvas.height = Math.min(tileHeight, height - top);
    canvas.style.top = top + "px";
    stage.append(canvas);
    const ctx = canvas.getContext("2d");
    if (!ctx) continue;
    ctx.translate(0, -top);
    for (const edge of edges) {
      const a = positions.get(edge.source), b = positions.get(edge.target);
      if (!a || !b || a === b) continue;
      if (Math.min(a.y, b.y) - 65 > top + tileHeight || Math.max(a.y, b.y) + 65 < top) continue;
      const downward = b.y > a.y;
      const sx = a.x, sy = a.y + 31, tx = b.x, ty = b.y - 34;
      const bend = (sy + ty) / 2;
      const side = Math.max(a.x, b.x) + 100;
      const emphatic = highlighted.has(edge.source) && highlighted.has(edge.target);
      ctx.strokeStyle = emphatic ? "#4566db" : "#a9b6d2";
      ctx.fillStyle = ctx.strokeStyle;
      ctx.lineWidth = emphatic ? 2.5 : 1.4;
      ctx.setLineDash(edge.direction_verified === "heuristic" ? [4, 3] : []);
      ctx.beginPath();
      ctx.moveTo(sx, sy);
      if (downward) {
        ctx.bezierCurveTo(sx, bend, tx, bend, tx, ty);
      } else {
        ctx.lineTo(sx, sy + 14);
        ctx.lineTo(side, sy + 14);
        ctx.lineTo(side, ty - 13);
        ctx.lineTo(tx, ty - 13);
        ctx.lineTo(tx, ty);
      }
      ctx.stroke();
      ctx.setLineDash([]);
      ctx.beginPath();
      ctx.moveTo(tx, ty + 1);
      ctx.lineTo(tx - 4, ty - 6);
      ctx.lineTo(tx + 4, ty - 6);
      ctx.fill();
      if (edge.condition) {
        const label = String(edge.condition);
        const value = label.length > 20 ? label.slice(0, 19) + "…" : label;
        const x = downward ? (sx + tx) / 2 : side;
        const y = downward ? bend : ty - 13;
        ctx.font = "12px system-ui";
        ctx.textAlign = "center";
        ctx.textBaseline = "middle";
        const labelWidth = ctx.measureText(value).width;
        ctx.fillStyle = emphatic ? "#e6edff" : "#f7f9fd";
        ctx.fillRect(x - labelWidth / 2 - 4, y - 8, labelWidth + 8, 16);
        ctx.fillStyle = emphatic ? "#2a46a7" : "#536581";
        ctx.fillText(value, x, y);
      }
    }
  }
}

function renderVisioFlow(target, flow, citedNames, chunkNodes, original) {
  const nodes = flow.nodes || [];
  const edges = flow.edges || [];
  const highlighted = citedFlowIDs(nodes, citedNames, chunkNodes);
  const shell = document.createElement("section");
  shell.className = "flow-viewer";
  shell.setAttribute("aria-label", "Visio 流程图");
  const toolbar = document.createElement("header");
  toolbar.className = "flow-toolbar";
  const title = document.createElement("strong");
  title.textContent = "Visio 流程图";
  toolbar.append(title);
  const viewport = document.createElement("div");
  viewport.className = "flow-viewport";
  viewport.tabIndex = 0;
  viewport.setAttribute("aria-label", "可滚动的流程图");
  const stage = document.createElement("div");
  stage.className = "flow-stage";
  const layout = flowLayout(nodes, edges);
  stage.style.width = layout.width + "px";
  stage.style.height = layout.height + "px";
  drawFlowEdges(stage, layout, edges, highlighted);
  viewport.append(stage);
  const note = document.createElement("p");
  note.className = "flow-note";
  note.textContent = highlighted.size ? "已高亮 " + highlighted.size + " 个引用节点" :
    citedNames?.length ? "这条引用中的节点无法唯一定位" : "这条引用没有指明具体节点";
  const initialNote = note.textContent;
  const chips = document.createElement("div");
  chips.className = "flow-node-links";
  const createButton = (label, action) => {
    const button = document.createElement("button");
    button.type = "button";
    button.textContent = label;
    button.addEventListener("click", action);
    return button;
  };
  let zoom = 1;
  let originalOpen = false;
  const setZoom = value => {
    zoom = Math.min(1.8, Math.max(.35, value));
    stage.style.zoom = String(zoom);
    zoomIn.disabled = zoom >= 1.8;
    zoomOut.disabled = zoom <= .35;
  };
  const find = id => {
    const center = layout.positions.get(id);
    viewport.scrollTo({ left: center.x * zoom - viewport.clientWidth / 2,
      top: center.y * zoom - viewport.clientHeight / 2 });
  };
  const focusCitation = () => {
    if (originalOpen) showOriginal(false);
    const [first] = highlighted;
    if (first) find(first);
  };
  const zoomOut = createButton("缩小", () => setZoom(zoom - .15));
  const zoomIn = createButton("放大", () => setZoom(zoom + .15));
  const reset = createButton("看整张", () => {
    if (originalOpen) showOriginal(false);
    setZoom(Math.min(1, (viewport.clientWidth - 12) / layout.width, (viewport.clientHeight - 12) / layout.height));
    viewport.scrollTo(0, 0);
  });
  toolbar.append(reset, zoomOut, zoomIn);
  if (highlighted.size) toolbar.append(createButton("定位引用", focusCitation));
  let originalButton;
  function showOriginal(show) {
    originalOpen = show;
    viewport.hidden = show;
    chips.hidden = show || highlighted.size === 0;
    zoomOut.hidden = zoomIn.hidden = show;
    if (original) original.hidden = !show;
    if (originalButton) originalButton.textContent = show ? "流程视图" : "查看原图";
    note.textContent = show ? "原图预览" : initialNote;
  }
  for (const node of nodes) {
    const { x, y } = layout.positions.get(node.id);
    const mark = highlighted.has(node.id);
    const button = createButton(node.name || node.id, () => {
      note.textContent = node.description || node.name || node.id;
    });
    button.className = "flow-node";
    button.dataset.nodeId = node.id;
    button.dataset.cited = String(mark);
    button.dataset.type = node.type || "";
    button.style.left = x + "px";
    button.style.top = y + "px";
    if (node.lane) {
      const lane = document.createElement("small");
      lane.textContent = node.lane;
      button.append(lane);
    }
    if (mark) {
      button.setAttribute("aria-label", (node.name || node.id) + "，引用节点");
      chips.append(createButton(node.name || node.id, () => find(node.id)));
    }
    stage.append(button);
  }
  chips.hidden = !highlighted.size;
  if (original) {
    original.hidden = true;
    originalButton = createButton("查看原图", () => showOriginal(!originalOpen));
    toolbar.append(originalButton);
  }
  shell.append(toolbar, chips, viewport);
  if (original) shell.append(original);
  shell.append(note);
  if (flow.warnings?.length) {
    const warnings = document.createElement("p");
    warnings.className = "flow-note";
    warnings.textContent = flow.warnings.join(" ");
    shell.append(warnings);
  }
  target.replaceChildren(shell);
  requestAnimationFrame(() => {
    if (!shell.isConnected) return;
    setZoom(Math.min(1, (viewport.clientWidth - 12) / layout.width));
    if (highlighted.size) focusCitation();
  });
}
