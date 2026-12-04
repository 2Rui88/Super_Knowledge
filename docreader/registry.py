"""Parser registry: which format each parser reads, the protocol it speaks, and whether its
dependencies are installed. `/engines` reports it, so a missing dependency shows up at startup
instead of at the first upload.

Parser modules import optional dependencies, so nothing here imports a parser: a missing
dependency never keeps the registry itself from loading.
"""
import importlib

from . import protocols


class Engine:
    def __init__(self, name, fmt, protocol, modules):
        self.name = name
        self.format = fmt  # file extension including the dot
        self.protocol = protocol
        self.modules = modules  # top-level modules the parser needs

    def availability(self):
        """(available, reason). The reason names what to install or what failed to import."""
        for module in self.modules:
            try:
                importlib.import_module(module)
            except ImportError as exc:
                return False, f"{module} is not installed: {exc}"
            except Exception as exc:  # a module that raises on import is as unusable as a missing one
                return False, f"{module} failed to import: {exc}"
        return True, ""

    def describe(self):
        available, reason = self.availability()
        return {"name": self.name, "format": self.format, "protocol": self.protocol,
                "available": available, "reason": "" if available else reason}


PDF = Engine("pdf", ".pdf", protocols.PDF_PAGES, ("pymupdf",))
WORD = Engine("word", ".docx", protocols.WORD_UNITS, ("docx", "defusedxml", "olefile"))
XLSX = Engine("xlsx", ".xlsx", protocols.EXCEL_RECORDS, ("openpyxl",))
XLS = Engine("xls", ".xls", protocols.EXCEL_RECORDS, ("xlrd",))
ENGINES = (PDF, WORD, XLSX, XLS)


def engine_for(fmt):
    for engine in ENGINES:
        if engine.format == fmt:
            return engine
    return None


def list_engines():
    return [engine.describe() for engine in ENGINES]
