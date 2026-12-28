#!/usr/bin/env python3
"""Exercise the same embedded browser acceptance harness against a tiny fixture."""
import base64
import os
from pathlib import Path
import subprocess
import sys
import tempfile

APP = (Path(__file__).parent / "fixtures" / "campaign-smoke-app.py").read_text()

CONTRACT = b'assert call("save", {"message":"Real browser submitted this"}) == {"message":"Real browser submitted this"}\nassert call("read", {}) == {"message":"Real browser submitted this"}\n'

harness = Path(sys.argv[1]).read_bytes()
with tempfile.TemporaryDirectory() as tmp:
    root = Path(tmp)
    for name, body in (("app.py", APP), ("README.md", "Smoke fixture"), ("LICENSE", "Smoke fixture")):
        (root/name).write_text(body)
    subprocess.run(["git", "init", "-q"], cwd=root, check=True)
    subprocess.run(["git", "add", "."], cwd=root, check=True)
    encoded = base64.b64encode(CONTRACT).decode()
    harness_path = root.parent / ("forge-smoke-" + root.name + ".py")
    harness_path.write_bytes(harness)
    try:
        for mode in ("cli", "web", "browser"):
            subprocess.run([sys.executable, "-I", str(harness_path), mode, "smoke", encoded],
                           cwd=root, check=True, timeout=30)
    finally:
        harness_path.unlink()
