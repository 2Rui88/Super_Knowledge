import json
import shutil
import tempfile
import threading
import unittest
from urllib.error import HTTPError
from urllib.request import Request, urlopen

from servicekit import Admission

from converter import convert
from converter.config import Settings
from converter.server import create_server
from converter.tests import support

TOKEN = "t0k3n"


class ConverterServerTest(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        cls.directory = tempfile.mkdtemp(prefix="sk-converter-tests-")
        cls.exe = support.install_fake(cls.directory)

    @classmethod
    def tearDownClass(cls):
        shutil.rmtree(cls.directory, ignore_errors=True)

    def start(self, **variables):
        settings = Settings(env=dict({"CONVERTER_SOFFICE": self.exe, "CONVERTER_AUTH_TOKEN": TOKEN,
                                      "CONVERTER_WORKERS": "1", "CONVERTER_QUEUE": "0"}, **variables))
        server = create_server(settings)
        threading.Thread(target=server.serve_forever, daemon=True).start()
        self.addCleanup(server.server_close)
        self.addCleanup(server.shutdown)
        return server, "http://127.0.0.1:%d" % server.server_address[1]

    def call(self, base, method, path, body=None, auth=True):
        headers = {}
        if auth:
            headers["Authorization"] = "Bearer " + TOKEN
        if isinstance(body, bytes):
            headers["Content-Type"] = "application/octet-stream"
        try:
            with urlopen(Request(base + path, data=body, method=method, headers=headers), timeout=30) as response:
                return response.status, response.read(), response.headers
        except HTTPError as error:
            return error.code, error.read(), error.headers

    def test_a_doc_is_converted_over_http(self):
        _, base = self.start()
        status, data, headers = self.call(base, "POST", "/convert", support.make_doc())
        self.assertEqual(status, 200)
        self.assertTrue(data.startswith(b"PK\x03\x04"))
        self.assertEqual(headers["Content-Type"], "application/vnd.openxmlformats-officedocument.wordprocessingml.document")

    def test_info_reports_what_this_instance_can_do(self):
        server, base = self.start(CONVERTER_TIMEOUT="45")
        status, body, _ = self.call(base, "GET", "/info")
        info = json.loads(body)
        self.assertEqual((status, info["service"], info["available"]), (200, "converter-v1", True))
        self.assertEqual((info["reason"], info["timeout_seconds"]), ("", 45.0))
        self.assertEqual(self.call(base, "GET", "/healthz", auth=False)[0], 200)
        self.assertEqual(self.call(base, "GET", "/info", auth=False)[0], 401)

    def test_a_bad_document_is_not_sent_to_libreoffice(self):
        _, base = self.start()
        status, body, _ = self.call(base, "POST", "/convert", b"not a doc")
        error = json.loads(body)["error"]
        self.assertEqual((status, error["code"], error["retryable"]), (422, "invalid_document", False))

    def test_a_hung_conversion_is_reported_as_a_failure_worth_retrying(self):
        _, base = self.start(CONVERTER_TIMEOUT="1", CONVERTER_KILL_GRACE="1")
        status, body, _ = self.call(base, "POST", "/convert", support.make_doc(b"HANG"))
        error = json.loads(body)["error"]
        self.assertEqual((status, error["code"], error["retryable"]), (502, "conversion_failed", True))

    def test_busy_when_every_worker_is_taken(self):
        server, base = self.start()
        server.admission.acquire()
        try:
            status, body, _ = self.call(base, "POST", "/convert", support.make_doc())
        finally:
            server.admission.release()
        self.assertEqual((status, json.loads(body)["error"]["code"]), (503, "busy"))

    def test_without_libreoffice_the_service_still_answers(self):
        _, base = self.start(CONVERTER_SOFFICE=self.directory + "/nowhere")
        status, body, _ = self.call(base, "GET", "/info")
        info = json.loads(body)
        self.assertEqual((status, info["available"]), (200, False))
        self.assertIn("soffice", info["reason"])
        status, body, _ = self.call(base, "POST", "/convert", support.make_doc())
        error = json.loads(body)["error"]
        self.assertEqual((status, error["code"], error["retryable"]), (503, "dependency_unavailable", True))


class SettingsTest(unittest.TestCase):
    def test_defaults(self):
        settings = Settings(env={})
        self.assertEqual((settings.host, settings.port), ("0.0.0.0", 8092))
        self.assertEqual((settings.workers, settings.queue, settings.queue_wait), (2, 16, 5.0))
        self.assertEqual((settings.timeout, settings.kill_grace), (300.0, 5.0))
        self.assertEqual((settings.soffice, settings.token), ("", ""))

    def test_values_come_from_the_environment(self):
        settings = Settings(env={"CONVERTER_PORT": "9000", "CONVERTER_WORKERS": "3", "CONVERTER_TIMEOUT": "45.5",
                                 "CONVERTER_KILL_GRACE": "2", "CONVERTER_SOFFICE": " /opt/soffice ",
                                 "CONVERTER_AUTH_TOKEN": " t0k3n "})
        self.assertEqual(settings.port, 9000)
        self.assertEqual(settings.workers, 3)
        self.assertEqual((settings.timeout, settings.kill_grace), (45.5, 2.0))
        self.assertEqual(settings.soffice, "/opt/soffice")
        self.assertEqual(settings.token, "t0k3n")

    def test_unset_invalid_or_out_of_range_values_fall_back(self):
        settings = Settings(env={"CONVERTER_PORT": "abc", "CONVERTER_WORKERS": "0", "CONVERTER_TIMEOUT": "0",
                                 "CONVERTER_KILL_GRACE": "-1", "CONVERTER_QUEUE_WAIT": "n/a"})
        self.assertEqual((settings.port, settings.workers), (8092, 2))
        self.assertEqual((settings.timeout, settings.kill_grace, settings.queue_wait), (300.0, 5.0, 5.0))


if __name__ == "__main__":
    unittest.main()
