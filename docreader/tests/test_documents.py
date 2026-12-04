import unittest

from docreader.documents import DocumentCache


class FakeDocument:
    def __init__(self):
        self.closed = False

    def close(self):
        self.closed = True


class DocumentCacheTest(unittest.TestCase):
    def setUp(self):
        self.now = 0
        self.cache = DocumentCache(max_bytes=10, ttl_seconds=100, clock=lambda: self.now)

    def put(self, handle, size):
        document = FakeDocument()
        self.cache.put(handle, b"x" * size, document, 1)
        return document

    def test_least_recently_used_is_evicted_to_stay_within_bytes(self):
        first = self.put("a", 6)
        self.put("b", 6)
        self.assertIsNone(self.cache.get("a"))  # b filled the cache and pushed a out
        self.assertTrue(first.closed)
        self.assertIsNotNone(self.cache.get("b"))

    def test_reading_an_entry_keeps_it(self):
        first = self.put("a", 6)
        self.put("b", 3)
        self.assertIsNotNone(self.cache.get("a"))
        self.put("c", 3)  # b is now the least recently used
        self.assertIsNone(self.cache.get("b"))
        self.assertFalse(first.closed)

    def test_idle_entries_are_dropped_on_the_next_access(self):
        document = self.put("a", 4)
        self.now = 99
        self.assertIsNotNone(self.cache.get("a"))
        self.now = 400  # the read refreshed the entry, so it is 301 seconds old
        self.put("b", 4)
        self.assertIsNone(self.cache.get("a"))
        self.assertTrue(document.closed)

    def test_a_file_larger_than_the_cache_is_not_kept(self):
        document = self.put("big", 11)
        self.assertIsNone(self.cache.get("big"))
        self.assertTrue(document.closed)

    def test_the_same_file_opened_again_replaces_its_earlier_copy(self):
        first = self.put("a", 4)
        second = self.put("a", 4)
        self.assertTrue(first.closed)
        self.assertIs(self.cache.get("a")["doc"], second)

    def test_release_closes_the_document_once(self):
        document = self.put("a", 4)
        self.assertTrue(self.cache.pop("a"))
        self.assertFalse(self.cache.pop("a"))
        self.assertTrue(document.closed)


if __name__ == "__main__":
    unittest.main()
