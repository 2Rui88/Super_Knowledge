"""Settings of the docreader. Every value comes from the environment so a deployment can
change it without rebuilding; an unset or invalid variable falls back to the default."""
import os

HOST = "DOCREADER_HOST"
PORT = "DOCREADER_PORT"
WORKERS = "DOCREADER_WORKERS"  # requests parsed at the same time
QUEUE = "DOCREADER_QUEUE"  # requests allowed to wait for a worker; beyond these the service answers busy
QUEUE_WAIT = "DOCREADER_QUEUE_WAIT"  # seconds a request waits for a worker before it gives up
CACHE_MB = "DOCREADER_CACHE_MB"  # bytes of opened PDFs kept in memory
CACHE_TTL = "DOCREADER_CACHE_TTL"  # seconds an opened PDF stays cached without being read
AUTH_TOKEN = "DOCREADER_AUTH_TOKEN"  # optional shared token; empty disables the check
LEGACY_VISIO_TIMEOUT = "DOCREADER_LEGACY_VISIO_TIMEOUT"
LEGACY_VISIO_MB = "DOCREADER_LEGACY_VISIO_MB"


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
    return value if value >= 0 else default


class Settings:
    def __init__(self, env=None):
        env = os.environ if env is None else env
        self.host = env.get(HOST, "").strip() or "0.0.0.0"
        self.port = _int(env, PORT, 8091, 1)
        self.workers = _int(env, WORKERS, 4, 1)
        self.queue = _int(env, QUEUE, 16, 0)
        self.queue_wait = _float(env, QUEUE_WAIT, 5.0)
        self.cache_bytes = _int(env, CACHE_MB, 256, 0) << 20
        self.cache_ttl = _float(env, CACHE_TTL, 1800.0)
        self.token = env.get(AUTH_TOKEN, "").strip()
        self.legacy_visio_timeout = min(_float(env, LEGACY_VISIO_TIMEOUT, 15.0), 60.0)
        self.legacy_visio_bytes = min(_int(env, LEGACY_VISIO_MB, 8, 1), 32) << 20
