from io import BytesIO
import time
import unittest

from docreader.parsers.visio_preview import regions


class VisioPreviewTests(unittest.TestCase):
    def test_original_outlines_preserve_crop_and_leave_ambiguous_shapes_unmarked(self):
        rectangles = [(96, 192), (288, 192), (480, 192), (672, 192), (672, 194)]
        paths = ''.join(
            f'<path fill="#FFFFFF" d="M{x} {y} L{x+96} {y} L{x+96} {y+96} L{x} {y+96} Z"/>'
            for x, y in rectangles
        )
        svg = BytesIO(
            (f'<svg xmlns="http://www.w3.org/2000/svg" width="954" height="960">'
             f'<g transform="translate(-6 0)">{paths}</g></svg>').encode()
        )
        shapes = {f'page1:{x}': (x, 7, x+1, 8) for x in (1, 3, 5, 7)}

        result = regions(svg, (10, 10, shapes), time.monotonic() + 1)

        self.assertEqual(set(result), {'page1:1', 'page1:3', 'page1:5'})
        self.assertEqual(result['page1:1'], [round(90 / 954, 6), .2, round(186 / 954, 6), .3])
