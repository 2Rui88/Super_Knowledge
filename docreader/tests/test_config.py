import unittest

from docreader.config import Settings


class SettingsTest(unittest.TestCase):
    def test_defaults(self):
        settings = Settings(env={})
        self.assertEqual((settings.host, settings.port), ("0.0.0.0", 8091))
        self.assertEqual((settings.workers, settings.queue, settings.queue_wait), (4, 16, 5.0))
        self.assertEqual((settings.cache_bytes, settings.cache_ttl), (256 << 20, 1800.0))
        self.assertEqual(settings.token, "")

    def test_values_come_from_the_environment(self):
        settings = Settings(env={"DOCREADER_PORT": "9000", "DOCREADER_WORKERS": "2",
                                 "DOCREADER_QUEUE": "0", "DOCREADER_CACHE_MB": "8",
                                 "DOCREADER_AUTH_TOKEN": " t0k3n "})
        self.assertEqual((settings.port, settings.workers, settings.queue), (9000, 2, 0))
        self.assertEqual(settings.cache_bytes, 8 << 20)
        self.assertEqual(settings.token, "t0k3n")

    def test_unset_invalid_or_out_of_range_values_fall_back(self):
        settings = Settings(env={"DOCREADER_PORT": "abc", "DOCREADER_WORKERS": "0",
                                 "DOCREADER_QUEUE": "-3", "DOCREADER_QUEUE_WAIT": "n/a",
                                 "DOCREADER_CACHE_MB": "  ", "DOCREADER_CACHE_TTL": "-1"})
        self.assertEqual((settings.port, settings.workers, settings.queue), (8091, 4, 16))
        self.assertEqual((settings.queue_wait, settings.cache_bytes, settings.cache_ttl), (5.0, 256 << 20, 1800.0))


if __name__ == "__main__":
    unittest.main()
