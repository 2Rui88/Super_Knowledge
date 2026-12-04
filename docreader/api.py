"""Request logic of the docreader.

The HTTP service and the one-shot command line both call these functions, so the two ways of
running cannot drift apart. Every failure is a DocReaderError that says how to report it and
whether the caller should try the same request again.
"""
import hashlib
import os
import threading

from servicekit import ServiceError

from . import protocols, registry
from .config import Settings
from .documents import DocumentCache
from .parsers.excel import ExcelParser

MAX_PDF_BYTES = 32 << 20
MAX_WORD_BYTES = 32 << 20
MAX_WORKBOOK_BYTES = 16 << 20
OLE = bytes.fromhex("D0 CF 11 E0 A1 B1 1A E1")  # legacy .doc and other Office 97 containers

# PyMuPDF is not verified to be thread safe, so one thread uses it at a time.
PDF_LOCK = threading.RLock()


def _invalid(message):
    return ServiceError(message, 422, "invalid_document")


def _unavailable(message):
    return ServiceError(message, 503, "dependency_unavailable", retryable=True)


def _attempt(action):
    """Run a parser call and translate whatever it raises into a DocReaderError."""
    try:
        return action()
    except ServiceError:
        raise
    except ImportError as exc:
        raise _unavailable(f"parser dependency unavailable: {exc}") from exc
    except Exception as exc:  # every parser signals a bad file with its own exception type
        raise _invalid(str(exc)) from exc


def _positive_int(value, label):
    try:
        number = int(value)
    except (TypeError, ValueError):
        number = 0
    if number < 1:
        raise ServiceError(f"{label} must be a positive integer")
    return number


class DocReader:
    def __init__(self, settings=None):
        self.settings = settings or Settings()
        self.cache = DocumentCache(self.settings.cache_bytes, self.settings.cache_ttl)

    def close(self):
        with PDF_LOCK:
            self.cache.clear()

    # PDF is read through a handle: upload and open once, then read page by page.

    def open_document(self, content):
        """Open a PDF and cache it. Returns the handle and the page count."""
        self._check_size(content, MAX_PDF_BYTES, "PDF")
        if not content.startswith(b"%PDF-"):
            raise _invalid("not a PDF file")
        if len(content) > self.cache.max_bytes:
            # It would be evicted as soon as it was stored, and every page read would fail.
            raise _invalid("the PDF is larger than this instance's document cache")
        with PDF_LOCK:
            doc = self._open_pdf(content)
            try:
                handle = hashlib.sha256(content).hexdigest()
                pages = len(doc)
                self.cache.put(handle, content, doc, pages)
                return {"handle": handle, "pages": pages, "version": protocols.PDF_PAGES}
            except Exception:
                doc.close()
                raise

    def read_page(self, handle, page):
        with PDF_LOCK:
            entry = self._cached(handle)
            return _attempt(lambda: self._pdf().page_payload(entry["doc"], _positive_int(page, "page")))

    def read_page_once(self, content, page):
        """Page of a PDF that is not cached; the command line uses this."""
        self._check_pdf(content)
        with PDF_LOCK:
            doc = self._open_pdf(content)
            try:
                return _attempt(lambda: self._pdf().page_payload(doc, _positive_int(page, "page")))
            finally:
                doc.close()

    def preview(self, handle, location):
        with PDF_LOCK:
            entry = self._cached(handle)
            return self._render(entry["content"], location)

    def preview_once(self, content, location):
        self._check_pdf(content)
        with PDF_LOCK:
            return self._render(content, location)

    def release(self, handle):
        """Drop a cached PDF. Releasing a handle that is gone already is not an error."""
        with PDF_LOCK:
            self.cache.pop(handle)

    # Word and Excel are one request per document.

    def parse_word(self, content, budget):
        self._check_docx(content)

        def parse():
            word = self._word()
            doc = word.open_docx(content)
            result = word.build_units(doc, _positive_int(budget, "budget"))
            word.enrich_legacy_visio(doc, result, self.settings.legacy_visio_timeout,
                                     self.settings.legacy_visio_bytes)
            return result

        return _attempt(parse)

    def word_table(self, content, table_id):
        self._check_docx(content)
        table_id = _positive_int(table_id, "table id")
        result = _attempt(lambda: self._word().table_structure(self._word().open_docx(content), table_id))
        result["version"] = protocols.WORD_TABLE
        return result

    def parse_excel(self, content, fmt, header_row):
        engine = registry.engine_for(self._extension(fmt))
        if engine is None:
            raise ServiceError(f"unsupported workbook format {fmt!r}")
        self._check_size(content, MAX_WORKBOOK_BYTES, "workbook")
        self._require(engine)
        header_row = _positive_int(header_row, "header row")
        records = _attempt(lambda: ExcelParser().parse(content, engine.format, header_row))
        return {"version": protocols.EXCEL_RECORDS, "records": records}

    # What this instance can do.

    def engines(self):
        return {"engines": registry.list_engines()}

    def info(self):
        return {"service": protocols.SERVICE, "version": os.getenv("DOCREADER_VERSION", ""),
                "engines": {engine.name: engine.protocol for engine in registry.ENGINES}}

    def _cached(self, handle):
        entry = self.cache.get(handle)
        if entry is None:
            raise ServiceError("unknown document; upload it again", 404, "unknown_document")
        return entry

    def _check_pdf(self, content):
        self._check_size(content, MAX_PDF_BYTES, "PDF")
        if not content.startswith(b"%PDF-"):
            raise _invalid("not a PDF file")

    def _open_pdf(self, content):
        return _attempt(lambda: self._pdf().open_pdf(content))

    def _render(self, content, location):
        if not isinstance(location, dict) or "page" not in location:
            raise ServiceError("location must be an object with a page and a box")
        box = location.get("box", [0, 0, 0, 0])
        if not isinstance(box, list) or len(box) != 4 or not all(isinstance(v, (int, float)) for v in box):
            raise ServiceError("box must be four numbers")
        page = _positive_int(location["page"], "page")
        return _attempt(lambda: self._pdf().render_preview(content, {"page": page, "box": box}))

    def _check_docx(self, content):
        self._check_size(content, MAX_WORD_BYTES, "Word document")
        self._require(registry.WORD)
        if content.startswith(OLE):
            raise ServiceError("a legacy .doc file must be converted to .docx before parsing",
                                 422, "conversion_required")

    def _check_size(self, content, limit, label):
        if not content:
            raise _invalid(f"empty {label}")
        if len(content) > limit:
            raise ServiceError(f"{label} exceeds the {limit >> 20} MiB limit", 413, "too_large")

    def _require(self, engine):
        available, reason = engine.availability()
        if not available:
            raise _unavailable(f"{engine.name} parser unavailable: {reason}")

    @staticmethod
    def _extension(fmt):
        """A format given with or without the leading dot."""
        if not isinstance(fmt, str) or not fmt.strip("."):
            return ""
        return fmt if fmt.startswith(".") else "." + fmt

    @staticmethod
    def _pdf():
        from .parsers import pdf
        return pdf

    @staticmethod
    def _word():
        from .parsers import word
        return word
