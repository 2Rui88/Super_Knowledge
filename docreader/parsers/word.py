import base64
import io
import json
import re
import time
import zipfile

from docx import Document
from docx.oxml.ns import qn
from docx.text.paragraph import Paragraph

from .. import protocols
from . import legacy_visio
from . import word_table as T

MC = 'http://schemas.openxmlformats.org/markup-compatibility/2006'
M = 'http://schemas.openxmlformats.org/officeDocument/2006/math'
O = 'urn:schemas-microsoft-com:office:office'
V = 'urn:schemas-microsoft-com:vml'
A = 'http://schemas.openxmlformats.org/drawingml/2006/main'
C = 'http://schemas.openxmlformats.org/drawingml/2006/chart'
R = 'http://schemas.openxmlformats.org/officeDocument/2006/relationships'


# ----------------------------- 可调参数 -----------------------------
UNITS_VERSION = protocols.WORD_UNITS
MAX_SDT_DEPTH = 3            # 内容控件（w:sdt）最多展开几层
MAX_TEXT = 8 << 20           # 全文文字上限，与 Excel 解析一致
MAX_TABLES = 20_000
MAX_ENTRIES = 10_000         # docx 包里的条目数上限
MAX_EXPANDED = 256 << 20     # docx 包展开后的大小上限
TITLE_RE = re.compile(r'^(?:title|文档标题)$', re.I)
SUBTITLE_RE = re.compile(r'^(?:subtitle|副标题)$', re.I)
CAPTION_STYLE_RE = re.compile(r'^(?:caption|题注)$', re.I)
TOC_STYLE_RE = re.compile(r'^(?:toc|目录|contents|table of contents)\s*\d*$|^(?:toc heading|目录标题)$', re.I)
TOC_TITLE_RE = re.compile(r'^\s*(?:目\s*录|contents|table of contents)\s*$', re.I)
TOC_LINE_RE = re.compile(r'.{2,}?(?:\.{3,}|…+|\.\s*\.\s*\.)\s*\d{1,4}\s*$')     # 手工目录行：点线 + 页码
LIST_STYLE_RE = re.compile(r'^(?:list paragraph|列表段落|list ?bullet|list ?number)', re.I)
FIGURE_CAPTION_RE = re.compile(r'^\s*(?:(?:续)?图|(?:fig\.?|figure)\s?)\s*[0-9０-９一二三四五六七八九十百]+'
                               r'(?:[.\-－—–]\s*[0-9０-９]+)*.{0,50}$', re.I)
SKIP_TAGS = {qn('w:pPr'), qn('w:del'), qn('w:moveFrom'), qn('w:drawing'), qn('w:pict'), qn('w:object'),
             qn('w:sectPr'), '{%s}oMath' % M, '{%s}oMathPara' % M, '{%s}Fallback' % MC}


# ----------------------------- 1. 文字 -----------------------------
ZERO_WIDTH = dict.fromkeys(map(ord, '\u200b\u200c\u200d\u2060\ufeff\u00ad'), None)
SPACES = {ord(c): ' ' for c in '\t\u00a0\u2000\u2001\u2002\u2003\u2004\u2005\u2006\u2007\u2008\u2009\u202f\u205f\u3000'}
BREAKS = {ord(c): '\n' for c in '\r\u2028\u2029'}
CTRL_RE = re.compile(r'[\x00-\x08\x0b\x0c\x0e-\x1f\x7f-\x9f]')


def clean_text(text, keep_newlines=True):
    """文字清洗：去零宽字符和控制字符，各种空白合并成一个空格，首尾去空白。
    不改全角半角、大小写和数字写法——型号、编码必须原样保留。"""
    text = text.replace('\x00', '\ufffd').translate(ZERO_WIDTH).translate(SPACES).translate(BREAKS)
    text = CTRL_RE.sub('', text)
    if not keep_newlines:
        text = text.replace('\n', ' ')
    lines = [' '.join(line.split()) for line in text.split('\n')]
    return '\n'.join(line for line in lines if line).strip()


def run_texts(node):
    """深度优先遍历段落内容，产出文字片段。
    读：run 里的 w:t、制表符、手动换行、不换行连字符，以及嵌套在超链接、智能标记、修订插入、
        行内内容控件、简单域里的 run。
    不读：修订删除的内容、域代码、隐藏文字、图和嵌入对象、脚注批注引用、公式。
    mc:AlternateContent 只走第一个 mc:Choice，避免预览图里的文字被读两遍。"""
    for child in node:
        tag = child.tag
        if tag == qn('w:r'):
            rpr = child.find(qn('w:rPr'))
            if rpr is not None and rpr.find(qn('w:vanish')) is not None:
                continue                                    # 隐藏文字
            for piece in child:
                t = piece.tag
                if t == qn('w:t'):
                    yield piece.text or ''
                elif t == qn('w:tab'):
                    yield ' '
                elif t in (qn('w:br'), qn('w:cr')) and piece.get(qn('w:type')) in (None, 'textWrapping'):
                    yield '\n'                               # 分页、分栏符不算换行
                elif t == qn('w:noBreakHyphen'):
                    yield '-'
        elif tag in SKIP_TAGS:
            continue
        elif tag == '{%s}AlternateContent' % MC:
            choices = child.findall('{%s}Choice' % MC)
            yield from run_texts(choices[0] if choices else child)
        else:
            yield from run_texts(child)


def paragraph_text(p, keep_newlines=True):
    return clean_text(''.join(run_texts(p)), keep_newlines)


def split_long(text, budget):
    """超过预算的一段文字按句读切开：从预算位置往回，在后半段里找 。？！； 或空白；找不到就按预算硬切。"""
    out, rest = [], text
    while len(rest) > budget:
        cut = budget
        for i in range(cut - 1, cut // 2, -1):
            if rest[i] in '。？！；' or rest[i].isspace():
                cut = i + 1
                break
        out.append(rest[:cut].strip())
        rest = rest[cut:].lstrip()
    if rest:
        out.append(rest)
    return out


# ----------------------------- 2. 样式 -----------------------------
def style_chain(paragraph):
    """段落样式及其基样式，最多 3 个。取不到样式时没有元素。"""
    style, hops = None, 0
    try:
        style = paragraph.style
    except Exception:
        return
    while style is not None and hops < 3:
        yield style
        try:
            style = style.base_style
        except Exception:
            return
        hops += 1


def style_name(paragraph):
    for style in style_chain(paragraph):
        return (style.name or '').strip()
    return ''


def outline_level(p):
    """段落设置里直接指定的大纲级别（w:pPr/w:outlineLvl，0–8 对应 1–9 级）。"""
    ppr = p.find(qn('w:pPr'))
    lvl = ppr.find(qn('w:outlineLvl')) if ppr is not None else None
    try:
        value = int(lvl.get(qn('w:val')))
    except (AttributeError, TypeError, ValueError):
        return None
    return value + 1 if 0 <= value <= 9 else None


def heading_level(paragraph):
    explicit = outline_level(paragraph._p)
    if explicit is not None:
        return explicit if explicit <= 9 else None
    for style in style_chain(paragraph):
        match = re.fullmatch(r'(?:heading|标题)\s*([1-9])', (style.name or '').strip(), re.I)
        if match:
            return int(match[1])
    return None


def num_pr(paragraph):
    """段落的编号定义 (numId, ilvl)。先看段落自己的设置，再沿样式链找。没有编号返回 None。"""
    ppr = paragraph._p.find(qn('w:pPr'))
    node = ppr.find(qn('w:numPr')) if ppr is not None else None
    if node is None:
        for style in style_chain(paragraph):
            sppr = style.element.find(qn('w:pPr'))
            node = sppr.find(qn('w:numPr')) if sppr is not None else None
            if node is not None:
                break
    if node is None:
        return None
    num_id, ilvl = node.find(qn('w:numId')), node.find(qn('w:ilvl'))

    def number(item, default):
        try:
            return int(item.get(qn('w:val')))
        except (AttributeError, TypeError, ValueError):
            return default
    return number(num_id, 0), max(0, min(8, number(ilvl, 0)))


# ----------------------------- 3. 列表编号 -----------------------------
class ListNumbering:
    """列表编号：按 numId 记计数器，还原段落文字里没有的序号或项目符号。
    不处理编号重启规则（w:lvlRestart），只认 w:startOverride。"""

    CN = '零一二三四五六七八九'

    def __init__(self, doc):
        self.nums, self.counters = {}, {}
        try:
            numbering = doc.part.numbering_part.element
        except Exception:
            return
        abstract = {}
        for a in numbering.findall(qn('w:abstractNum')):
            levels = {}
            for lvl in a.findall(qn('w:lvl')):
                fmt, text, start = lvl.find(qn('w:numFmt')), lvl.find(qn('w:lvlText')), lvl.find(qn('w:start'))
                fonts = lvl.find(qn('w:rPr') + '/' + qn('w:rFonts'))
                levels[self._int(lvl, 'ilvl', 0)] = {
                    'fmt': fmt.get(qn('w:val')) if fmt is not None else 'decimal',
                    'text': text.get(qn('w:val')) if text is not None else '',
                    'start': self._int(start, 'val', 1) if start is not None else 1,
                    'symbol': fonts is not None and (fonts.get(qn('w:ascii')) or '').lower() in
                              ('symbol', 'wingdings', 'wingdings 2', 'wingdings 3'),
                }
            abstract[a.get(qn('w:abstractNumId'))] = levels
        for n in numbering.findall(qn('w:num')):
            ref = n.find(qn('w:abstractNumId'))
            if ref is None:
                continue
            levels = dict(abstract.get(ref.get(qn('w:val')), {}))
            for over in n.findall(qn('w:lvlOverride')):
                start, ilvl = over.find(qn('w:startOverride')), self._int(over, 'ilvl', 0)
                if start is not None and ilvl in levels:
                    levels[ilvl] = dict(levels[ilvl], start=self._int(start, 'val', 1))
            self.nums[n.get(qn('w:numId'))] = levels

    @staticmethod
    def _int(node, attr, default):
        try:
            return int(node.get(qn('w:' + attr)))
        except (AttributeError, TypeError, ValueError):
            return default

    @classmethod
    def chinese(cls, n):
        """1 → 一，11 → 十一，21 → 二十一，105 → 一百零五。"""
        if n < 10:
            return cls.CN[n]
        if n < 100:
            return ('十' if n < 20 else cls.CN[n // 10] + '十') + (cls.CN[n % 10] if n % 10 else '')
        if n < 1000:
            return cls.CN[n // 100] + '百' + (cls.chinese(n % 100) if n % 100 >= 10 else
                                             '零' + cls.CN[n % 100] if n % 100 else '')
        return str(n)

    @classmethod
    def render(cls, fmt, n):
        if fmt in ('lowerLetter', 'upperLetter'):
            s = ''
            while n:
                n, r = divmod(n - 1, 26)
                s = chr(97 + r) + s
            return s.upper() if fmt == 'upperLetter' else s
        if fmt in ('lowerRoman', 'upperRoman'):
            out = ''
            for value, glyph in [(1000, 'm'), (900, 'cm'), (500, 'd'), (400, 'cd'), (100, 'c'), (90, 'xc'),
                                 (50, 'l'), (40, 'xl'), (10, 'x'), (9, 'ix'), (5, 'v'), (4, 'iv'), (1, 'i')]:
                while n >= value:
                    out, n = out + glyph, n - value
            return out.upper() if fmt == 'upperRoman' else out
        if fmt == 'decimalZero':
            return '%02d' % n
        if fmt in ('decimalFullWidth', 'decimalFullWidth2'):
            return str(n).translate(str.maketrans('0123456789', '０１２３４５６７８９'))
        if fmt in ('decimalEnclosedCircle', 'decimalEnclosedCircleChinese') and 1 <= n <= 20:
            return chr(0x245F + n)
        if fmt.startswith(('chinese', 'japanese', 'ideograph', 'taiwanese')):
            return cls.chinese(n)
        return str(n)

    def marker(self, num_id, ilvl):
        """这一项的编号标记（如 '1.'、'一、'、'①'、'1.1'、'•'），并推进计数器。没有编号定义时返回 ''。"""
        levels = self.nums.get(str(num_id))
        if not levels:
            return ''
        spec = levels.get(ilvl) or {'fmt': 'bullet', 'text': '•', 'start': 1, 'symbol': False}
        counter = self.counters.setdefault(str(num_id), {})
        counter[ilvl] = counter.get(ilvl, spec['start'] - 1) + 1
        for deeper in [i for i in counter if i > ilvl]:
            del counter[deeper]
        if spec['fmt'] == 'none':
            return ''
        if spec['fmt'] == 'bullet':
            glyph = spec['text'].strip()
            private = bool(glyph) and 0xE000 <= ord(glyph[0]) <= 0xF8FF      # Wingdings、Symbol 字体的字符
            return '•' if not glyph or spec['symbol'] or private or not glyph.isprintable() else glyph

        def number(level):
            other = levels.get(level) or spec
            return self.render(other['fmt'], counter.get(level, other['start']))
        return re.sub(r'%([1-9])', lambda m: number(int(m.group(1)) - 1), spec['text']).strip()


# ----------------------------- 4. 图和嵌入对象 -----------------------------
def paragraph_events(node, target):
    """Yield text and object locations in visible XML order."""
    if node.tag in {qn('w:object'), qn('w:drawing'), qn('w:pict')}:
        image = node.find('.//{%s}imagedata' % V)
        blip = node.find('.//{%s}blip' % A)
        preview = target(image.get('{%s}id' % R)) if image is not None else ''
        if blip is not None and not preview:
            preview = target(blip.get('{%s}embed' % R))
        if node.tag == qn('w:object'):
            ole = node.find('{%s}OLEObject' % O)
            prog = ole.get('ProgID', '') if ole is not None else ''
            yield {'kind': 'visio' if prog.lower().startswith('visio.') else 'ole',
                   'prog_id': prog, 'part': target(ole.get('{%s}id' % R)) if ole is not None else '',
                   'preview': preview}
        elif node.find('.//{%s}chart' % C) is not None:
            yield {'kind': 'chart', 'part': '', 'preview': ''}
        elif blip is not None or image is not None:
            yield {'kind': 'image', 'part': '', 'preview': preview,
                   'floating': node.find('.//{%s}anchor' %
                       'http://schemas.openxmlformats.org/drawingml/2006/wordprocessingDrawing') is not None}
        return
    if node.tag in SKIP_TAGS:
        return
    if node.tag == qn('w:r'):
        props = node.find(qn('w:rPr'))
        if props is not None and props.find(qn('w:vanish')) is not None:
            return
    if node.tag == '{%s}AlternateContent' % MC:
        choices = [child for child in node if child.tag == '{%s}Choice' % MC]
        if choices:
            yield from paragraph_events(choices[0], target)
        else:
            for child in node.find('{%s}Fallback' % MC) or ():
                yield from paragraph_events(child, target)
        return
    if node.tag == qn('w:t'):
        yield node.text or ''
        return
    if node.tag == qn('w:tab'):
        yield ' '
        return
    if node.tag in (qn('w:br'), qn('w:cr')) and node.get(qn('w:type')) in (None, 'textWrapping'):
        yield '\n'
        return
    if node.tag == qn('w:noBreakHyphen'):
        yield '-'
        return
    for child in node:
        yield from paragraph_events(child, target)


# ----------------------------- 5. 按文档顺序遍历 -----------------------------
def walk_blocks(container, depth=0, in_toc=False, counter=None):
    """按文档顺序产出 ('p' | 'tbl', 元素, 块序号, 是否在目录里)。
    块序号从 1 起，只数 w:p 和 w:tbl。w:sdt（内容控件）展开它的 w:sdtContent，最多 MAX_SDT_DEPTH 层；
    目录内容控件里的段落标记为目录。"""
    if counter is None:
        counter = [0]
    for el in container:
        if el.tag in (qn('w:p'), qn('w:tbl')):
            counter[0] += 1
            yield 'p' if el.tag == qn('w:p') else 'tbl', el, counter[0], in_toc
        elif el.tag == qn('w:sdt') and depth < MAX_SDT_DEPTH:
            content = el.find(qn('w:sdtContent'))
            if content is not None:
                gallery = el.find(qn('w:sdtPr') + '/' + qn('w:docPartObj') + '/' + qn('w:docPartGallery'))
                name = gallery.get(qn('w:val'), '') if gallery is not None else ''
                yield from walk_blocks(content, depth + 1, in_toc or 'table of contents' in name.lower(), counter)


def is_figure_caption(text):
    return bool(text) and bool(FIGURE_CAPTION_RE.match(text)) and not re.search(r'所示|如下|见|从图|图中', text)


class ContextTracker(T.ContextTracker):
    """在 table_ref.ContextTracker 上补一条：一张表处理完后清空它上方记下的表标题和引出段落，
    免得上一张表的标题被下一张表沿用。"""

    def feed_table(self):
        self.recent = []


# ----------------------------- 6. 表格 → 单元 -----------------------------
def live_rows(tbl):
    """表格里有效的行：去掉带修订删除标记的行（w:trPr/w:del）。"""
    return [tr for tr in tbl.findall(qn('w:tr'))
            if tr.find(qn('w:trPr')) is None or tr.find(qn('w:trPr')).find(qn('w:del')) is None]


def read_rows(trs):
    """行列表 → [[(text, gridSpan, vMerge), ...], ...]，同 table_ref.read_rows，
    区别是接受行列表，单元格文字改用 paragraph_text（不读隐藏文字和修订删除的内容）。"""
    rows = []
    for tr in trs:
        cells = []
        for tc in tr.findall(qn('w:tc')):
            pr = tc.find(qn('w:tcPr'))
            text = ' '.join(paragraph_text(p, keep_newlines=False) for p in tc.findall(qn('w:p'))).strip()
            span, vmerge = 1, None
            if pr is not None:
                gs, vm = pr.find(qn('w:gridSpan')), pr.find(qn('w:vMerge'))
                try:
                    span = int(gs.get(qn('w:val'))) if gs is not None else 1
                except (TypeError, ValueError):
                    span = 1
                if vm is not None:
                    vmerge = 'restart' if vm.get(qn('w:val')) == 'restart' else 'continue'
            if span > 1024:
                raise ValueError('Word table column span exceeds the limit')
            cells.append((text, max(1, span), vmerge))
        rows.append(cells)
    return rows


def marked_header_rows(trs):
    """设置了'重复标题行'的行数（从第 0 行起连续计数）。XML 标记是 w:trPr/w:tblHeader。"""
    n = 0
    for tr in trs:
        pr = tr.find(qn('w:trPr'))
        if pr is not None and pr.find(qn('w:tblHeader')) is not None:
            n += 1
        else:
            break
    return n


def analyze(trs):
    """一张表的结构：rows / k / grid / headers / kind。不规则表单一律按没有表头处理——
    已填写的表单第一行全是短文字时会被误判成表头，这一行的填写内容就会丢。"""
    rows = read_rows(trs)
    width = max((sum(span for _, span, _ in row) for row in rows), default=0)
    if width > 1024 or width * len(rows) > 250_000:
        raise ValueError('Word table grid exceeds the extraction limit')
    k = min(T.detect_header_rows(rows, marked_header_rows(trs)), max(0, len(rows) - 1))
    grid = T.normalize(rows, k)
    kind = T.classify(rows, grid, k)
    if kind == 'irregular':
        k, grid = 0, T.normalize(rows, 0)
    return rows, k, grid, T.flatten_headers(grid, k), kind


def form_lines(grid, k, skip, budget):
    """不规则表单的逐行文本，产出 (行号, 文本)。每行非空格子用 ' | ' 连接，标签和填写值原样保留。
    一行超过预算时先按格子拆开，再对超长的格子按句读切，每一行都带上这一行第一格的文字。"""
    for i, row in enumerate(grid[k:]):
        if k + i in skip:
            continue
        filled = [c.strip() for c in row if c.strip()]
        if not filled:
            continue
        line = ' | '.join(filled)
        if len(line) <= budget:
            yield k + i, line
            continue
        label = filled[0]
        for cell in filled[1:] if len(filled) > 1 else filled:
            if len(filled) == 1 or len(label) + 3 >= budget:
                for piece in split_long(cell, budget):
                    yield k + i, piece
            else:
                for piece in split_long(cell, budget - len(label) - 3):
                    yield k + i, label + ' | ' + piece


def summary_text(ctx, headers, grid, k, budget):
    """数据表的摘要。完整摘要超过预算时去掉主语列的取值。"""
    full = T.summary_text(ctx, headers, grid, k)
    if len(full) <= budget:
        return full
    caption = ctx.get('caption', '')
    return (caption + '。' if caption else '') + '列：' + '、'.join(h for h in headers if h) + \
        '。共 ' + str(len(grid) - k) + ' 行数据。'


def irregular_summary(ctx, grid, k):
    """不规则表单的摘要：表标题 + 字段名。找不到字段名时只报行列数，不产出空的字段列表。"""
    caption, labels = ctx.get('caption', ''), T.field_labels(grid, k)
    head = caption + '。' if caption else ''
    if labels:
        return head + '表格字段：' + '、'.join(labels) + '。'
    return head + '共 %d 行 %d 列的表格。' % (len(grid) - k, len(grid[0]))


def table_units(tbl, ctx, section, table_id, block, budget, depth=0):
    """一张表 → (单元列表, 概要)。规则同 table_ref.process_table，产出的是单元而不是 chunk：
    - 不加前缀：文档标题、章节、表标题由 Go 侧统一加；
    - 行号对外 1 起始（row_start、row_end 是原始 w:tr 的序号，含表头行）；
    - 不规则表单除了摘要，再产出逐行文本（table_text），填写的内容不丢。"""
    if depth >= 16:
        raise ValueError('Word table nesting exceeds the extraction limit')
    trs = live_rows(tbl)
    rows = read_rows(trs)
    info = {'table_id': table_id, 'block': block, 'kind': 'empty', 'n_header': 0, 'rows': len(rows),
            'cols': max([sum(c[1] for c in cells) for cells in rows] or [0]), 'nested': 0}
    if not any(t.strip() and t.strip() not in T.PLACEHOLDERS for cells in rows for t, _, _ in cells) and len(list(tbl.iter(qn('w:tbl')))) == 1:
        return [], info                                       # 没有文字的表（占位、纯图片）：不产出单元
    nested = {i for i, tr in enumerate(trs) if any(tc.find(qn('w:tbl')) is not None for tc in tr.findall(qn('w:tc')))}
    if not nested and (info['cols'] == 1 or len(rows) == 1):
        info['kind'] = 'layout'                               # 版式表：加框的段落、签署栏。当文本处理，每格一行
        lines = [' | '.join(t.strip() for t, _, _ in cells if t.strip()) for cells in rows]
        return [{'type': 'text', 'text': text, 'block': block, 'section_path': list(section), 'role': 'body',
                 'table_id': table_id, 'row_start': row, 'row_end': row}
                for row, text in enumerate(lines, 1) if text], info
    rows, k, grid, headers, kind = analyze(trs)
    out = []

    def add(utype, text, r0, r1):
        out.append({'type': utype, 'text': text, 'block': block, 'table_id': table_id, 'kind': kind,
                    'row_start': r0 + 1, 'row_end': r1 + 1, 'n_header': k,
                    'caption': ctx.get('caption', ''), 'section_path': list(section)})

    has_pictures = any(tbl.iter(qn('w:drawing'))) or any(tbl.iter(qn('w:pict')))
    if kind == 'two_col':
        spans = T.two_col_sentences(grid, k, ctx.get('caption', ''), skip=nested)
        single = not has_pictures and len(grid) - k - len(nested) == 1            # 只有一行数据：这一行就是整表
        for r0, r1, text in spans:
            add('table_row' if r0 == r1 and not single else 'table_whole', text, r0, r1)
    elif kind == 'entity':
        for r0, r1, text in T.entity_sentences(grid, k, skip=nested):
            add('table_row', text, r0, r1)
    elif kind == 'irregular':
        add('table_summary', irregular_summary(ctx, grid, k), 0, len(rows) - 1)
        for r, text in form_lines(grid, k, nested, budget):
            add('table_text', text, r, r)
    else:
        spans = T.row_texts(grid, k, skip=nested)
        whole = '\n'.join(t for _, _, t in spans)
        if spans and not has_pictures and len(whole) <= min(T.SMALL_LIMIT, budget):
            add('table_whole', whole, spans[0][0], spans[-1][1])
            out[-1]['row_ranges'] = [[first + 1, last + 1] for first, last, _ in spans]
        else:
            add('table_summary', summary_text(ctx, headers, grid, k, budget), 0, len(rows) - 1)
            for r0, r1, text in spans:
                add('table_row', text, r0, r1)

    # 嵌套表：内层表递归按同样流程处理，外层单元格的值（和这一列的列名）加在内层每一句前面
    for r in sorted(nested):
        if r < k or r >= len(grid):
            continue
        col = 0
        for ci, tc in enumerate(trs[r].findall(qn('w:tc'))):
            span = rows[r][ci][1] if ci < len(rows[r]) else 1
            inner_tables = tc.findall(qn('w:tbl'))
            col += span
            if not inner_tables:
                continue
            outer = [c for i, c in enumerate(grid[r]) if c.strip() and not col - span <= i < col]
            col_name = headers[col - span] if col - span < len(headers) else ''
            lead = ' '.join(outer + ([col_name] if col_name else []))
            for inner in inner_tables:
                for unit in table_units(inner, ctx, section, table_id, block, budget, depth + 1)[0]:
                    unit['text'] = (lead + ' ' + unit['text']).strip()
                    unit.update(table_id=table_id, row_start=r + 1, row_end=r + 1)
                    unit.pop('row_ranges', None)
                    out.append(unit)
    info.update(kind=kind, n_header=k, nested=len(nested))
    return out, info


# ----------------------------- 7. 整份文档 → 单元 -----------------------------
def build_units(doc, budget=800, doc_title=''):
    """整份 docx → dict：version / title / units / tables / figures / warnings。
    units 按文档顺序排列，分文本单元和表格单元两种形状：
      文本：{type: 'text', text, block, section_path, role}
      表格：{type: table_whole | table_row | table_summary | table_text, text, block, table_id, kind,
             row_start, row_end, n_header, caption, section_path}"""
    tracker, numbering = ContextTracker(doc_title), ListNumbering(doc)
    out = {'version': UNITS_VERSION, 'title': '', 'property_title': (doc.core_properties.title or '').strip(),
           'units': [], 'tables': [], 'figures': [], 'warnings': []}
    state = {'size': 0, 'tables': 0, 'title_seen': False}
    section = lambda: [t for _, t in tracker.headings]
    rels = doc.part.rels
    def rel_target(rid):
        rel = rels.get(rid)
        return str(rel.target_part.partname).lstrip('/') if rel is not None and not rel.is_external else ''

    def register(obj, block, position, **location):
        if len(out['figures']) >= 4000:
            raise ValueError('document exceeds the figure limit')
        out['figures'].append(dict(obj, index=len(out['figures']) + 1, block=block,
                                   position=position, section_path=section(), caption='', **location))

    def check(text):
        state['size'] += len(text)
        if state['size'] > MAX_TEXT:
            raise ValueError('document exceeds the extracted text limit')

    for kind, el, block, in_toc in walk_blocks(doc.element.body):
        if kind == 'tbl':
            state['tables'] += 1
            if state['tables'] > MAX_TABLES:
                raise ValueError('document exceeds the table limit')
            out['tables'].append({'block': block, 'table_id': state['tables']})
            if in_toc:
                continue
            units, info = table_units(el, tracker.context(), section(), state['tables'], block, budget)
            out['tables'][-1].update(info)
            for row, tr in enumerate(live_rows(el), 1):
                for p in tr.iter(qn('w:p')):
                    for pos, obj in enumerate(paragraph_events(p, rel_target), 1):
                        if isinstance(obj, dict):
                            register(obj, block, pos, table_id=state['tables'], row_start=row)
            out['units'].extend(units)
            for unit in units:
                check(unit['text'])
            if info['kind'] == 'empty':
                out['warnings'].append('表格 %d 没有内容' % info['table_id'])
            tracker.feed_table()
            continue
        para, text = Paragraph(el, doc), paragraph_text(el)
        name = style_name(para)
        if in_toc or TOC_STYLE_RE.match(name) or TOC_TITLE_RE.match(text) or TOC_LINE_RE.fullmatch(text):
            continue                                           # 目录不进索引
        if TITLE_RE.match(name) and not state['title_seen'] and not tracker.headings:
            state['title_seen'], out['title'] = True, text     # 文档标题不产出单元，标题文字由 Go 侧统一加
            continue
        level = heading_level(para)
        if level:
            if text:
                tracker.feed_paragraph(text.replace('\n', ' '), level)
                out['units'].append({'type': 'heading', 'level': level, 'text': text,
                                     'block': block, 'section_path': section()})
                check(text)
            continue                                           # 标题本身不产出单元，文字进入章节路径
        pr, marker = num_pr(para), ''
        if is_figure_caption(text):
            role = 'figure_caption'
        elif CAPTION_STYLE_RE.match(name) or T.is_caption(text):
            role = 'caption'
        elif pr is not None or LIST_STYLE_RE.match(name):
            role = 'list'
            marker = numbering.marker(*pr) if pr is not None else ''
        elif SUBTITLE_RE.match(name):
            role = 'subtitle'
        else:
            role = 'body'

        def emit(raw, pos):
            nonlocal marker
            body = clean_text(raw)
            if not body:
                return
            if marker:
                body, marker = marker + ' ' + body, ''
            out['units'].append({'type': 'text', 'text': body, 'block': block,
                                 'section_path': section(), 'role': role, 'position': pos})
            check(body)

        buffer = []
        floaters = []
        position = 0
        for event in paragraph_events(el, rel_target):
            position += 1
            if isinstance(event, str):
                buffer.append(event)
            elif event.pop('floating', False):
                floaters.append(event)
            else:
                emit(''.join(buffer), position - 1)
                buffer.clear()
                register(event, block, position)
        emit(''.join(buffer), position + 1)
        for i, obj in enumerate(floaters, position + 2):
            register(obj, block, i)
        tracker.feed_paragraph(text)

    captions = [u for u in out['units'] if u.get('role') == 'figure_caption']
    used_captions = set()
    for fig in out['figures']:
        candidates = [u for u in captions if u['section_path'] == fig['section_path']
                      and u['block'] not in used_captions and abs(u['block'] - fig['block']) == 1]
        if candidates:
            caption = max(candidates, key=lambda unit: unit['block'])
            fig['caption'], fig['caption_block'] = caption['text'], caption['block']
            used_captions.add(caption['block'])
    return out


def enrich_legacy_visio(doc, result, timeout, max_bytes):
    candidates = [figure for figure in result['figures'] if figure['kind'] in ('ole', 'visio')
                  and figure['part'] and not figure['part'].lower().endswith('.vsdx')]
    if not candidates or not timeout:
        return
    parts = {str(part.partname).lstrip('/'): part for part in doc.part.package.parts}
    deadline = time.monotonic() + timeout
    # Parse each distinct OLE part before spending time on previews.
    input_remaining = max_bytes
    graph_remaining = min(max_bytes, 8 << 20)
    appendix_titles = {unit['block']: unit for unit in result['units'] if unit['type'] == 'text'
                       and re.fullmatch(r'附录\s*[A-ZＡ-Ｚ]\s*[^\n]{0,100}流程图', unit['text'])}
    flows, placements = {}, {}
    for figure in candidates:
        name = figure['part']
        if name not in parts:
            continue
        if name not in flows:
            if time.monotonic() >= deadline:
                break
            payload = parts[name].blob
            if len(payload) > input_remaining:
                continue
            input_remaining -= len(payload)
            drawing = legacy_visio.drawing_stream(payload, max_bytes)
            placements[name] = {}
            flows[name] = legacy_visio.parse(drawing, deadline, placements[name]) if drawing else None
        if flows[name] is not None:
            flow = flows[name]
            size = len(json.dumps(flow, ensure_ascii=False).encode())
            if size <= graph_remaining:
                graph_remaining -= size
            else:
                flow = {'status': 'unavailable', 'reason': 'legacy Visio document graph exceeds limit'}
            figure.update(kind='visio', visio_format='vsd', legacy_flow=flow)
            title = appendix_titles.get(figure['block'] - 1)
            if not figure['caption'] and title and title['section_path'] == figure['section_path']:
                figure.update(caption=title['text'], caption_block=title['block'])

    preview_remaining = min(max_bytes, 8 << 20)
    for figure in candidates:
        name = figure['preview']
        if figure.get('visio_format') != 'vsd' or name not in parts or not preview_remaining:
            continue
        if time.monotonic() >= deadline:
            break
        payload = parts[name].blob
        if len(payload) <= max_bytes:
            geometry = placements[figure['part']].get(1) if figure['legacy_flow']['status'] == 'parsed' else None
            png, regions, routes = legacy_visio.preview_png(payload, deadline, min(preview_remaining, 2 << 20), geometry)
            if png:
                preview_remaining -= len(png)
                figure['preview_png'] = base64.b64encode(png).decode('ascii')
                if regions:
                    figure['preview_regions'] = regions
                if routes:
                    figure['preview_routes'] = routes


def check_package(payload):
    """Reject packages that would exhaust memory or are not Word documents, before anything is parsed."""
    with zipfile.ZipFile(io.BytesIO(payload)) as archive:
        entries = archive.infolist()
        if len(entries) > MAX_ENTRIES or sum(item.file_size for item in entries) > MAX_EXPANDED:
            raise ValueError('Word package exceeds the expanded size or entry limit')
        if len({item.filename for item in entries}) != len(entries):
            raise ValueError('duplicate Word package entries')
        if "word/document.xml" not in archive.namelist():
            raise ValueError('Word document part is absent')


def open_docx(payload):
    """A validated, opened docx. Raises ValueError for anything that is not a Word document."""
    check_package(payload)
    doc = Document(io.BytesIO(payload))
    if doc.part.content_type != "application/vnd.openxmlformats-officedocument.wordprocessingml.document.main+xml":
        raise ValueError("the package is not a DOCX document")
    return doc


def table_structure(doc, table_id):
    """第 table_id 张顶层表的结构，给引用回看用：headers / grid / cells（带合并信息）/ markdown。"""
    trs, n = None, 0
    for kind, el, _, _ in walk_blocks(doc.element.body):
        if kind == 'tbl':
            n += 1
            if n == table_id:
                trs = live_rows(el)
                break
    if trs is None:
        raise ValueError('table %d not found' % table_id)
    rows = read_rows(trs)
    if not rows:
        return {'table_id': table_id, 'kind': 'empty', 'n_header': 0, 'headers': [], 'grid': [], 'cells': [], 'markdown': ''}
    _, k, grid, headers, kind = analyze(trs)
    at = {}
    for r, cells_row in enumerate(rows):                       # 先记下每个格子的起点，算纵向合并时要往下看
        col = 0
        for cell in cells_row:
            at[(r, col)] = cell
            col += cell[1]
    cells = []
    for r, cells_row in enumerate(rows):                       # 还原 rowspan / colspan，跳过纵向合并的延续格
        shown, col = [], 0
        for cell in cells_row:
            if cell[2] != 'continue':
                rowspan = 1
                while at.get((r + rowspan, col), ('', 1, None))[2] == 'continue':
                    rowspan += 1
                shown.append({'text': cell[0], 'colspan': cell[1], 'rowspan': rowspan})
            col += cell[1]
        cells.append(shown)
    return {'table_id': table_id, 'kind': kind, 'n_header': k, 'headers': headers, 'grid': grid, 'cells': cells,
            'markdown': T.to_markdown(grid, k)}
