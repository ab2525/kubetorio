#!/usr/bin/env python3
"""Time a tight helpers.send_udp loop through the S10 RCON command."""

import subprocess
import sys
import time

rcon_py, port = sys.argv[1], sys.argv[2]
for size in (512, 60000):
    start = time.time()
    out = subprocess.check_output(
        [
            "python3",
            rcon_py,
            "127.0.0.1",
            port,
            "kubetorio",
            "/s10-bench",
            "34199",
            "1000",
            str(size),
        ],
        text=True,
    )
    elapsed = time.time() - start
    print(f"  1000 x {size}B: {elapsed:.3f}s total, {out.strip()}")