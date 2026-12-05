"""Read embedded Visio 2003–2010 drawings with explicit ShapeSheet endpoint formulas."""
import io
import math
from pathlib import Path
import re
import struct
import subprocess
import tempfile
import time

import olefile

from . import visio_preview


_OLE = bytes.fromhex('D0 CF 11 E0 A1 B1 1A E1')
_SIGNATURE = b'Visio (TM) Drawing\r\n'
_POINTER = struct.Struct('<I4xIIH')
_CHUNK = struct.Struct('<IIIIHB')
_SHAPES = {0x47, 0x48, 0x4E}
_LIST_TRAILERS = {0x71, 0x70, 0x6B, 0x6A, 0x69, 0x66, 0x65, 0x2C}
_EXTRA_TRAILERS = {0x64, 0x65, 0x66, 0x69, 0x6A, 0x6B, 0x6F, 0x71, 0x92,
                   0xA9, 0xB4, 0xB6, 0xB9, 0xC7}
_NO_TRAILERS = {0x1F, 0xC9, 0x2D, 0xD1}
_MAX_RECORDS = 20_000
_MAX_PAGES = 32
_MAX_EXPANDED_BYTES = 16 << 20
_CJK_LINE_WRAP = re.compile(r'(?<=[\u3400-\u9fff])[\r\n]+(?=[\u3400-\u9fff])')


def _u32(data, offset):
    return struct.unpack_from('<I', data, offset)[0]


def drawing_stream(payload, max_bytes):
    """Return the stream of a compound Visio object, or None for an unrelated object."""
    if len(payload) > max_bytes or not payload.startswith(_OLE):
        return None
    try:
        with olefile.OleFileIO(io.BytesIO(payload)) as ole:
            if not ole.exists('VisioDocument') or ole.get_size('VisioDocument') > max_bytes:
                return None
            with ole.openstream('VisioDocument') as stream:
                drawing = stream.read()
    except (OSError, ValueError, struct.error, IndexError):
        return None
    return drawing if drawing.startswith(_SIGNATURE) else None


# Visio's compressed streams use an LZSS window with an initial 18-byte displacement.
# Stream and chunk framing reference: LibreOffice libvisio, VSDInternalStream and VSDParser.
def _inflate(data, limit, deadline):
    output = bytearray()
    window = bytearray(4096)
    pos = 0
    while pos < len(data):
        if time.monotonic() >= deadline:
            raise TimeoutError
        flags = data[pos]
        pos += 1
        for bit in range(8):
            if pos == len(data):
                break
            if flags & (1 << bit):
                value = data[pos]
                pos += 1
                start = len(output)
                window[start & 4095] = value
                output.append(value)
            elif pos + 1 < len(data):
                low, high = data[pos:pos + 2]
                pos += 2
                start = low + ((high & 0xF0) << 4) + 18
                for index in range(high % 16 + 3):
                    value = window[(start + index) & 4095]
                    window[len(output) & 4095] = value
                    output.append(value)
            else:
                pos += 1
        if len(output) > limit:
            raise ValueError('expanded Visio drawing exceeds limit')
    return output


def _pointers(data, shift):
    offset = _u32(data, shift) + shift - 4
    if offset < 0:
        raise ValueError('invalid Visio stream directory')
    count = _u32(data, offset + 4)
    begin = offset + 12
    if count > _MAX_RECORDS or begin + count * _POINTER.size > len(data):
        raise ValueError('invalid Visio stream directory')
    return [_POINTER.unpack_from(data, begin + index * _POINTER.size) for index in range(count)]


def _chunks(data, deadline):
    offset = 0
    count = 0
    while offset < len(data):
        if not data[offset]:
            offset += 1
            continue
        count += 1
        if count > _MAX_RECORDS:
            raise ValueError('Visio drawing exceeds record limit')
        if time.monotonic() >= deadline:
            raise TimeoutError
        kind, shape_id, child_list, length, level, flags = _CHUNK.unpack_from(data, offset)
        start = offset + _CHUNK.size
        end = start + length
        trailer = 8 if child_list or kind in _LIST_TRAILERS else 0
        if child_list or (level == 2 and (flags == 0x55 or flags == 0x54 and kind == 0xAA)
                          or level == 3 and flags not in (0x50, 0x54)):
            trailer += 4
        if kind in _EXTRA_TRAILERS and trailer not in (4, 12):
            trailer += 4
        if kind in _NO_TRAILERS:
            trailer = 0
        if end + trailer > len(data):
            raise ValueError('truncated Visio shape record')
        yield kind, shape_id, level, data[start:end]
        offset = end + trailer


def _endpoint_targets(data):
    """Accept the paired explicit Sheet references in a v11 1-D connection-point formula."""
    targets = [set(), set()]
    offset = 38  # four cached coordinates and their unit tags precede the formula blocks
    while offset + 6 <= len(data):
        length = _u32(data, offset)
        if length < 6 or offset + length > len(data):
            break
        block_type, cell = data[offset + 4:offset + 6]
        formula = data[offset + 6:offset + length]
        # Each 0x70 token is a cross-sheet reference. The two records must name the same
        # shape and the same Connections row, using the X and Y fields respectively.
        if (block_type == 2 and cell < 4 and len(formula) == 35
                and formula[0] == formula[12] == 0x70
                and formula[1:9] == formula[13:21]
                and formula[9:12] == b'\x07\x00\x00' and formula[21:24] == b'\x07\x01\x00'):
            targets[cell // 2].add(_u32(formula, 1))
        offset += length
    return tuple(end.pop() if len(end) == 1 else None for end in targets)


def _shape_text(data):
    text = data[8:].decode('utf-16-le', errors='replace').strip('\x00\r\n ')
    return ' '.join(_CJK_LINE_WRAP.sub('', text).split())


def _page_graph(data, page, deadline, placement=None):
    shapes = {}
    active = []
    page_size = None
    for kind, shape_id, level, chunk in _chunks(data, deadline):
        while active and active[-1][0] >= level:
            active.pop()
        if kind in _SHAPES:
            if shape_id in shapes:
                raise ValueError('duplicate legacy Visio shape ID')
            shape = {'top_level': not active}
            shapes[shape_id] = shape
            active.append((level, shape))
        elif kind == 0x92 and len(chunk) >= 18:
            page_size = (struct.unpack_from('<d', chunk, 1)[0],
                         struct.unpack_from('<d', chunk, 10)[0])
        elif active:
            shape = active[-1][1]
            if kind == 0x0E:
                shape['text'] = _shape_text(chunk)
            elif kind == 0x9D:
                shape['ends'] = _endpoint_targets(chunk)
            elif kind == 0x85 and len(chunk) >= 27:
                shape['arrows'] = tuple(chunk[25:27])
            elif kind == 0x9B and shape['top_level'] and len(chunk) >= 65:
                values = [struct.unpack_from('<d', chunk, offset)[0] for offset in (1, 10, 19, 28, 37, 46, 55)]
                x, y, width, height, local_x, local_y, angle = values
                if (all(math.isfinite(n) for n in values) and width > 0 and height > 0
                        and abs(angle) < 1e-9 and chunk[63:65] == b'\0\0'):
                    shape['bounds'] = (x-local_x, y-local_y, x-local_x+width, y-local_y+height)

    def ref(shape_id):
        return f'page{page}:{shape_id}'

    incoming, outgoing, edges = {}, {}, []
    omitted = 0
    for shape in shapes.values():
        if 'ends' not in shape:
            continue
        begin, end = shape['ends']
        if begin is None and end is None:
            continue  # a 1-D drawing primitive may have neither endpoint glued to a shape
        if (begin not in shapes or end not in shapes or 'ends' in shapes[begin]
                or 'ends' in shapes[end]):
            omitted += 1
            continue
        start_arrow, end_arrow = shape.get('arrows', (0, 0))
        if start_arrow and end_arrow:
            omitted += 1
            continue
        source, target = (end, begin) if start_arrow else (begin, end)
        outgoing[source] = outgoing.get(source, 0) + 1
        incoming[target] = incoming.get(target, 0) + 1
        edges.append({'source': ref(source), 'target': ref(target), 'condition': shape.get('text', ''),
                      'direction_verified': 'vsd_formula'})

    nodes, bounds = [], {}
    for shape_id in sorted(incoming.keys() | outgoing.keys()):
        name = shapes[shape_id].get('text') or ref(shape_id)
        if outgoing.get(shape_id, 0) > 1 and name.startswith('判断'):
            kind = 'exclusiveGateway'
        elif name == '开始':
            kind = 'startEvent'
        elif name == '结束':
            kind = 'endEvent'
        else:
            kind = 'unknown'
        nodes.append({'id': ref(shape_id), 'name': name, 'type': kind, 'vsdx_shape_ref': ref(shape_id)})
        if 'bounds' in shapes[shape_id]:
            bounds[ref(shape_id)] = shapes[shape_id]['bounds']
    if placement is not None and page_size and bounds:
        placement[page] = (*page_size, bounds)
    return nodes, edges, omitted


def parse(drawing, deadline, placement=None):
    """Return verified graph edges from v11, with diagnostics for unsupported records."""
    if len(drawing) < 0x36 or drawing[0x1A] != 11:
        return {'status': 'unavailable', 'reason': 'unsupported legacy Visio version'}
    remaining = _MAX_EXPANDED_BYTES

    def unpack(pointer):
        nonlocal remaining
        _, start, length, fmt = pointer
        if start > len(drawing) or length > len(drawing) - start:
            raise ValueError('legacy Visio stream outside drawing')
        compressed = bool(fmt & 2)
        raw = drawing[start:start + length]
        data = _inflate(raw, remaining, deadline) if compressed else raw
        remaining -= len(data)
        if remaining < 0:
            raise ValueError('expanded Visio drawing exceeds limit')
        return data, 4 if compressed else 0

    nodes, edges, pages, omitted = [], [], 0, 0
    try:
        trailer, shift = unpack(_POINTER.unpack_from(drawing, 0x24))
        for pointer in _pointers(trailer, shift):
            if pointer[0] != 0x27:  # pages directory
                continue
            directory, shift = unpack(pointer)
            for page in _pointers(directory, shift):
                if page[0] != 0x15 or not page[3] & 1:  # ignore background pages
                    continue
                if pages == _MAX_PAGES or page[3] >> 4 not in (0x8, 0xC, 0xD):
                    raise ValueError('unsupported legacy Visio page layout')
                pages += 1
                data, _ = unpack(page)
                page_nodes, page_edges, missing = _page_graph(data, pages, deadline, placement)
                nodes.extend(page_nodes)
                edges.extend(page_edges)
                omitted += missing
    except TimeoutError:
        return {'status': 'unavailable', 'reason': 'legacy Visio parse timed out'}
    except (ValueError, struct.error):
        return {'status': 'failed', 'reason': 'unsupported or damaged legacy Visio structure'}
    if not edges:
        return {'status': 'unavailable', 'reason': 'no verifiable legacy Visio connections'}
    if placement is not None and pages != 1:
        placement.clear()
    warnings = [f'有 {omitted} 条连线的端点或方向无法确认，未列入流程。'] if omitted else []
    return {'status': 'parsed', 'nodes': nodes, 'edges': edges, 'warnings': warnings}


def preview_png(payload, deadline, max_bytes, geometry=None):
    """Rasterize the original Word metafile. Some Word packages name EMF files .wmf."""
    emf = len(payload) >= 88 and payload[:4] == b'\x01\x00\x00\x00' and payload[40:44] == b' EMF'
    wmf = payload.startswith((b'\xd7\xcd\xc6\x9a', b'\x01\x00\x09\x00', b'\x02\x00\x09\x00'))
    if not (emf or wmf):
        return None, {}

    def run(*args):
        remaining = deadline - time.monotonic()
        if remaining <= 0:
            raise TimeoutError
        subprocess.run(args, timeout=remaining, check=True, stdout=subprocess.DEVNULL,
                       stderr=subprocess.DEVNULL)

    with tempfile.TemporaryDirectory(prefix='visio-preview-') as directory:
        source = Path(directory, 'figure.emf' if emf else 'figure.wmf')
        image = Path(directory, 'preview.png')
        source.write_bytes(payload)
        try:
            regions = {}
            if emf:
                svg = Path(directory, 'preview.svg')
                run('emf2svg-conv', '-i', str(source), '-o', str(svg))
                if svg.stat().st_size > _MAX_EXPANDED_BYTES:
                    return None, {}
                run('rsvg-convert', '--keep-aspect-ratio', '--width=1800', '--height=1800',
                    '--output', str(image), str(svg))
                regions = visio_preview.regions(svg, geometry, deadline)
            else:
                run('wmf2gd', '--maxwidth=1800', '--maxheight=1800', '-o', str(image), str(source))
            if 0 < image.stat().st_size <= max_bytes:
                png = image.read_bytes()
                if png.startswith(b'\x89PNG\r\n\x1a\n'):
                    return png, regions
        except (OSError, TimeoutError, subprocess.SubprocessError):
            return None, {}
    return None, {}
