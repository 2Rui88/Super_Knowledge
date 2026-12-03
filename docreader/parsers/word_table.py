import re
# ----------------------------- 可调参数 -----------------------------
SMALL_LIMIT = 300      # 整表线性化后不超过这个 token 数 → 整表一个 chunk（此处按 1 个字符 = 1 个 token 粗估）
PLACEHOLDERS = {'', '-', '—', '–', '／', '/', '--', 'N/A', 'n/a'}
NUM_RE = re.compile(r'^[+\-±]?[\d,，.]+$')
TAIL_RE = re.compile(r'^(.*?)[（(]([^（）()]{1,8})[）)]$')
UNIT_RE = re.compile(r'^(?:[元万亿%％℃°²³/·A-Za-z]+'
                     r'|人|台|套|件|个|次|年|月|日|天|岁|户|家|条|项|辆|间|升|斤|吨|米|公里|平方米|平米)$')
CELL_NUM_RE = re.compile(r'^[+\-±]?[\d,，.\s]*\d[\d,，.%％\s]*(元|万元|亿元|kg|g|mg|km|m|cm|mm|W|kW|V|A|mAh|%|％)?$')
CELL_DATE_RE = re.compile(r'\d{4}\s*[-/.年]\s*\d{1,2}')
MIXED_RE = re.compile(r'\d.*[A-Za-z]|[A-Za-z].*\d')          # 字母数字混排，像型号而不像列名
GENERIC_RE = re.compile(r'项目|参数|属性|指标|内容|说明|取值|数值|字段|要素|键|值')   # 泛称表头
SUBJECT_ROW_RE = re.compile(r'^(产品|设备|物料|项目|零件|仪器)?(型号|名称|编号|品名|编码|代码|全称)')
TOTAL_RE = re.compile(r'^(合计|总计|小计|共计|总额|总数)')
CAPTION_RE = re.compile(r'^\s*(?:续)?表\s*[0-9０-９一二三四五六七八九十百]+(?:[.\-－—–]\s*[0-9０-９]+)*.{0,50}$')
CAPTION_NO_RE = re.compile(r'^\s*(?:续)?表\s*[0-9０-９一二三四五六七八九十百]+(?:[.\-－—–]\s*[0-9０-９]+)*\s*')


def is_caption(text):
    """表标题：以'表3-1''表 一''续表2'这类编号开头，且不是一句正文。"""
    return bool(text) and bool(CAPTION_RE.match(text)) and not re.search(r'所示|列出|如下|见|从表', text)


def strip_caption_no(caption):
    """去掉表标题里的编号：'表3-1 XJ-200A 技术参数' → 'XJ-200A 技术参数'"""
    return CAPTION_NO_RE.sub('', caption or '', count=1).strip()


class ContextTracker:
    """边遍历文档边记录：当前章节路径、表格上方最近的表标题和引出段落。"""

    def __init__(self, doc_title=''):
        self.doc_title = doc_title or ''
        self.headings = []      # [(级别, 文本)]
        self.recent = []        # 表格上方最近几段非空正文

    def feed_paragraph(self, text, level=None):
        if not text:
            return
        if level:
            self.headings = [(l, t) for l, t in self.headings if l < level]
            self.headings.append((level, text))
            self.recent = []
            return
        self.recent = (self.recent + [text])[-3:]

    def context(self):
        caption = next((t for t in reversed(self.recent) if is_caption(t)), '')
        lead_in = next((t for t in reversed(self.recent) if t != caption), '')[:200]
        return {
            'doc_title': self.doc_title,
            'section_path': ' › '.join(t for _, t in self.headings),
            'caption': caption,
            'lead_in': lead_in,
        }


def _value_like(t):
    """像具体取值而不像列名：纯数字、带单位的数、日期、字母数字混排的编号"""
    return bool(CELL_NUM_RE.match(t) or CELL_DATE_RE.search(t) or MIXED_RE.search(t))


def _header_like(cells):
    """像表头：都是短文本，没有数字、日期、编号。空格子只允许出现在左上角，或本身是纵向合并的延续格。"""
    texts, col = [], 0
    for t, span, v in cells:
        t = t.strip()
        if t:
            texts.append(t)
        elif v != 'continue' and col != 0:
            return False
        col += span
    return bool(texts) and all(len(t) <= 20 for t in texts) and not any(_value_like(t) for t in texts)


def detect_header_rows(rows, marked=0):
    """返回表头行数 k。优先用 XML 标记；否则第 0 行像表头就是 1 行；
    上一层有横向合并、或本行有纵向合并延续，且本行也像表头，就再加一层。"""
    if not rows:
        return 0
    if marked:
        return min(marked, len(rows) - 1)
    if not _header_like(rows[0]):
        return 0
    k = 1
    while k < len(rows) - 1 and _header_like(rows[k]) and (
            any(s > 1 for _, s, _ in rows[k - 1]) or any(v == 'continue' for _, _, v in rows[k])):
        k += 1
    return k


# ----------------------------- 4. 规范化网格 -----------------------------
def normalize(rows, k):
    """纵向合并向下填充；横向合并在表头行复制到每一列，在数据行只放第一格。返回每行列数相同的二维数组。"""
    grid, above = [], {}
    for r, cells in enumerate(rows):
        row, col = [], 0
        for text, span, vmerge in cells:
            if vmerge == 'restart':
                above[col] = text
            elif vmerge == 'continue':
                text = above.get(col, '')
            row += [text] * span if r < k else [text] + [''] * (span - 1)
            col += span
        grid.append(row)
    width = max(map(len, grid))
    return [row + [''] * (width - len(row)) for row in grid]


def flatten_headers(grid, k):
    """多层表头：每列自上而下拼接表头文字，去掉重复。k = 0 时每列名字为空。"""
    if k == 0:
        return [''] * len(grid[0])
    headers = []
    for c in range(len(grid[0])):
        parts = []
        for r in range(k):
            t = grid[r][c].strip()
            if t and t not in parts:
                parts.append(t)
        headers.append(''.join(parts))
    return headers


# ----------------------------- 5. 名称与单位 -----------------------------
def split_name_unit(header):
    """'销售额（万元）' → ('销售额', '万元')；括号里不是单位就整体当名称。"""
    h = header.strip()
    m = TAIL_RE.match(h)
    if m and UNIT_RE.match(m.group(2).strip()):
        return m.group(1).strip(), m.group(2).strip()
    return h, ''


def with_unit(value, unit):
    """纯数字的值补单位；已带单位（1500W、+5%）或不是数字则原样。"""
    if unit and NUM_RE.match(value):
        return value + unit if unit in ('%', '％') else value + ' ' + unit
    return value


# ----------------------------- 6. 分类 -----------------------------
def classify(rows, grid, k):
    """按固定顺序判断：two_col 键值表 / entity 实体属性表 / irregular 不规则表单 / data 普通数据表"""
    n = len(grid[0]) if grid else 0
    if n == 2:
        return 'two_col'
    hdr = [h.strip() for h in grid[0]] if k else []
    first_col = [rows[r][0][2] for r in range(k, len(rows)) if rows[r]]     # 第一列的 vMerge 标记
    vm_ratio = first_col.count('continue') / len(first_col) if first_col else 0
    if n == 3 and (not k or (GENERIC_RE.search(hdr[1]) and GENERIC_RE.search(hdr[2]))
                   or (vm_ratio >= 0.5 and GENERIC_RE.search(hdr[1]))):
        return 'entity'
    # 不规则：数据区有'横向合并且一格多字'的行（合计行不算），或没有表头且一半以上是空格
    odd = 0
    for cells in rows[k:]:
        filled = [t.strip() for t, _, _ in cells if t.strip()]
        spans_any = any(s > 1 and not TOTAL_RE.match(t.strip()) for t, s, _ in cells)
        if len(filled) >= 2 and spans_any:
            odd += 1
    data_cells = [c for row in grid[k:] for c in row]
    empty_ratio = (data_cells.count('') / len(data_cells)) if data_cells else 0
    if odd >= 1 or (k == 0 and empty_ratio >= 0.5):
        return 'irregular'
    return 'data'


# ----------------------------- 7. 线性化 -----------------------------
def pick_subject_col(grid, k):
    """主语列：默认第 0 列。第 0 列是序号（列名叫'序号'，或值恰好是 1、2、3…）时改用第 1 列。"""
    if len(grid[0]) < 2:
        return 0
    name = grid[0][0].strip() if k else ''
    if re.fullmatch(r'序号|编号|项次|No\.?|#', name, re.I):
        return 1
    vals = [row[0].strip() for row in grid[k:]]
    if len(vals) >= 3 and all(v == str(i + 1) for i, v in enumerate(vals)):
        return 1
    return 0


def row_texts(grid, k, subject_col=None, skip=()):
    """普通数据表：主语列是主语，其余每列生成一段'名称 值'。
    返回 [(起始行, 结束行, 文本)]，行号是原始 w:tr 的序号。skip 里的行不生成（如含嵌套表的行）。"""
    if subject_col is None:
        subject_col = pick_subject_col(grid, k)
    headers = flatten_headers(grid, k)
    out = []
    for i, row in enumerate(grid[k:]):
        if k + i in skip:
            continue
        cells = [c.strip() for c in row]
        if not any(cells):
            continue                                   # 空行
        pairs = []
        for c, (header, value) in enumerate(zip(headers, cells)):
            if c <= subject_col or value in PLACEHOLDERS:
                continue                               # 跳过主语列及它前面的列、空格子和占位符
            name, unit = split_name_unit(header)
            piece = with_unit(value, unit)
            pairs.append(name + ' ' + piece if name else piece)
        subject, body = cells[subject_col], '，'.join(pairs)
        text = subject + '：' + body if subject and body else subject or body
        out.append((k + i, k + i, text))
    return out


def two_col_sentences(grid, k, caption='', skip=()):
    """两列表：左列是名称或属性名，右列是值。
    表头是泛称（项目/参数）或没有表头，且能找到主语（'型号'那一行或表标题）→ 整表一句；
    否则逐行：'左值：列名 右值'。skip 里的行不生成。"""
    rows = [(k + i, row[0].strip(), row[1].strip())
            for i, row in enumerate(grid[k:])
            if k + i not in skip and (row[0].strip() or row[1].strip())]
    if not rows:
        return []
    generic = k == 0 or all(GENERIC_RE.search(h) for h in grid[0][:2])
    subject_row = next(((r, b) for r, a, b in rows if SUBJECT_ROW_RE.match(a)), None)
    subject = subject_row[1] if subject_row else strip_caption_no(caption)
    if generic and subject:
        rest = [(r, a, b) for r, a, b in rows if not subject_row or r != subject_row[0]]
        text = subject + '：' + '，'.join(a + ' ' + b if b else a for _, a, b in rest)
        if len(text) <= SMALL_LIMIT:
            return [(rows[0][0], rows[-1][0], text)]
        return [(r, r, subject + '：' + a + ' ' + b) for r, a, b in rest if b]   # 太长：每行都带上主语
    name, unit = ('', '') if generic else split_name_unit(grid[0][1].strip())
    out = []
    for r, a, b in rows:
        piece = with_unit(b, unit)
        body = name + ' ' + piece if name else piece
        out.append((r, r, a + '：' + body if a and body else a or body))
    return out


def entity_sentences(grid, k, skip=()):
    """三列实体属性表：第一列实体（已向下填充），第二列属性名，第三列值。同一实体的连续行合成一句。"""
    groups = []                                        # [(实体, [(行号, 属性, 值)])]
    for i, row in enumerate(grid[k:]):
        if k + i in skip:
            continue
        e, a, v = (x.strip() for x in row[:3])
        if not (a or v):
            continue
        if e and groups and groups[-1][0] == e:
            groups[-1][1].append((k + i, a, v))
        else:
            groups.append((e, [(k + i, a, v)]))
    out = []
    for e, items in groups:
        parts = [a + ' ' + v if a else v for _, a, v in items]
        if e:
            out.append((items[0][0], items[-1][0], e + '：' + '，'.join(parts)))
        else:                                          # 第一列为空（没有合并信息）：退化为逐行
            out.extend((r, r, p) for (r, _, _), p in zip(items, parts))
    return out


# ----------------------------- 8. 表级摘要（模板拼接，不用 LLM） -----------------------------
def summary_text(ctx, headers, grid, k):
    """数据表的摘要：章节路径 + 表标题 + 列名 + 行数 + 主语列的取值（主语列是数字时不列取值）"""
    cols = '、'.join(h for h in headers if h)
    caption = ctx.get('caption', '')
    text = (caption + '。' if caption else '') + '列：' + cols + '。共 ' + str(len(grid) - k) + ' 行数据。'
    sc = pick_subject_col(grid, k)
    name = headers[sc] if headers and sc < len(headers) else ''
    vals = [row[sc].strip() for row in grid[k:] if row[sc].strip()]
    if name and vals and not all(NUM_RE.match(v) for v in vals):
        uniq = list(dict.fromkeys(vals))
        shown = '、'.join(uniq[:10]) + ('……' if len(uniq) > 10 else '')
        text += name + '取值：' + shown + '（共 ' + str(len(uniq)) + ' 个）。'
    return text


def field_labels(grid, k):
    """不规则表单里的字段名：第一列的短文本，或以冒号结尾的短文本"""
    seen = []
    for row in grid[k:]:
        for i, c in enumerate(row):
            t = c.strip()
            if t and len(t) <= 12 and (i == 0 or t.endswith(('：', ':'))) and t not in seen:
                seen.append(t)
    return seen[:15]


def irregular_summary(ctx, grid, k):
    caption = ctx.get('caption', '')
    labels = field_labels(grid, k)
    text = (caption + '。' if caption else '') + '表格字段：' + '、'.join(labels) + '。'
    return text


# ----------------------------- 9. 交给 LLM 的呈现 -----------------------------
def to_markdown(grid, k):
    """规范化网格 → Markdown 表。没有表头时把第一行当表头。"""
    start = k
    headers = flatten_headers(grid, k)
    if k == 0:
        headers, start = [c.strip() for c in grid[0]], 1

    def esc(s):
        s = ' '.join(s.split()).replace('|', '\\|')
        return s or ' '

    lines = ['| ' + ' | '.join(esc(h) for h in headers) + ' |',
             '| ' + ' | '.join(['---'] * len(headers)) + ' |']
    lines += ['| ' + ' | '.join(esc(c) for c in row) + ' |' for row in grid[start:]]
    return '\n'.join(lines)
