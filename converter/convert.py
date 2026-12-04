"""Legacy .doc to .docx conversion with LibreOffice.

One soffice process per document, in its own process group. soffice hands the work to a child
(soffice.bin) that can outlive its parent, so a timeout ends the whole group instead of only
the process that was started. The service and the one-shot command line both call `convert`.
"""
import io
import os
import shutil
import signal
import subprocess
import tempfile
import zipfile
from pathlib import Path

import olefile

from servicekit import ServiceError

PROTOCOL = "converter-v1"
MAX_INPUT_BYTES = 32 << 20
MAX_OUTPUT_BYTES = 32 << 20
OLE = bytes.fromhex("D0 CF 11 E0 A1 B1 1A E1")  # Office 97 container: legacy .doc and other Office files
CHILD_ENV = ("path", "pathext", "systemroot", "windir", "temp", "tmp", "lang")  # what soffice needs, nothing else


def _invalid(message):
    return ServiceError(message, 422, "invalid_document")


def _unavailable(message):
    return ServiceError(message, 503, "dependency_unavailable", retryable=True)


def _failed(message):
    return ServiceError(message, 502, "conversion_failed", retryable=True)


def resolve_soffice(configured):
    """Path of the soffice executable. Raises dependency_unavailable when there is none."""
    exe = shutil.which(configured or "soffice")
    if not exe:
        raise _unavailable(f"LibreOffice soffice is not installed: {configured or 'soffice'} was not found")
    return exe


def validate(payload):
    """Confirm the bytes are an unencrypted Word 97 document before LibreOffice sees them."""
    if not payload.startswith(OLE):
        raise _invalid("not a legacy .doc file")
    try:
        with olefile.OleFileIO(io.BytesIO(payload)) as source:
            if not source.exists("WordDocument"):
                raise _invalid("the OLE file has no Word document stream")
            header = source.openstream("WordDocument").read(12)
            if len(header) != 12 or int.from_bytes(header[10:12], "little") & 0x0100:
                raise _invalid("the Word file is encrypted or damaged")
    except ServiceError:
        raise
    except ImportError as exc:
        raise _unavailable(f"olefile is not installed: {exc}")
    except Exception as exc:
        raise _invalid(f"damaged OLE container: {exc}")


def convert(payload, exe, timeout, kill_grace):
    """DOCX bytes of one legacy document.

    A document that is not a readable Word 97 file raises a non-retryable invalid_document.
    Everything that can go wrong on the LibreOffice side raises a retryable error, because the
    same file often converts on a second attempt.
    """
    if not payload:
        raise _invalid("empty document")
    if len(payload) > MAX_INPUT_BYTES:
        raise ServiceError("document exceeds the 32 MiB limit", 413, "too_large")
    validate(payload)
    with tempfile.TemporaryDirectory(prefix="sk-convert-") as tmp:
        directory = Path(tmp)
        source = directory / "source.doc"
        source.write_bytes(payload)
        # A private profile per conversion: parallel conversions would otherwise share one lock.
        command = [exe, f"-env:UserInstallation={(directory / 'profile').as_uri()}", "--headless",
                   "--convert-to", "docx", "--outdir", tmp, str(source)]
        try:
            process = subprocess.Popen(command, cwd=tmp, env=_child_env(), stdout=subprocess.PIPE,
                                       stderr=subprocess.PIPE, **_isolation())
        except OSError as exc:
            raise _unavailable("LibreOffice could not be started") from exc
        try:
            process.communicate(timeout=timeout)
        except subprocess.TimeoutExpired as exc:
            # The leader is still alive, so its process group is still identified by its PID.
            _stop(process, kill_grace)
            raise _failed(f"LibreOffice conversion timed out after {timeout:g}s") from exc
        output = directory / "source.docx"
        if process.returncode or not output.is_file():
            detail = f" (exit code {process.returncode})" if process.returncode else ""
            raise _failed("LibreOffice did not produce a DOCX" + detail)
        return _checked(output.read_bytes())


def _checked(data):
    if len(data) > MAX_OUTPUT_BYTES:
        raise _failed("the converted DOCX exceeds the size limit")
    try:
        with zipfile.ZipFile(io.BytesIO(data)) as archive:
            if "word/document.xml" not in archive.namelist():
                raise ValueError("Word document part is absent")
    except Exception as exc:
        raise _failed(f"LibreOffice did not produce a valid DOCX: {exc}")
    return data


def _stop(process, grace):
    """Ask the whole process tree to stop, then end it for real if it has not after `grace`."""
    if _signal_tree(process, force=False):
        try:
            process.wait(timeout=grace)
        except subprocess.TimeoutExpired:
            pass
    _signal_tree(process, force=True)
    try:
        process.communicate(timeout=5)
    except (subprocess.TimeoutExpired, OSError, ValueError):
        pass


def _signal_tree(process, force):
    """Signal the process group. Returns False when the platform has no gentle signal (Windows)."""
    if os.name == "nt":
        if force:  # the tree is ended in one step; there is nothing to ask first
            subprocess.run(["taskkill", "/F", "/T", "/PID", str(process.pid)], capture_output=True, check=False)
        return False
    try:
        os.killpg(process.pid, signal.SIGKILL if force else signal.SIGTERM)
    except (ProcessLookupError, PermissionError):
        pass
    return True


def _isolation():
    """Keyword arguments that make the child the leader of its own process group."""
    if os.name == "nt":
        return {"creationflags": subprocess.CREATE_NEW_PROCESS_GROUP}
    return {"start_new_session": True}


def _child_env():
    return {k: v for k, v in os.environ.items() if k.lower() in CHILD_ENV}
