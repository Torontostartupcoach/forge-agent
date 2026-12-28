#!/usr/bin/env python3
"""Exercise the same embedded browser acceptance harness against a tiny fixture."""
import base64
import os
from pathlib import Path
import subprocess
import sys
import tempfile

APP = '''import json, os, sys
from http.server import BaseHTTPRequestHandler, HTTPServer
from pathlib import Path
db = Path(sys.argv[2])
def call(op, obj):
    if op == "save":
        db.write_text(json.dumps(obj))
        return obj
    return json.loads(db.read_text()) if db.exists() else {}
class Handler(BaseHTTPRequestHandler):
    def do_GET(self):
        body = b"""<html><h1>Forge browser verifier smoke</h1><form>
        <label>Operation <select id="forge-operation"><option>save</option><option>read</option></select></label>
        <label>Input <textarea id="forge-input">{}</textarea></label>
        <button id="forge-submit">Submit</button></form><pre id="forge-result"></pre>
        <script>document.querySelector('form').onsubmit=async e=>{e.preventDefault();
        const r=document.querySelector('#forge-result');r.textContent='';
        const response=await fetch('/api/'+document.querySelector('#forge-operation').value,
          {method:'POST', headers:{'Content-Type':'application/json'},body:document.querySelector('#forge-input').value});
        r.textContent=JSON.stringify(await response.json());};</script></html>"""
        self.send_response(200); self.send_header("Content-Type","text/html"); self.end_headers(); self.wfile.write(body)
    def do_POST(self):
        result = call(self.path.split("/")[-1],json.loads(self.rfile.read(int(self.headers["Content-Length"]))))
        self.send_response(200); self.send_header("Content-Type","application/json"); self.end_headers()
        self.wfile.write(json.dumps(result).encode())
if sys.argv[3] == "serve":
    HTTPServer((os.environ.get("FORGE_APP_HOST","127.0.0.1"),int(sys.argv[4])),Handler).serve_forever()
else:
    print(json.dumps(call(sys.argv[3],json.loads(sys.argv[4]))))
'''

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
