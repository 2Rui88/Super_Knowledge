import io
import json
import os
from pathlib import Path
import shutil
import subprocess
import sys
import tempfile
from zipfile import ZipFile

MAX_WORD = 32 << 20
MAX_EXPANDED = 256 << 20
OLE = bytes.fromhex("D0 CF 11 E0 A1 B1 1A E1")


class ConversionError(Exception):
    pass


def check_package(payload):
    with ZipFile(io.BytesIO(payload)) as archive:
        entries = archive.infolist()
        if len(entries) > 10000 or sum(item.file_size for item in entries) > MAX_EXPANDED:
            raise ValueError("Word package exceeds the expanded size or entry limit")
        if len({item.filename for item in entries}) != len(entries):
            raise ValueError("duplicate Word package entries")
        if "word/document.xml" not in archive.namelist():
            raise ValueError("Word document part is absent")


def convert(payload):
    import olefile

    with olefile.OleFileIO(io.BytesIO(payload)) as source:
        if not source.exists("WordDocument"):
            raise ValueError("the OLE file has no Word document stream")
        header = source.openstream("WordDocument").read(12)
        if len(header) != 12 or int.from_bytes(header[10:12], "little") & 0x0100:
            raise ValueError("the Word file is encrypted or damaged")
    exe = os.getenv("SK_DOCREADER_SOFFICE") or shutil.which("soffice")
    if not exe:
        raise ImportError("LibreOffice soffice is not configured")
    with tempfile.TemporaryDirectory(prefix="sk-word-") as tmp:
        directory = Path(tmp)
        source = directory / "source.doc"
        source.write_bytes(payload)
        try:
            env = {k: v for k, v in os.environ.items() if k.lower() in {
                "path", "pathext", "systemroot", "windir", "temp", "tmp", "lang",
            }}
            result = subprocess.run(
                [exe, "-env:UserInstallation=" + (directory / "profile").as_uri(),
                 "--headless", "--convert-to", "docx", "--outdir", tmp, str(source)],
                cwd=tmp, env=env, timeout=75, capture_output=True, check=False,
            )
            output = directory / "source.docx"
            if result.returncode or not output.is_file() or output.stat().st_size > MAX_WORD:
                raise ConversionError("LibreOffice did not produce a valid-sized DOCX")
            return output.read_bytes()
        except (subprocess.TimeoutExpired, OSError) as exc:
            raise ConversionError("LibreOffice execution failed or timed out") from exc


def main(args):
    from docx import Document
    from .parsers.word import build_units, table_structure

    payload = sys.stdin.buffer.read(MAX_WORD + 1)
    if not payload or len(payload) > MAX_WORD:
        raise ValueError("Word file exceeds the upload size limit or is empty")
    mode, arg = args
    converted = payload.startswith(OLE)
    if converted:
        if mode != "word":
            raise ValueError("source views require the normalized DOCX")
        payload = convert(payload)
    check_package(payload)
    doc = Document(io.BytesIO(payload))
    if doc.part.content_type != "application/vnd.openxmlformats-officedocument.wordprocessingml.document.main+xml":
        raise ValueError("the package is not a DOCX document")
    if mode == "word-table":
        result = table_structure(doc, int(arg))
    else:
        result = build_units(doc, int(arg))
    sys.stdout.buffer.write(json.dumps(result, ensure_ascii=False).encode("utf-8"))
    if converted:
        sys.stdout.buffer.write(b"\n" + payload)
