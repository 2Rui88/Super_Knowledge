"""Resident HTTP front end of the docreader. Start with `python -m docreader.server`."""
import sys

from servicekit import Admission, Handler, Route, ServiceServer, serve

from .api import MAX_PDF_BYTES, MAX_WORD_BYTES, DocReader
from .config import Settings

HANDLE = r"[0-9a-f]{64}"
NUMBER = r"[1-9][0-9]{0,6}"

ROUTES = (
    Route("POST", r"^/documents$", "open_document", queued=True),
    Route("GET", rf"^/documents/({HANDLE})/pages/({NUMBER})$", "page", queued=True),
    Route("POST", rf"^/documents/({HANDLE})/preview$", "preview", queued=True),
    Route("DELETE", rf"^/documents/({HANDLE})$", "release"),
    Route("POST", r"^/word/parse$", "word", queued=True),
    Route("POST", rf"^/word/tables/({NUMBER})$", "word_table", queued=True),
    Route("POST", r"^/excel/parse$", "excel", queued=True),
    Route("GET", r"^/engines$", "engines"),
    Route("GET", r"^/info$", "info"),
    Route("GET", r"^/healthz$", "health", public=True),
)


class DocReaderHandler(Handler):
    service = "docreader"
    routes = ROUTES
    max_request_bytes = max(MAX_PDF_BYTES, MAX_WORD_BYTES) + (1 << 20)

    def run(self, action, match, params, body):
        reader = self.server.reader
        if action == "open_document":
            return self.send_json(reader.open_document(body))
        if action == "page":
            return self.send_json(reader.read_page(match[1], match[2]))
        if action == "preview":
            return self.send_bytes("image/jpeg", reader.preview(match[1], self.json_body(body)))
        if action == "release":
            reader.release(match[1])
            return self.send_bytes(None, b"", 204)
        if action == "word":
            return self.send_json(reader.parse_word(body, self.param(params, "budget", "800")))
        if action == "word_table":
            return self.send_json(reader.word_table(body, match[1]))
        if action == "excel":
            return self.send_json(reader.parse_excel(body, self.param(params, "format"),
                                                      self.param(params, "header_row", "1")))
        if action == "engines":
            return self.send_json(reader.engines())
        if action == "info":
            return self.send_json(reader.info())
        return self.send_json({"status": "ok"})


def main():
    settings = Settings()
    server = ServiceServer((settings.host, settings.port), DocReaderHandler, settings.token,
                           Admission(settings.workers, settings.queue, settings.queue_wait))
    server.reader = DocReader(settings)
    serve("docreader", server)
    server.reader.close()
    return 0


if __name__ == "__main__":
    sys.exit(main())
