"""One-shot command line, used when the Go side has no converter service to call.

The .doc arrives on stdin and the .docx leaves on stdout. Exit codes tell the caller what went
wrong: 1 invalid document, 2 dependency unavailable, 3 conversion failed, 4 internal error.
"""
import sys

from servicekit import ServiceError

from . import convert
from .config import Settings

EXIT = {"invalid_document": 1, "invalid_request": 1, "too_large": 1,
        "dependency_unavailable": 2, "conversion_failed": 3}
EXIT_FAILED = 4


def main():
    settings = Settings()
    data = sys.stdin.buffer.read(convert.MAX_INPUT_BYTES + 1)
    return convert.convert(data, convert.resolve_soffice(settings.soffice), settings.timeout,
                           settings.kill_grace)


if __name__ == "__main__":
    try:
        output = main()
    except ServiceError as exc:
        print(f"{exc.code}: {exc}", file=sys.stderr)
        code = EXIT.get(exc.code, EXIT_FAILED)
    except Exception as exc:  # an unexpected failure is reported, never dumped onto stdout
        print(f"internal_error: {exc!r}", file=sys.stderr)
        code = EXIT_FAILED
    else:
        sys.stdout.buffer.write(output)
        sys.stdout.buffer.flush()
        code = 0
    sys.exit(code)
