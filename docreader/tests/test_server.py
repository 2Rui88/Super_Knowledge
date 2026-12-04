import http.client
import json
import threading
import unittest
from urllib.error import HTTPError
from urllib.request import Request, urlopen

from servicekit import Admission, ServiceServer

from docreader.api import DocReader
from docreader.config import Settings
from docreader.server import DocReaderHandler
from docreader.tests.test_api import OLE_HEADER, make_docx, make_pdf

TOKEN = "t0k3n"


class DocReaderServerTest(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        cls.pdf = make_pdf()
        cls.docx = make_docx()

    def setUp(self):
        settings = Settings(env={"DOCREADER_AUTH_TOKEN": TOKEN, "DOCREADER_WORKERS": "1",
                                 "DOCREADER_QUEUE": "0", "DOCREADER_QUEUE_WAIT": "60"})
        self.server = ServiceServer(("127.0.0.1", 0), DocReaderHandler, settings.token,
                                    Admission(settings.workers, settings.queue, settings.queue_wait))
        self.server.reader = DocReader(settings)
        threading.Thread(target=self.server.serve_forever, daemon=True).start()
        self.base = "http://127.0.0.1:%d" % self.server.server_address[1]

    def tearDown(self):
        self.server.shutdown()
        self.server.server_close()
        self.server.reader.close()

    def call(self, method, path, body=None, auth=True, headers=None):
        request = Request(self.base + path, data=body, method=method,
                          headers={"Authorization": "Bearer " + TOKEN} if auth else {})
        for name, value in (headers or {}).items():
            request.add_header(name, value)
        try:
            with urlopen(request, timeout=10) as response:
                return response.status, response.read()
        except HTTPError as error:
            return error.code, error.read()

    def test_health_is_public_and_info_needs_the_token(self):
        self.assertEqual(self.call("GET", "/healthz", auth=False), (200, b'{"status": "ok"}'))
        status, body = self.call("GET", "/info", auth=False)
        self.assertEqual(status, 401)
        self.assertEqual(json.loads(body)["error"]["code"], "unauthorized")
        self.assertEqual(json.loads(self.call("GET", "/info")[1])["service"], "docreader-v1")

    def test_document_lifecycle(self):
        status, body = self.call("POST", "/documents", self.pdf)
        self.assertEqual(status, 200)
        opened = json.loads(body)
        self.assertEqual(opened["pages"], 2)
        handle = opened["handle"]

        # A GET has no body and no Content-Length; it must not be mistaken for a bad request.
        status, body = self.call("GET", "/documents/%s/pages/2" % handle)
        self.assertEqual(status, 200)
        self.assertEqual(json.loads(body)["blocks"][0]["text"], "Hello page 2")

        status, image = self.call("POST", "/documents/%s/preview" % handle,
                                  json.dumps({"page": 2, "kind": "text", "box": [60, 50, 150, 80]}).encode())
        self.assertEqual((status, image[:2]), (200, b"\xff\xd8"))

        self.assertEqual(self.call("DELETE", "/documents/%s" % handle), (204, b""))
        status, body = self.call("GET", "/documents/%s/pages/1" % handle)
        self.assertEqual(status, 404)
        self.assertEqual(json.loads(body)["error"]["code"], "unknown_document")

    def test_word_and_excel_routes(self):
        status, body = self.call("POST", "/word/parse?budget=800", self.docx)
        self.assertEqual(status, 200)
        self.assertEqual(json.loads(body)["version"], "word-units-v1")
        status, body = self.call("POST", "/word/tables/1", self.docx)
        self.assertEqual(json.loads(body)["version"], "word-table-v1")
        status, body = self.call("POST", "/word/parse", OLE_HEADER + b"doc")
        self.assertEqual((status, json.loads(body)["error"]["code"]), (422, "conversion_required"))
        status, body = self.call("POST", "/excel/parse?format=doc", b"x")
        self.assertEqual(status, 400)

    def test_busy_when_every_worker_is_taken(self):
        self.server.admission.acquire()
        try:
            status, body = self.call("POST", "/word/parse", self.docx)
        finally:
            self.server.admission.release()
        error = json.loads(body)["error"]
        self.assertEqual((status, error["code"], error["retryable"]), (503, "busy", True))

    def test_body_over_the_limit_is_refused(self):
        limit = DocReaderHandler.max_request_bytes
        DocReaderHandler.max_request_bytes = 4
        try:
            status, body = self.call("POST", "/word/parse", b"12345678")
        finally:
            DocReaderHandler.max_request_bytes = limit
        self.assertEqual((status, json.loads(body)["error"]["code"]), (413, "too_large"))

    def test_engines(self):
        engines = json.loads(self.call("GET", "/engines")[1])["engines"]
        self.assertEqual({engine["format"] for engine in engines}, {".pdf", ".docx", ".xlsx", ".xls"})

    def test_protocol_errors_do_not_break_the_connection(self):
        connection = http.client.HTTPConnection("127.0.0.1", self.server.server_address[1], timeout=10)
        try:
            # PATCH has no handler: the base class answers 501, which used to crash on an overridden method.
            connection.request("PATCH", "/healthz")
            self.assertEqual(connection.getresponse().status, 501)
            connection.close()
            connection = http.client.HTTPConnection("127.0.0.1", self.server.server_address[1], timeout=10)
            connection.request("GET", "/healthz")
            response = connection.getresponse()
            self.assertEqual((response.status, response.read()), (200, b'{"status": "ok"}'))
        finally:
            connection.close()


if __name__ == "__main__":
    unittest.main()
