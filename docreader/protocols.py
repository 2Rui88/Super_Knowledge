"""Protocol versions of every payload the docreader produces.

The Go side checks a payload's version before reading it, so a docreader and an app image
that were built from different sources fail loudly instead of misreading each other.
This module must stay free of parser imports: it is read before any dependency is loaded.
"""

SERVICE = "docreader-v1"  # shape of the HTTP API itself
PDF_PAGES = "pdf-pages-v1"  # GET /documents/{handle}/pages/{n}
WORD_UNITS = "word-units-v1"  # POST /word/parse
WORD_TABLE = "word-table-v1"  # POST /word/tables/{id}
EXCEL_RECORDS = "excel-records-v1"  # POST /excel/parse
