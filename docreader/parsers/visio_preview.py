"""Locate Visio shape IDs on the drawing's own EMF preview."""
from collections import Counter
import math
import re
import time
from xml.etree.ElementTree import ParseError

from defusedxml import ElementTree
from defusedxml.common import DefusedXmlException


_SVG = '{http://www.w3.org/2000/svg}'
_NUMBER = r'[+-]?(?:\d+(?:\.\d*)?|\.\d+)(?:[eE][+-]?\d+)?'
_TRANSFORM = re.compile(r'(translate|matrix)\(([^()]*)\)')
_PATH = re.compile(r'([MLCZ])([^MLCZ]*)')
_PIXELS_PER_INCH = 96
_TOLERANCE = 5  # converter-space pixels, before the PNG resize


def _numbers(value):
    fields = re.split(r'[\s,]+', value.strip()) if value.strip() else []
    if not all(re.fullmatch(_NUMBER, field) for field in fields):
        raise ValueError('unknown vector coordinate format')
    result = tuple(map(float, fields))
    if not all(math.isfinite(n) for n in result):
        raise ValueError('invalid vector coordinate')
    return result


def _transform(value):
    if not value:
        return 1, 1, 0, 0
    match = _TRANSFORM.fullmatch(value)
    if match is None:
        raise ValueError('unknown preview transform')
    numbers = _numbers(match[2])
    if match[1] == 'translate' and len(numbers) in (1, 2):
        return 1, 1, numbers[0], numbers[1] if len(numbers) == 2 else 0
    if match[1] == 'matrix' and len(numbers) == 6:
        a, b, c, d, e, f = numbers
        if b == c == 0 and a > 0 and d > 0:
            return a, d, e, f
    raise ValueError('unsupported preview transform')


def _outline(path, placement):
    # emf2svg emits a closed path for filled shapes. Retain bounds in the SVG canvas,
    # including its crop transform. The path is inspected locally and never served.
    if not path.startswith('M') or not path.rstrip().endswith('Z'):
        return None
    points = []
    for command, values in _PATH.findall(path):
        coordinates = _numbers(values)
        if len(coordinates) != {'M': 2, 'L': 2, 'C': 6, 'Z': 0}[command]:
            return None
        points.extend(zip(coordinates[::2], coordinates[1::2]))
    if not points:
        return None
    sx, sy, tx, ty = placement
    x = [a*sx+tx for a, _ in points]
    y = [b*sy+ty for _, b in points]
    return min(x), min(y), max(x), max(y)


def _polyline(path, placement):
    if not path.startswith('M') or re.search(r'[^ML0-9eE+.,\s-]', path):
        return ()
    points = _PATH.findall(path)
    if not 2 <= len(points) <= 64 or any(command != 'L' for command, _ in points[1:]):
        return ()
    sx, sy, tx, ty = placement
    return tuple((x*sx+tx, y*sy+ty) for _, values in points for x, y in [_numbers(values)])


def _routes(lines, connectors, project, width, height, deadline):
    candidates = {}
    for edge_id, (begin, end) in connectors.items():
        if time.monotonic() >= deadline:
            return {}
        start, stop = project(begin), project(end)
        if not all(math.isfinite(n) for point in (start, stop) for n in point):
            continue
        matches = set()
        for points in lines:
            for route in (points, points[::-1]):
                if math.dist(start, route[0]) <= 10 and math.dist(stop, route[-1]) <= 14:
                    matches.add(route)
        if len(matches) == 1:
            route = matches.pop()
            if all(0 <= x <= width and 0 <= y <= height for x, y in route):
                candidates[edge_id] = route
    owners = Counter(min(route, route[::-1]) for route in candidates.values())
    return {edge_id: [[round(x/width, 6), round(y/height, 6)] for x, y in route]
            for edge_id, route in candidates.items() if owners[min(route, route[::-1])] == 1}


def overlays(svg, geometry, deadline):
    """Match source shape bounds and connector endpoints to unique original preview paths."""
    if not geometry:
        return {}, {}
    try:
        root = ElementTree.parse(svg).getroot()
        if root.tag != _SVG + 'svg' or 'viewBox' in root.attrib:
            return {}, {}
        width, height = float(root.attrib['width']), float(root.attrib['height'])
        page_width, page_height, shapes, connectors = geometry
        if not all(math.isfinite(n) and n > 0 for n in (width, height, page_width, page_height)):
            return {}, {}
        # A differently cropped or scaled preview cannot safely share the page coordinate system.
        if (abs(width - page_width*_PIXELS_PER_INCH) > max(10, width * .015)
                or abs(height - page_height*_PIXELS_PER_INCH) > max(10, height * .015)):
            return {}, {}
        if len(root) != 1 or root[0].tag != _SVG + 'g':
            return {}, {}
        scale_x, scale_y, tx, ty = _transform(root[0].get('transform'))
        if scale_x != 1 or scale_y != 1:
            return {}, {}
        outlines = set()
        lines = set()
        stack = [(root, (1, 1, 0, 0))]
        while stack:
            if time.monotonic() >= deadline or len(outlines) + len(lines) > 3000:
                return {}, {}
            element, (sx, sy, dx, dy) = stack.pop()
            try:
                a, d, e, f = _transform(element.get('transform'))
                placement = sx*a, sy*d, dx+sx*e, dy+sy*f
                if element.tag == _SVG + 'path' and element.get('fill') not in (None, 'none', '#000000'):
                    bounds = _outline(element.get('d', ''), placement)
                    if bounds:
                        outlines.add(bounds)
                if element.tag == _SVG + 'path' and element.get('fill') == 'none' and element.get('stroke'):
                    points = _polyline(element.get('d', ''), placement)
                    if points:
                        lines.add(points)
            except ValueError:
                continue
            stack.extend((child, placement) for child in element)

        candidates = {}
        for node_id, (left, bottom, right, top) in shapes.items():
            if time.monotonic() >= deadline:
                return {}, {}
            projected = (left*_PIXELS_PER_INCH+tx, (page_height-top)*_PIXELS_PER_INCH+ty,
                         right*_PIXELS_PER_INCH+tx, (page_height-bottom)*_PIXELS_PER_INCH+ty)
            matches = [box for box in outlines if all(abs(a-b) <= _TOLERANCE for a, b in zip(box, projected))]
            if len(matches) == 1:
                l, t, r, b = matches[0]
                if 0 <= l < r <= width and 0 <= t < b <= height:
                    candidates[node_id] = matches[0]
        owners = Counter(candidates.values())
        confirmed = {node_id: box for node_id, box in candidates.items() if owners[box] == 1}
        if len(confirmed) < min(3, len(shapes)):
            return {}, {}
        def project(point):
            x, y = point
            return x*_PIXELS_PER_INCH+tx, (page_height-y)*_PIXELS_PER_INCH+ty

        regions = {node_id: [round(value / (width if i % 2 == 0 else height), 6)
                             for i, value in enumerate(box)] for node_id, box in confirmed.items()}
        return regions, _routes(lines, connectors, project, width, height, deadline)
    except (DefusedXmlException, ParseError, KeyError, OSError, ValueError):
        return {}, {}
