import http.client
import json
import threading
import unittest
from urllib.error import HTTPError
from urllib.request import Request, urlopen

from servicekit import Admission, Handler, Route, ServiceError, ServiceServer


class EchoHandler(Handler):
    service = "echo"
    routes = (
        Route("GET", r"^/public$", "public", public=True),
        Route("GET", r"^/echo$", "echo"),
        Route("POST", r"^/echo$", "echo", queued=True),
        Route("POST", r"^/fail$", "fail", queued=True),
    )
    max_request_bytes = 8

    def run(self, action, match, params, body):
        if action == "public":
            return self.send_json({"ok": True})
        if action == "fail":
            raise ServiceError("boom", 422, "invalid_document")
        return self.send_bytes("application/octet-stream", body)


def call(base, method, path, body=None, headers=None):
    request = Request(base + path, data=body, method=method, headers=headers or {})
    try:
        with urlopen(request, timeout=10) as response:
            return response.status, response.read()
    except HTTPError as error:
        return error.code, error.read()


class AdmissionTest(unittest.TestCase):
    def test_worker_slot_is_released_and_reused(self):
        admission = Admission(2, 1, 1.0)
        self.assertTrue(admission.acquire())
        self.assertTrue(admission.acquire())
        taken = []

        def wait_for_slot():
            taken.append(admission.acquire())

        threading.Thread(target=wait_for_slot, daemon=True).start()
        admission.release()
        for _ in range(200):
            if taken:
                break
            threading.Event().wait(0.01)
        self.assertEqual(taken, [True])

    def test_full_queue_answers_busy_at_once(self):
        admission = Admission(1, 0, 60.0)
        self.assertTrue(admission.acquire())
        self.assertFalse(admission.acquire())


class HandlerTest(unittest.TestCase):
    def setUp(self):
        settings = {"token": "t0k3n", "workers": 1, "queue": 0, "wait": 60.0}
        self.server = ServiceServer(("127.0.0.1", 0), EchoHandler, settings["token"],
                                    Admission(settings["workers"], settings["queue"], settings["wait"]))
        threading.Thread(target=self.server.serve_forever, daemon=True).start()
        self.base = "http://127.0.0.1:%d" % self.server.server_address[1]

    def tearDown(self):
        self.server.shutdown()
        self.server.server_close()

    def auth(self):
        return {"Authorization": "Bearer t0k3n"}

    def test_public_route_needs_no_token_and_others_do(self):
        self.assertEqual(call(self.base, "GET", "/public"), (200, b'{"ok": true}'))
        status, body = call(self.base, "GET", "/echo")
        self.assertEqual(status, 401)
        self.assertEqual(json.loads(body)["error"]["code"], "unauthorized")
        self.assertEqual(call(self.base, "GET", "/echo", headers=self.auth()), (200, b""))

    def test_unknown_route_is_a_json_error(self):
        status, body = call(self.base, "GET", "/nope", headers=self.auth())
        self.assertEqual(status, 404)
        self.assertEqual(json.loads(body), {"error": {"code": "not_found", "message": "no such endpoint",
                                                      "retryable": False}})

    def test_service_error_is_reported_with_its_code(self):
        status, body = call(self.base, "POST", "/fail", b"x", self.auth())
        self.assertEqual(status, 422)
        self.assertEqual(json.loads(body)["error"]["code"], "invalid_document")

    def test_body_over_the_limit_is_rejected(self):
        status, body = call(self.base, "POST", "/echo", b"123456789", self.auth())
        self.assertEqual(status, 413)
        self.assertEqual(json.loads(body)["error"]["code"], "too_large")

    def test_busy_when_the_only_worker_is_taken(self):
        self.server.admission.acquire()
        try:
            status, body = call(self.base, "POST", "/echo", b"job", self.auth())
        finally:
            self.server.admission.release()
        self.assertEqual(status, 503)
        error = json.loads(body)["error"]
        self.assertEqual((error["code"], error["retryable"]), ("busy", True))

    def test_keep_alive_connection_carries_several_requests(self):
        connection = http.client.HTTPConnection("127.0.0.1", self.server.server_address[1], timeout=10)
        try:
            for expected in (b"one", b"two"):
                connection.request("POST", "/echo", body=expected, headers=self.auth())
                response = connection.getresponse()
                self.assertEqual((response.status, response.read()), (200, expected))
            connection.request("GET", "/public")
            response = connection.getresponse()
            self.assertEqual((response.status, response.read()), (200, b'{"ok": true}'))
        finally:
            connection.close()


if __name__ == "__main__":
    unittest.main()
