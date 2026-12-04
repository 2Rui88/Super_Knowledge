"""HTTP plumbing shared by the Python services.

A service declares its routes and implements `run`. Connections, keep-alive, the access token,
request size limits, the error envelope and the access log are handled here, so every service
reports a failure the same way: JSON, an exact Content-Length, and a flag saying whether a
retry can help.
"""
import hmac
import json
import re
import signal
import sys
import threading
import time
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from urllib.parse import parse_qs, urlsplit

JSON = "application/json;charset=utf-8"


class ServiceError(Exception):
    """A request failed. `status` is the HTTP status to report; `retryable` says whether sending
    the same request again can succeed."""

    def __init__(self, message, status=400, code="invalid_request", retryable=False):
        super().__init__(message)
        self.status = status
        self.code = code
        self.retryable = retryable


def busy(name):
    return ServiceError(f"{name} is busy; try again later", 503, "busy", retryable=True)


def log(message):
    print(message, file=sys.stderr, flush=True)


class Route:
    """One endpoint.

    `queued` routes do real work and pass through the admission queue. `public` routes answer
    without the access token: only ones that reveal nothing, such as the health check.
    """

    def __init__(self, method, pattern, action, queued=False, public=False):
        self.method = method
        self.pattern = re.compile(pattern)
        self.action = action
        self.queued = queued
        self.public = public


class Handler(BaseHTTPRequestHandler):
    service = "service"  # name used in the access log
    routes = ()
    max_request_bytes = 1 << 20

    protocol_version = "HTTP/1.1"
    server_version = "SuperKnowledge"
    sys_version = ""
    timeout = 65  # an idle keep-alive connection gives its thread back

    def do_GET(self):
        self.dispatch("GET")

    def do_POST(self):
        self.dispatch("POST")

    def do_DELETE(self):
        self.dispatch("DELETE")

    def run(self, action, match, params, body):
        """Handle one matched route and return the HTTP status."""
        raise NotImplementedError

    def dispatch(self, method):
        started = time.monotonic()
        try:
            status = self.route(method)
        except ServiceError as exc:
            status = self.fail(exc)
        except (BrokenPipeError, ConnectionResetError):
            return
        except Exception as exc:  # a bug must never leave a request without an answer
            log(f"{self.service} internal error on {method} {self.path}: {exc!r}")
            status = self.fail(ServiceError("internal error", 500, "internal_error", retryable=True))
        log(f"{self.service} {method} {self.path.split('?')[0]} {status} {time.monotonic() - started:.3f}s")

    def route(self, method):
        url = urlsplit(self.path)
        for route in self.routes:
            match = method == route.method and route.pattern.match(url.path)
            if not match:
                continue
            if not route.public:
                self.authorize()
            params = parse_qs(url.query)
            if not route.queued:
                return self.run(route.action, match, params, b"")
            body = self.read_body()
            if not self.server.admission.acquire():
                raise busy(self.service)
            try:
                return self.run(route.action, match, params, body)
            finally:
                self.server.admission.release()
        raise ServiceError("no such endpoint", 404, "not_found")

    def authorize(self):
        token = self.server.token
        if token:
            given = self.headers.get("Authorization", "").encode()
            if not hmac.compare_digest(given, ("Bearer " + token).encode()):
                raise ServiceError("missing or invalid access token", 401, "unauthorized")

    def read_body(self):
        """The request body, bounded by max_request_bytes. Requests without one are empty."""
        if self.command == "GET":
            return b""
        try:
            length = int(self.headers.get("Content-Length", ""))
        except ValueError:
            length = -1
        if length < 0:
            self.close_connection = True
            raise ServiceError("Content-Length is required", 411, "length_required")
        if length > self.max_request_bytes:
            self.close_connection = True  # the body is left unread, so this connection cannot be reused
            raise ServiceError("request body exceeds the size limit", 413, "too_large")
        body = self.rfile.read(length)
        if len(body) != length:
            self.close_connection = True
            raise ServiceError("truncated request body", 400, "invalid_request")
        return body

    def json_body(self, body):
        try:
            return json.loads(body)
        except ValueError as exc:
            raise ServiceError(f"invalid JSON body: {exc}") from exc

    @staticmethod
    def param(params, name, default=None):
        values = params.get(name)
        return values[0] if values else default

    def send_json(self, value, status=200):
        return self.send_bytes(JSON, json.dumps(value, ensure_ascii=False).encode("utf-8"), status)

    def send_bytes(self, content_type, data, status=200):
        """Write a complete response. Returns the status for the access log line."""
        self.send_response(status)
        if content_type:
            self.send_header("Content-Type", content_type)
        if status != 204:
            self.send_header("Content-Length", str(len(data)))
        self.send_header("Cache-Control", "no-store")
        self.end_headers()
        self.wfile.write(data)
        return status

    def fail(self, exc):
        """Answer one failed request. Returns the status for the access log line.

        The name differs from the base class's `send_error` on purpose: that one has another
        signature and is used by the base class itself for protocol-level failures.
        """
        payload = {"error": {"code": exc.code, "message": str(exc), "retryable": exc.retryable}}
        try:
            return self.send_bytes(JSON, json.dumps(payload, ensure_ascii=False).encode("utf-8"), exc.status)
        except (BrokenPipeError, ConnectionResetError):
            return exc.status

    def log_message(self, format, *args):  # the access log line is written once per request, in dispatch
        return None


class ServiceServer(ThreadingHTTPServer):
    daemon_threads = True
    allow_reuse_address = True

    def __init__(self, address, handler, token, admission):
        super().__init__(address, handler)
        self.token = token
        self.admission = admission


def serve(name, server):
    """Run the server until SIGTERM or SIGINT. Returns the exit status."""
    for signum in (signal.SIGTERM, signal.SIGINT):
        signal.signal(signum, lambda *_: threading.Thread(target=server.shutdown, daemon=True).start())
    host, port = server.server_address[:2]
    log(f"{name} listening on {host}:{port}")
    try:
        server.serve_forever(poll_interval=0.5)
    finally:
        server.server_close()
        log(f"{name} stopped")
    return 0
