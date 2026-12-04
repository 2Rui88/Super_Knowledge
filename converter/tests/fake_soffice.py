"""A stand-in for soffice. The tests start it exactly the way LibreOffice is started; what it
does is decided by the marker stored at offset 12 of the input document (see tests.make_doc):

    (none)    write a valid DOCX          HANG     ignore the deadline and keep running
    FAIL      exit with an error          GARBAGE  exit 0 without producing a DOCX
    BIG       produce an oversized DOCX   TREE     start a child, record its PID, then hang

TREE needs a directory of its own to write into: the tests copy this file into a temporary
directory before starting it.
"""
import os
import signal
import subprocess
import sys
import time
import zipfile

HERE = os.path.dirname(os.path.abspath(__file__))
DOCX = (
    ("[Content_Types].xml", '<?xml version="1.0"?><Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types"/>'),
    ("word/document.xml", '<?xml version="1.0"?><w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main"/>'),
)


def main(argv):
    output = os.path.join(argv[argv.index("--outdir") + 1],
                          os.path.splitext(os.path.basename(argv[-1]))[0] + ".docx")
    with open(argv[-1], "rb") as source:
        data = source.read()
    fib = data.find(bytes.fromhex("EC A5 C1 00"))  # the Word FIB magic, followed by a 12-byte header
    marker = data[fib + 12:fib + 32].split(b"\x00")[0].decode("ascii", "replace")
    if os.name != "nt":
        signal.signal(signal.SIGTERM, signal.SIG_IGN)  # like soffice.bin, it does not stop when asked
    if marker == "TREE":
        child = subprocess.Popen([sys.executable, "-c", "import time; time.sleep(120)"])
        with open(os.path.join(HERE, "child.pid"), "w") as record:
            record.write(str(child.pid))
    if marker in ("HANG", "TREE"):
        time.sleep(120)
    if marker == "FAIL":
        print("convert-to: no export filter", file=sys.stderr)
        return 1
    if marker == "GARBAGE":
        return 0
    if marker == "BIG":
        with open(output, "wb") as target:
            target.truncate((32 << 20) + 1)
        return 0
    with zipfile.ZipFile(output, "w") as archive:
        for name, content in DOCX:
            archive.writestr(name, content)
    return 0


if __name__ == "__main__":
    sys.exit(main(sys.argv[1:]))
