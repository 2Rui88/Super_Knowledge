"""Settings of the converter. Every value comes from the environment so a deployment can
change it without rebuilding; an unset or invalid variable falls back to the default."""
import os

HOST = "CONVERTER_HOST"
PORT = "CONVERTER_PORT"
WORKERS = "CONVERTER_WORKERS"  # documents converted at the same time
QUEUE = "CONVERTER_QUEUE"  # requests allowed to wait; beyond these the service answers busy
QUEUE_WAIT = "CONVERTER_QUEUE_WAIT"  # seconds a request waits before it gives up
TIMEOUT = "CONVERTER_TIMEOUT"  # seconds LibreOffice may take for one document
KILL_GRACE = "CONVERTER_KILL_GRACE"  # seconds between asking LibreOffice to stop and forcing it
SOFFICE = "CONVERTER_SOFFICE"  # path to the soffice executable; found on PATH when unset
AUTH_TOKEN = "CONVERTER_AUTH_TOKEN"  # optional shared token; empty disables the check


def _int(env, name, default, minimum):
    raw = env.get(name, "").strip()
    if not raw:
        return default
    try:
        value = int(raw)
    except ValueError:
        return default
    return value if value >= minimum else default


def _float(env, name, default):
    raw = env.get(name, "").strip()
    if not raw:
        return default
    try:
        value = float(raw)
    except ValueError:
        return default
    return value if value > 0 else default


class Settings:
    def __init__(self, env=None):
        env = os.environ if env is None else env
        self.host = env.get(HOST, "").strip() or "0.0.0.0"
        self.port = _int(env, PORT, 8092, 1)
        self.workers = _int(env, WORKERS, 2, 1)
        self.queue = _int(env, QUEUE, 16, 0)
        self.queue_wait = _float(env, QUEUE_WAIT, 5.0)
        # Not measured yet (design section 7.4): the old limits were 75s for soffice and 105s for
        # the whole Word import. Five minutes leaves room for a large document on a slow disk.
        self.timeout = _float(env, TIMEOUT, 300.0)
        self.kill_grace = _float(env, KILL_GRACE, 5.0)
        self.soffice = env.get(SOFFICE, "").strip()
        self.token = env.get(AUTH_TOKEN, "").strip()
