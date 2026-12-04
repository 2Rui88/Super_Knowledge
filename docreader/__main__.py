"""One-shot command line, used when the Go side has no docreader service to call.

Reads a file from stdin and writes exactly what the HTTP service would return. The exit code
tells the caller what went wrong: 1 invalid input or document, 2 dependency unavailable,
4 internal error. Diagnostics go to stderr; stdout carries only the result.
"""
from contextlib import redirect_stdout
import json
import sys

from servicekit import ServiceError

from .api import MAX_PDF_BYTES, MAX_WORD_BYTES, MAX_WORKBOOK_BYTES, DocReader

EXIT_INVALID = 1
EXIT_UNAVAILABLE = 2
EXIT_FAILED = 4

MAX_INPUT = max(MAX_PDF_BYTES, MAX_WORD_BYTES, MAX_WORKBOOK_BYTES)
USAGE = ("docreader <pdf-page PAGE | pdf-preview LOCATION | word BUDGET | word-table TABLE | "
         "xlsx HEADER_ROW | xls HEADER_ROW | engines | info>")


def main(argv):
    """Returns the result as bytes for stdout."""
    if not argv:
        raise ServiceError(USAGE)
    reader = DocReader()
    mode, args = argv[0], argv[1:]
    try:
        # Parser libraries may print diagnostics; stdout is the result channel, so send them to stderr.
        with redirect_stdout(sys.stderr):
            if mode in ("engines", "info"):
                return _json(reader.engines() if mode == "engines" else reader.info())
            data = sys.stdin.buffer.read(MAX_INPUT + 1)
            if len(data) > MAX_INPUT:
                raise ServiceError("input exceeds the size limit", 413, "too_large")
            if mode == "pdf-page":
                return _json(reader.read_page_once(data, _arg(args, "page")))
            if mode == "pdf-preview":
                return reader.preview_once(data, _json_value(_arg(args, "location")))
            if mode == "word":
                return _json(reader.parse_word(data, _arg(args, "budget")))
            if mode == "word-table":
                return _json(reader.word_table(data, _arg(args, "table")))
            if mode in ("xlsx", "xls"):
                return _json(reader.parse_excel(data, "." + mode, _arg(args, "header row")))
            raise ServiceError(USAGE)
    finally:
        reader.close()


def _arg(args, label):
    if not args:
        raise ServiceError(f"{label} is required")
    return args[0]


def _json(value):
    return json.dumps(value, ensure_ascii=False).encode("utf-8")


def _json_value(text):
    try:
        return json.loads(text)
    except ValueError as exc:
        raise ServiceError(f"invalid JSON argument: {exc}") from exc


if __name__ == "__main__":
    try:
        output = main(sys.argv[1:])
    except ServiceError as exc:
        print(f"{exc.code}: {exc}", file=sys.stderr)
        code = EXIT_UNAVAILABLE if exc.code == "dependency_unavailable" else EXIT_INVALID
    except Exception as exc:  # an unexpected failure is reported, never dumped onto stdout
        print(f"internal_error: {exc!r}", file=sys.stderr)
        code = EXIT_FAILED
    else:
        sys.stdout.buffer.write(output)
        sys.stdout.buffer.flush()
        code = 0
    sys.exit(code)
