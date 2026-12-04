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

    def test_unsupported_drawing_and_damaged_stream(self):
        drawing = bytearray(64)
        self.assertEqual(legacy_visio.parse(drawing, time.monotonic() + 1)['status'], 'unavailable')
        drawing[26] = 11
        self.assertEqual(legacy_visio.parse(drawing, time.monotonic() + 1)['status'], 'failed')
