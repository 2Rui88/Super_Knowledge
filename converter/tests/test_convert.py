import io
import os
import shutil
import subprocess
import sys
import tempfile
import time
import unittest
import zipfile
from unittest.mock import patch

from servicekit import ServiceError

from converter import convert
from converter.tests import support

MAX_INPUT = convert.MAX_INPUT_BYTES


class ConvertTest(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        cls.directory = tempfile.mkdtemp(prefix="sk-converter-tests-")
        cls.exe = support.install_fake(cls.directory)

    @classmethod
    def tearDownClass(cls):
        shutil.rmtree(cls.directory, ignore_errors=True)

    def run_(self, marker=b"", timeout=30, kill_grace=1, exe=None):
        return convert.convert(support.make_doc(marker), exe or self.exe, timeout, kill_grace)

    def code(self, action, code):
        with self.assertRaises(ServiceError) as caught:
            action()
        self.assertEqual(caught.exception.code, code)
        return caught.exception

    # Input checks: a bad document must never reach LibreOffice

    def test_anything_that_is_not_a_word_97_file_is_invalid(self):
        self.code(lambda: convert.convert(b"", self.exe, 5, 1), "invalid_document")
        self.code(lambda: convert.convert(b"plain text", self.exe, 5, 1), "invalid_document")
        self.code(lambda: convert.convert(b"PK\x03\x04" + b"zip", self.exe, 5, 1), "invalid_document")
        self.code(lambda: convert.convert(support.make_doc(flags=0x0100), self.exe, 5, 1), "invalid_document")

    def test_an_oversized_document_is_too_large(self):
        self.code(lambda: convert.convert(support.make_doc() + bytes(MAX_INPUT), self.exe, 5, 1), "too_large")

    def test_a_broken_container_is_invalid_even_though_it_starts_like_one(self):
        self.code(lambda: convert.convert(convert.OLE + bytes(2048), self.exe, 5, 1), "invalid_document")

    # Conversion

    def test_a_doc_comes_back_as_docx(self):
        self.assertTrue(self.run_().startswith(b"PK\x03\x04"))

    def test_a_failed_conversion_can_be_tried_again(self):
        for marker in (b"FAIL", b"GARBAGE", b"BIG"):
            error = self.code(lambda: self.run_(marker), "conversion_failed")
            self.assertEqual((error.status, error.retryable), (502, True))

    def test_a_hung_conversion_is_stopped_within_the_deadline(self):
        started = time.monotonic()
        error = self.code(lambda: self.run_(b"HANG", timeout=1, kill_grace=1), "conversion_failed")
        self.assertIn("timed out", str(error))
        self.assertLess(time.monotonic() - started, 30)

    def test_the_children_of_libreoffice_are_stopped_too(self):
        started = time.monotonic()
        self.code(lambda: self.run_(b"TREE", timeout=2, kill_grace=1), "conversion_failed")
        record = os.path.join(self.directory, "child.pid")
        if not os.path.exists(record):
            self.skipTest("the stand-in did not get as far as starting a child")
        with open(record) as file:
            pid = int(file.read())
        os.remove(record)
        self.assertTrue(support.gone_within(pid), "a process started by soffice outlived the conversion")
        self.assertLess(time.monotonic() - started, 30)

    def test_a_process_that_ignores_the_request_to_stop_is_made_to(self):
        if os.name == "nt":
            self.skipTest("Windows has no gentle signal")
        process = subprocess.Popen(
            [sys.executable, "-c", "import signal, time; signal.signal(signal.SIGTERM, signal.SIG_IGN); "
                                 "print('ready', flush=True); time.sleep(120)"],
            stdout=subprocess.PIPE, start_new_session=True)
        try:
            self.assertEqual(process.stdout.readline(), b"ready\n")
            started = time.monotonic()
            convert._stop(process, 0.3)
            elapsed = time.monotonic() - started
            self.assertIsNotNone(process.poll())
            self.assertGreaterEqual(elapsed, 0.3)
            self.assertLess(elapsed, 20)
        finally:
            process.stdout.close()
            if process.poll() is None:
                process.kill()
            process.wait()

    def test_a_missing_executable_is_reported_as_unavailable(self):
        error = self.code(lambda: self.run_(exe=os.path.join(self.directory, "no-such-soffice")),
                          "dependency_unavailable")
        self.assertTrue(error.retryable)

    # Finding LibreOffice

    def test_the_configured_executable_is_used(self):
        self.assertEqual(convert.resolve_soffice(self.exe), self.exe)

    def test_soffice_is_looked_up_on_the_path_when_not_configured(self):
        with patch.dict(os.environ, {"PATH": self.directory + os.pathsep + os.environ.get("PATH", ""),
                                     "PATHEXT": ".COM;.EXE;.BAT;.CMD"}):
            found = convert.resolve_soffice("")
        self.assertEqual(os.path.normcase(found), os.path.normcase(self.exe))

    def test_no_libreoffice_is_unavailable(self):
        nowhere = os.path.join(self.directory, "nowhere")
        with patch.dict(os.environ, {"PATH": nowhere}):
            error = self.code(lambda: convert.resolve_soffice(""), "dependency_unavailable")
        missing = self.code(lambda: convert.resolve_soffice(nowhere), "dependency_unavailable")
        for error in (error, missing):
            self.assertTrue(error.retryable)
            self.assertIn("soffice", str(error))

    # Output checks

    def test_output_without_a_word_part_is_not_a_docx(self):
        package = io.BytesIO()
        with zipfile.ZipFile(package, "w") as archive:
            archive.writestr("unrelated.txt", "x")
        self.code(lambda: convert._checked(package.getvalue()), "conversion_failed")
        self.code(lambda: convert._checked(b"not a zip"), "conversion_failed")
        self.code(lambda: convert._checked(b"PK\x05\x06" + bytes(MAX_INPUT)), "conversion_failed")

    def test_output_within_the_limits_is_returned_unchanged(self):
        package = io.BytesIO()
        with zipfile.ZipFile(package, "w") as archive:
            archive.writestr("word/document.xml", "<w:document/>")
        self.assertEqual(convert._checked(package.getvalue()), package.getvalue())

    def test_libreoffice_gets_a_clean_environment(self):
        with patch.dict(os.environ, {"PATH": "p", "SK_REDIS_PASSWORD": "secret", "windir": "w"}):
            environment = {name.lower(): value for name, value in convert._child_env().items()}
        self.assertEqual((environment["path"], environment["windir"]), ("p", "w"))
        self.assertNotIn("sk_redis_password", environment)


if __name__ == "__main__":
    unittest.main()
