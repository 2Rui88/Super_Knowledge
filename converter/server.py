"""Resident HTTP front end of the converter. Start with `python -m converter.server`."""
import os
import sys

from servicekit import Admission, Handler, Route, ServiceError, ServiceServer, log, serve

from . import convert
from .config import Settings

DOCX = "application/vnd.openxmlformats-officedocument.wordprocessingml.document"

ROUTES = (
    Route("POST", r"^/convert$", "convert", queued=True),
    Route("GET", r"^/info$", "info"),
    Route("GET", r"^/healthz$", "health", public=True),
)


class ConverterHandler(Handler):
    service = "converter"
    routes = ROUTES
    max_request_bytes = convert.MAX_INPUT_BYTES

    def run(self, action, match, params, body):
        server = self.server
        if action == "convert":
            if not server.exe:
                raise ServiceError(server.unavailable_reason, 503, "dependency_unavailable", retryable=True)
            settings = server.settings
            data = convert.convert(body, server.exe, settings.timeout, settings.kill_grace)
            return self.send_bytes(DOCX, data)
        if action == "info":
            return self.send_json({
                "service": convert.PROTOCOL, "version": os.getenv("CONVERTER_VERSION", ""),
                "available": server.exe != "", "reason": server.unavailable_reason,
                "timeout_seconds": server.settings.timeout,
            })
        return self.send_json({"status": "ok"})


def create_server(settings):
    try:
        exe, reason = convert.resolve_soffice(settings.soffice), ""
    except ServiceError as exc:
        exe, reason = "", str(exc)
    server = ServiceServer((settings.host, settings.port), ConverterHandler, settings.token,
                           Admission(settings.workers, settings.queue, settings.queue_wait))
    server.settings = settings
    server.exe = exe
    server.unavailable_reason = reason
    return server


def main():
    settings = Settings()
    server = create_server(settings)
    if not server.exe:
        log(f"converter cannot convert: {server.unavailable_reason}")
    return serve("converter", server)


if __name__ == "__main__":
    sys.exit(main())
