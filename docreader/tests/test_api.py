import io
import unittest
import zipfile
from unittest.mock import patch

from docx import Document
from openpyxl import Workbook
import pymupdf

from docreader import protocols
from docreader.api import DocReader, ServiceError
from docreader.config import Settings
from docreader.registry import engine_for, list_engines

OLE_HEADER = bytes.fromhex("D0 CF 11 E0 A1 B1 1A E1")


def make_pdf(pages=2):
    document = pymupdf.open()
    for number in range(1, pages + 1):
        document.new_page().insert_text((72, 72), "Hello page %d" % number, fontsize=12)
    data = document.tobytes()
    document.close()
    return data


def make_docx():
    document = Document()
    document.add_heading("Report", 0)
    document.add_heading("Sales", 1)
    document.add_paragraph("First paragraph.")
    table = document.add_table(rows=3, cols=2)
    for row, values in enumerate([["Region", "Sales"], ["East", "100"], ["West", "200"]]):
        for column, value in enumerate(values):
            table.cell(row, column).text = value
    output = io.BytesIO()
    document.save(output)
    return output.getvalue()


def make_xlsx():
    workbook = Workbook()
    sheet = workbook.active
    sheet.title = "July"
    sheet.append(["Order", "Amount"])
    sheet.append(["O001", "120"])
    output = io.BytesIO()
    workbook.save(output)
    return output.getvalue()


class DocReaderTest(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        cls.reader = DocReader(Settings(env={}))
        cls.pdf = make_pdf()
        cls.docx = make_docx()
        cls.xlsx = make_xlsx()

    def code(self, action, code):
        with self.assertRaises(ServiceError) as caught:
            action()
        self.assertEqual(caught.exception.code, code)
        return caught.exception

    # PDF

    def test_open_then_read_each_page(self):
        opened = self.reader.open_document(self.pdf)
        self.assertEqual(opened["pages"], 2)
        page = self.reader.read_page(opened["handle"], 2)
        self.assertEqual(page["version"], protocols.PDF_PAGES)
        self.assertEqual(page["pages"], 2)
        self.assertEqual(page["blocks"][0]["text"], "Hello page 2")
        self.assertEqual(page["assets"], [])

    def test_the_same_bytes_share_one_handle(self):
        first = self.reader.open_document(self.pdf)
        second = self.reader.open_document(self.pdf)
        self.assertEqual(first["handle"], second["handle"])

    def test_page_out_of_range_is_invalid(self):
        handle = self.reader.open_document(self.pdf)["handle"]
        error = self.code(lambda: self.reader.read_page(handle, 3), "invalid_document")
        self.assertFalse(error.retryable)

    def test_unknown_handle_is_not_found(self):
        error = self.code(lambda: self.reader.read_page("0" * 64, 1), "unknown_document")
        self.assertEqual(error.status, 404)

    def test_a_file_that_is_not_a_pdf_is_rejected_before_parsing(self):
        self.code(lambda: self.reader.open_document(b"plain text"), "invalid_document")
        self.code(lambda: self.reader.open_document(b"%PDF-1.7 broken"), "invalid_document")

    def test_empty_and_oversized_files(self):
        self.code(lambda: self.reader.open_document(b""), "invalid_document")
        self.code(lambda: self.reader.open_document(b"%PDF-" + b"x" * (32 << 20)), "too_large")

    def test_a_pdf_larger_than_the_cache_is_refused_at_open(self):
        reader = DocReader(Settings(env={"DOCREADER_CACHE_MB": "0"}))
        self.code(lambda: reader.open_document(self.pdf), "invalid_document")

    def test_preview_leaves_the_cached_document_untouched(self):
        handle = self.reader.open_document(self.pdf)["handle"]
        before = self.reader.read_page(handle, 1)
        image = self.reader.preview(handle, {"page": 1, "kind": "text", "box": [60, 50, 150, 80]})
        self.assertTrue(image.startswith(b"\xff\xd8"))
        self.assertEqual(self.reader.read_page(handle, 1), before)

    def test_preview_validates_its_location(self):
        handle = self.reader.open_document(self.pdf)["handle"]
        self.code(lambda: self.reader.preview(handle, {"page": 0}), "invalid_request")
        self.code(lambda: self.reader.preview(handle, {"page": 1, "box": [1, 2, 3]}), "invalid_request")

    def test_release_drops_the_handle(self):
        handle = self.reader.open_document(self.pdf)["handle"]
        self.reader.release(handle)
        self.code(lambda: self.reader.read_page(handle, 1), "unknown_document")
        self.reader.release(handle)  # releasing twice is harmless

    def test_one_shot_reads_match_the_cached_ones(self):
        handle = self.reader.open_document(self.pdf)["handle"]
        self.assertEqual(self.reader.read_page_once(self.pdf, 2), self.reader.read_page(handle, 2))

    # Word

    def test_parse_word(self):
        parsed = self.reader.parse_word(self.docx, 800)
        self.assertEqual(parsed["version"], protocols.WORD_UNITS)
        self.assertEqual(parsed["title"], "Report")
        self.assertTrue(any(unit["type"].startswith("table") for unit in parsed["units"]))

    def test_legacy_doc_asks_for_conversion(self):
        error = self.code(lambda: self.reader.parse_word(OLE_HEADER + b"rest", 800), "conversion_required")
        self.assertEqual(error.status, 422)

    def test_parse_word_rejects_other_files(self):
        self.code(lambda: self.reader.parse_word(b"not a docx", 800), "invalid_document")
        self.code(lambda: self.reader.parse_word(self.docx, "0"), "invalid_request")

    def test_word_table(self):
        table = self.reader.word_table(self.docx, 1)
        self.assertEqual(table["version"], protocols.WORD_TABLE)
        self.assertEqual(table["headers"], ["Region", "Sales"])
        self.code(lambda: self.reader.word_table(self.docx, 9), "invalid_document")

    def test_a_zip_without_a_word_part_is_invalid(self):
        package = io.BytesIO()
        with zipfile.ZipFile(package, "w") as archive:
            archive.writestr("unrelated.txt", "x")
        self.code(lambda: self.reader.parse_word(package.getvalue(), 800), "invalid_document")

    # Excel

    def test_parse_excel_accepts_the_format_with_or_without_its_dot(self):
        for fmt in ("xlsx", ".xlsx"):
            parsed = self.reader.parse_excel(self.xlsx, fmt, 1)
            self.assertEqual(parsed["version"], protocols.EXCEL_RECORDS)
            self.assertEqual(parsed["records"][0]["sheet"], "July")
            self.assertEqual(parsed["records"][0]["text"], "Order: O001, Amount: 120")

    def test_parse_excel_rejects_unknown_formats_and_sizes(self):
        self.code(lambda: self.reader.parse_excel(self.xlsx, "doc", 1), "invalid_request")
        self.code(lambda: self.reader.parse_excel(self.xlsx, "xlsx", 0), "invalid_request")
        self.code(lambda: self.reader.parse_excel(b"", "xlsx", 1), "invalid_document")
        self.code(lambda: self.reader.parse_excel(b"x" * ((16 << 20) + 1), "xlsx", 1), "too_large")

    # Registry

    def test_every_registered_engine_reports_itself(self):
        engines = {engine["format"]: engine for engine in list_engines()}
        self.assertEqual(set(engines), {".pdf", ".docx", ".xlsx", ".xls"})
        self.assertTrue(all(engine["available"] for engine in engines.values()))
        self.assertEqual(engine_for(".pdf").protocol, protocols.PDF_PAGES)
        self.assertIsNone(engine_for(".docx.doc"))

    def test_missing_dependency_names_what_to_install(self):
        engine = engine_for(".xlsx")
        with patch.object(engine, "modules", ("no_such_module_for_docreader_tests",)):
            available, reason = engine.availability()
            described = engine.describe()
        self.assertFalse(available)
        self.assertIn("no_such_module_for_docreader_tests", reason)
        self.assertEqual(described["available"], False)
        self.assertEqual(described["reason"], reason)

    def test_info_names_the_service_and_its_protocols(self):
        info = self.reader.info()
        self.assertEqual(info["service"], protocols.SERVICE)
        self.assertEqual(info["engines"]["word"], protocols.WORD_UNITS)


if __name__ == "__main__":
    unittest.main()
