from contextlib import redirect_stdout
import json
import sys

from .parsers.excel import ExcelParser

PARSERS = {".xlsx": ExcelParser, ".xls": ExcelParser}
MAX_BYTES = 16 << 20


def main():
    extension, header = sys.argv[1:]
    if extension == "pdf-preview":
        from .parsers.pdf import preview
        sys.stdout.buffer.write(preview(sys.stdin.buffer.read((32 << 20) + 1), json.loads(header)))
        return
    if extension == "pdf-page":
        data = sys.stdin.buffer.read((32 << 20) + 1)
        if len(data) > 32 << 20:
            raise ValueError("PDF exceeds the upload limit")
        # Layout helpers may print diagnostics; stdout is the JSON transport.
        with redirect_stdout(sys.stderr):
            from .parsers.pdf import parse_page
            page = parse_page(data, int(header))
        sys.stdout.buffer.write(json.dumps(page, ensure_ascii=False).encode("utf-8"))
        return
    if extension in {"word", "word-table"}:
        from .word_cli import main as word_main

        word_main((extension, header))
        return
    payload = sys.stdin.buffer.read(MAX_BYTES + 1)
    if len(payload) > MAX_BYTES:
        raise ValueError("workbook exceeds the upload size limit")
    records = PARSERS[extension]().parse(payload, extension, int(header))
    sys.stdout.buffer.write(json.dumps(records, ensure_ascii=False).encode("utf-8"))


if __name__ == "__main__":
    try:
        main()
    except ImportError as exc:
        print(f"DocReader dependency unavailable: {exc}", file=sys.stderr)
        sys.exit(2)
    except Exception as exc:
        print(f"Invalid document: {exc}", file=sys.stderr)
        sys.exit(1)
