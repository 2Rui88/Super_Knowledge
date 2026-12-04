"""Pieces shared by the converter tests: the smallest legacy .doc that olefile accepts, a
stand-in for soffice, and a process check that works on both platforms."""
import ctypes
import os
import shutil
import struct
import sys
import time

from converter.convert import OLE

FREE, END, FAT = 0xFFFFFFFF, 0xFFFFFFFE, 0xFFFFFFFD
STREAM_SECTORS = 8  # 4096 bytes: at the cut-off, so the stream lives in the FAT and needs no mini FAT


def make_doc(marker=b"", flags=0):
    """An Office 97 container holding one WordDocument stream: a 12-byte FIB header, then `marker`.
    `flags` is the FIB flag word; 0x0100 marks the file as encrypted."""
    stream = struct.pack("<HHHHHH", 0xA5EC, 0x00C1, 0, 0x0409, 0, flags) + marker
    stream += bytes(STREAM_SECTORS * 512 - len(stream))
    header = struct.pack("<8s16sHHHHH6sLLLLLLLLL109L", OLE, bytes(16), 0x003E, 3, 0xFFFE, 9, 6, bytes(6),
                         0, 1, 1, 0, 4096, END, 0, END, 0, *([0] + [FREE] * 108))  # DIFAT[0]: sector 0
    # Sector 0 is the FAT and 1 the directory; the stream occupies 2 .. STREAM_SECTORS + 1.
    chain = [FAT, END] + list(range(3, STREAM_SECTORS + 2)) + [END]
    fat = struct.pack("<128L", *(chain + [FREE] * (128 - len(chain))))
    directory = (_entry("Root Entry", 5, END, 0, child=1) + _entry("WordDocument", 2, 2, len(stream))
                 + bytes(256))
    return header + fat + directory + stream


def _entry(name, kind, start, size, child=FREE):
    name = name.encode("utf-16-le") + b"\x00\x00"
    return struct.pack("<64sHBBLLL16sLQQLQ", name, len(name), kind, 1, FREE, FREE, child, bytes(16),
                       0, 0, 0, start, size)


def install_fake(directory):
    """Put fake_soffice.py and an executable launcher for it into `directory`; the launcher's path."""
    script = os.path.join(directory, "fake_soffice.py")
    shutil.copy(os.path.join(os.path.dirname(__file__), "fake_soffice.py"), script)
    if os.name == "nt":
        launcher = os.path.join(directory, "soffice.cmd")
        with open(launcher, "w") as file:
            file.write(f'@"{sys.executable}" "{script}" %*\n')
    else:
        launcher = os.path.join(directory, "soffice")
        with open(launcher, "w") as file:
            file.write(f'#!/bin/sh\nexec "{sys.executable}" "{script}" "$@"\n')
        os.chmod(launcher, 0o755)
    return launcher


def running(pid):
    if os.name == "nt":
        kernel32 = ctypes.windll.kernel32
        kernel32.OpenProcess.restype = ctypes.c_void_p
        kernel32.GetExitCodeProcess.argtypes = [ctypes.c_void_p, ctypes.POINTER(ctypes.c_ulong)]
        kernel32.CloseHandle.argtypes = [ctypes.c_void_p]
        handle = kernel32.OpenProcess(0x1000, False, pid)  # PROCESS_QUERY_LIMITED_INFORMATION
        if not handle:
            return False
        try:
            code = ctypes.c_ulong()
            kernel32.GetExitCodeProcess(handle, ctypes.byref(code))
            return code.value == 259  # STILL_ACTIVE
        finally:
            kernel32.CloseHandle(handle)
    try:
        os.kill(pid, 0)
    except ProcessLookupError:
        return False
    except PermissionError:
        return True
    try:  # a process nobody reaps is as dead as one that is gone
        with open(f"/proc/{pid}/stat") as stat:
            return stat.read().split(")")[-1].split()[0] != "Z"
    except OSError:
        return True


def gone_within(pid, seconds=10):
    deadline = time.monotonic() + seconds
    while running(pid):
        if time.monotonic() > deadline:
            return False
        time.sleep(0.05)
    return True
