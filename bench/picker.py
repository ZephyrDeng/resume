"""Compare two local binaries on the isolated homes prepared by bench -previous."""

import argparse
import fcntl
import os
from pathlib import Path
import pty
import select
import struct
import subprocess
import termios
import time


def measure(binary, home, initial, keys):
    master, slave = pty.openpty()
    fcntl.ioctl(slave, termios.TIOCSWINSZ, struct.pack("HHHH", 36, 148, 0, 0))
    env = {"HOME": str(home), "TERM": "xterm-256color", "PATH": "/usr/bin:/bin",
           "LANG": "en_US.UTF-8"}

    def until(marker):
        data = b""
        stop = time.monotonic() + 10
        while marker not in data:
            if not select.select([master], [], [], max(0, stop - time.monotonic()))[0]:
                raise TimeoutError(f"Picker did not draw {marker!r}")
            data = data[-len(marker):] + os.read(master, 65536)
        return time.perf_counter()

    args = [str(binary)] + ([initial] if initial else [])
    started = time.perf_counter()
    child = subprocess.Popen(args, stdin=slave, stdout=slave, stderr=slave, env=env)
    try:
        first = until(b"claude")
        time.sleep(.1)
        while select.select([master], [], [], .01)[0]:
            os.read(master, 65536)
        typed = time.perf_counter()
        os.write(master, keys.encode())
        drawn = until((initial + keys).encode())
        os.write(master, b"\x1b")
        child.wait(timeout=5)
        if child.returncode:
            raise RuntimeError(f"Picker exited with {child.returncode}")
        return (first - started) * 1000, (drawn - typed) * 1000
    finally:
        if child.poll() is None:
            child.kill()
            child.wait()
        os.close(master)
        os.close(slave)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("dir", type=Path)
    parser.add_argument("previous", type=Path)
    parser.add_argument("candidate", type=Path)
    parser.add_argument("-n", type=int, default=70)
    parser.add_argument("--empty", action="store_true", help="start empty and paste holiday")
    args = parser.parse_args()
    pair = [(args.previous.resolve(), args.dir.resolve() / "previous"),
            (args.candidate.resolve(), args.dir.resolve() / "home")]
    if args.n < 1 or not all((home / ".cache/resume/index.json").is_file() for _, home in pair):
        parser.error("Run the full-pool comparison with -previous first and specify n >= 1")
    query = ("", "holiday") if args.empty else ("holida", "y")
    runs = {home: [] for _, home in pair}
    for i in range(args.n):
        for binary, home in (pair if i % 2 else reversed(pair)):
            runs[home].append(measure(binary, home, *query))
    for binary, home in pair:
        for key, values in zip(("first", "edit"), zip(*runs[home])):
            times = sorted(values)
            print(binary, key, f"p50 {times[args.n // 2]:.2f} ms",
                  f"p95 {times[args.n * 95 // 100]:.2f} ms")


if __name__ == "__main__":
    main()
