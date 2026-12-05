import struct
import time
import unittest

from docreader.parsers import legacy_visio


def chunk(kind, shape_id, level, data=b''):
    return struct.pack('<IIIIHB', kind, shape_id, 0, len(data), level, 0x50) + data


def label(text):
    return chunk(0x0E, 0, 4, bytes(8) + text.encode('utf-16-le'))


def glue_formula(cell, target, second=None):
    def ref(shape_id, axis):
        return struct.pack('<BII3B', 0x70, shape_id, 0, 7, axis, 0)

    formula = ref(target, 0) + ref(target if second is None else second, 1) + bytes(11)
    return struct.pack('<IBB', len(formula) + 6, 2, cell) + formula


def coordinates(*values):
    return b''.join(struct.pack('<Bd', 0, value) for value in values)


def rectangle(shape_id, left=0):
    transform = coordinates(left + .5, .5, 1, 1, .5, .5, 0) + b'\0\0'
    vertices = [(0, 0), (1, 0), (1, 1), (0, 1), (0, 0)]
    return (chunk(0x48, shape_id, 3) + chunk(0x9B, 0, 4, transform)
            + chunk(0x89, 0, 4, b'\0\0\0')
            + b''.join(chunk(0x8A if i == 0 else 0x8B, i, 4, coordinates(x, y))
                       for i, (x, y) in enumerate(vertices)))


class LegacyVisioTest(unittest.TestCase):
    def test_graph_uses_shape_ids_labels_and_arrow_direction(self):
        drawing = b''.join((
            chunk(0x48, 1, 3), label('审批'),
            chunk(0x48, 2, 3), label('审批'),
            chunk(0x48, 3, 3),
            chunk(0x9D, 0, 4, bytes(38) + glue_formula(0, 1) + glue_formula(2, 2)),
            chunk(0x85, 0, 4, bytes(25) + b'\x01\x00'),
            label('通\r\n过'),
            chunk(0x48, 4, 3),
            chunk(0x9D, 0, 4, bytes(38) + glue_formula(0, 1, 2) + glue_formula(2, 2)),
        ))
        nodes, edges, omitted = legacy_visio._page_graph(drawing, 2, time.monotonic() + 1)
        self.assertEqual([(n['id'], n['name']) for n in nodes], [('page2:1', '审批'), ('page2:2', '审批')])
        self.assertEqual([(e['source'], e['target'], e['condition']) for e in edges],
                         [('page2:2', 'page2:1', '通过')])
        self.assertEqual(omitted, 1)

    def test_one_missing_endpoint_uses_unique_rectangle_and_one_arrow(self):
        drawing = (rectangle(1) + rectangle(2, 3) + chunk(0x48, 3, 3)
                   + chunk(0x9D, 0, 4, bytes(38) + glue_formula(0, 2) + glue_formula(2, 1)))
        connector = chunk(0x48, 4, 3) + chunk(0x9D, 0, 4, coordinates(1, .7, 3, .5) + b'\0\0'
                                               + glue_formula(2, 2))
        for markers, extra, expected_count in [
            (b'\x00\x04', b'', 2),
            (b'\x00\x00', b'', 1),
            (b'\x04\x04', b'', 1),
            (b'\x00\x04', rectangle(5) + chunk(0x48, 6, 3)
             + chunk(0x9D, 0, 4, bytes(38) + glue_formula(0, 2) + glue_formula(2, 5)), 2),
        ]:
            with self.subTest(markers=markers, overlap=bool(extra)):
                line = chunk(0x85, 0, 4, bytes(25) + markers)
                _, edges, omitted = legacy_visio._page_graph(drawing + connector + line + extra,
                                                            1, time.monotonic() + 1)
                self.assertEqual(len(edges), expected_count)
                if markers == b'\x00\x04' and not extra:
                    self.assertEqual((edges[-1]['source'], edges[-1]['target']), ('page1:1', 'page1:2'))
                    self.assertEqual(omitted, 0)
                else:
                    self.assertEqual(omitted, 1)

    def test_unsupported_drawing_and_damaged_stream(self):
        drawing = bytearray(64)
        self.assertEqual(legacy_visio.parse(drawing, time.monotonic() + 1)['status'], 'unavailable')
        drawing[26] = 11
        self.assertEqual(legacy_visio.parse(drawing, time.monotonic() + 1)['status'], 'failed')

    def test_unsupported_outline_at_endpoint_is_not_a_rectangle(self):
        self.assertFalse(legacy_visio._rectangle_hit({'bounds': (0, 0, 1, 1), 'outline': None}, 1, .7))
