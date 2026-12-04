"""Pagewise PDF extraction. All geometry is in unrotated PDF page coordinates."""
from collections import Counter
import base64
import html
import re

import pymupdf

from .. import protocols

PROTOCOL = protocols.PDF_PAGES
MAX_PAGES = 5000
MAX_ASSETS = 64


def render_region(page, box):
    scale = min(2.0, 2200 / max(box.width, box.height, 1))
    raster = page.get_pixmap(matrix=pymupdf.Matrix(scale, scale), clip=box,
                             colorspace=pymupdf.csRGB, alpha=False)
    return base64.b64encode(raster.tobytes("jpeg", jpg_quality=85)).decode("ascii")


def table_block(table):
    rows = table.extract()
    merged = any(cell is None for row in table.rows for cell in row.cells)
    if merged:
        xs = sorted({round(v, 2) for cell in table.cells for v in (cell[0], cell[2])})
        ys = sorted({round(v, 2) for cell in table.cells for v in (cell[1], cell[3])})
        lines = []
        for geometry, values in zip(table.rows, rows):
            cells = []
            for cell, value in zip(geometry.cells, values):
                if cell is None:
                    continue
                x0, y0, x1, y1 = map(lambda n: round(n, 2), cell)
                cols = xs.index(x1) - xs.index(x0)
                height = ys.index(y1) - ys.index(y0)
                cells.append(f'<td rowspan="{height}" colspan="{cols}">{html.escape(value or "")}</td>')
            lines.append("<tr>" + "".join(cells) + "</tr>")
        return {"kind": "table", "rows": lines, "html": True, "box": table.bbox}
    def markdown(row):
        cells = [(cell or "").replace("|", r"\|").replace("\n", "<br>") for cell in row]
        return "| " + " | ".join(cells) + " |"
    header = table.header.names if table.header.external else rows.pop(0)
    return {"kind": "table", "header": markdown(header) + "\n" + markdown(["---"] * len(header)),
            "rows": [markdown(row) for row in rows], "box": table.bbox}


def text_blocks(page, excluded):
    layout = page.get_text("dict", flags=pymupdf.TEXTFLAGS_TEXT)
    sizes = Counter()
    candidates = []
    for block in layout["blocks"]:
        lines = []
        for line in block.get("lines", []):
            spans = line.get("spans", [])
            text = "".join(span["text"] for span in spans).strip()
            if not text:
                continue
            box = pymupdf.Rect(line["bbox"])
            if any((box & table).get_area() > box.get_area() * 0.6 for table in excluded):
                continue
            for span in spans:
                sizes[round(span["size"])] += len(span["text"])
            lines.append((text, box, max(span["size"] for span in spans)))
        if lines:
            candidates.append(lines)
    body_size = sizes.most_common(1)[0][0] if sizes else 0
    result = []
    for lines in candidates:
        text = "\n".join(line[0] for line in lines)
        text = re.sub(r"[\x00-\x08\x0b\x0c\x0e-\x1f]", "", text).strip()
        if not text:
            continue
        if len(lines) == 1 and len(text) < 120 and lines[0][2] >= max(body_size * 1.3, body_size + 2):
            text = "## " + text
        box = pymupdf.Rect(lines[0][1])
        for _, bounds, _ in lines[1:]:
            box.include_rect(bounds)
        result.append({"kind": "text", "text": text, "box": list(box)})
    return result


def reading_order(blocks, frame):
    """Separate column sections around full-width headings and tables."""
    ordered = []
    group = []
    midpoint = (frame.x0 + frame.x1) / 2
    gutter = frame.width * 0.015

    def flush():
        left = [b for b in group if b["box"][2] <= midpoint - gutter]
        right = [b for b in group if b["box"][0] >= midpoint + gutter]
        if left and right and len(left) + len(right) == len(group):
            ordered.extend(left + right)
        else:
            ordered.extend(group)
        group.clear()

    for block in sorted(blocks, key=lambda b: (round(b["box"][1]), b["box"][0])):
        if block["box"][0] < midpoint - gutter and block["box"][2] > midpoint + gutter:
            flush()
            ordered.append(block)
        else:
            group.append(block)
    flush()
    return ordered


def open_pdf(content):
    """Opened document for repeated page reads; rejects encrypted files and oversized page counts.

    The caller owns the returned document and must close it.
    """
    doc = pymupdf.open(stream=content, filetype="pdf")
    try:
        if doc.needs_pass or not 1 <= len(doc) <= MAX_PAGES:
            raise ValueError("unsupported encrypted PDF or page range")
    except Exception:
        doc.close()
        raise
    return doc


def page_payload(doc, number):
    """One page of an opened document as the wire payload."""
    if not 1 <= number <= len(doc):
        raise ValueError("page %d is outside the document" % number)
    page = doc[number - 1]
    page.set_rotation(0)
    frame = page.rect
    images = []
    for item in page.get_image_info():
        box = pymupdf.Rect(item["bbox"]) & frame
        if box.get_area() >= frame.get_area() * 0.01 and box not in images:
            images.append(box)
    text = page.get_text("text", sort=True)
    coverage = sum(box.get_area() for box in images) / max(frame.get_area(), 1)
    scan = coverage >= 0.5 or (len(text.strip()) < 10 and coverage > 0.1)
    # Outline-only scans and diagrams may have neither a text nor an image object.
    if not text.strip() and not images and page.get_drawings():
        scan = True
    assets = [frame] if scan else images
    if len(assets) > MAX_ASSETS:
        raise ValueError("too many image regions on one page")
    blocks = []
    if not scan:
        tables = page.find_tables().tables
        excluded = [pymupdf.Rect(t.bbox) for t in tables]
        blocks = [table_block(t) for t in tables if t.row_count and t.col_count]
        blocks.extend(text_blocks(page, excluded))
        blocks = reading_order(blocks, frame)
    return {"version": PROTOCOL, "pages": len(doc), "blocks": blocks, "assets": [
        {"kind": "scan" if scan else "image", "box": list(box), "jpeg": render_region(page, box)}
        for box in assets]}


def render_preview(content, location):
    """JPEG of one page with a region highlighted.

    The highlight is drawn onto a private copy of the file, so a cached document is never modified.
    """
    with pymupdf.open(stream=content, filetype="pdf") as doc:
        page = doc[location["page"] - 1]
        area = pymupdf.Rect(location["box"])
        if not area.is_empty:
            page.draw_rect(area, color=(1, 0.55, 0), fill=(1, 0.8, 0),
                           fill_opacity=0.18, width=1.5, overlay=True)
        scale = min(2, 1800 / max(page.rect.width, page.rect.height, 1))
        return page.get_pixmap(matrix=pymupdf.Matrix(scale, scale), alpha=False).tobytes("jpeg")
