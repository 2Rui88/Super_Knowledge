"""Open-document handles.

A PDF is uploaded and opened once and then read page by page, instead of being uploaded again
for every page. Entries are bounded by bytes and evicted least-recently-used, and an entry
that nobody has read for longer than the TTL is dropped on the next access.

Every method must be called while holding the caller's PDF lock: the cached document object
is not safe to touch from two threads at once.
"""
import time


class DocumentCache:
    def __init__(self, max_bytes, ttl_seconds, clock=time.monotonic):
        self.max_bytes = max_bytes
        self.ttl = ttl_seconds
        self._clock = clock
        self._entries = {}  # handle -> dict(content, doc, pages, used); insertion order is recency

    def get(self, handle):
        """The cached entry, refreshed as most recently used, or None."""
        entry = self._entries.pop(handle, None)
        if entry is None:
            return None
        self._entries[handle] = entry
        entry["used"] = self._clock()
        self._evict_idle()
        return entry

    def put(self, handle, content, doc, pages):
        """Cache an opened document, evicting older ones to stay within the byte limit."""
        self.pop(handle)  # the same file opened again replaces, and closes, its earlier copy
        self._entries[handle] = {"content": content, "doc": doc, "pages": pages, "used": self._clock()}
        self._evict_idle()
        while self._size() > self.max_bytes and len(self._entries) > 1:
            self._drop_oldest()
        if self._size() > self.max_bytes:
            self._drop_oldest()  # one file larger than the whole cache is not kept

    def pop(self, handle):
        """Remove and close one entry. Returns True when it was cached."""
        entry = self._entries.pop(handle, None)
        if entry is None:
            return False
        entry["doc"].close()
        return True

    def clear(self):
        while self._entries:
            self._drop_oldest()

    def _size(self):
        return sum(len(entry["content"]) for entry in self._entries.values())

    def _evict_idle(self):
        now = self._clock()
        for handle in [h for h, e in self._entries.items() if now - e["used"] > self.ttl]:
            self.pop(handle)

    def _drop_oldest(self):
        self.pop(next(iter(self._entries)))
