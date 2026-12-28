#!/usr/bin/env python3
"""Forge's isolated host-side Docker deployment acceptance service.

Run on the Docker host with a protected operator token file. No coding worker
receives Docker credentials. The controller gates admission on this receipt.
"""
import argparse
import fcntl
import hashlib
import io
import json
import os
from pathlib import Path, PurePosixPath
import re
import subprocess
import tarfile
import tempfile
import time
import urllib.request

MAX_BUNDLE = 16 << 20
DIGEST = re.compile(r"[0-9a-f]{64}\Z")
OVERRIDE = """services:
  app:
    network_mode: none
    ports: !reset []
    restart: "no"
"""

def docker(args, cwd, timeout=180):
    # No operator credentials are supplied to the subprocess environment.
    result = subprocess.run(["docker", *args], cwd=cwd, timeout=timeout,
                            stdout=subprocess.PIPE, stderr=subprocess.STDOUT, text=True,
                            check=True)
    return result.stdout.strip()

def verify(payload, digest, campaign_id, state):
    if len(payload) > MAX_BUNDLE or hashlib.sha256(payload).hexdigest() != digest:
        raise ValueError("bundle digest mismatch")
    if not DIGEST.fullmatch(campaign_id) or not DIGEST.fullmatch(digest):
        raise ValueError("invalid deployment identity")
    # Unique deterministic Compose namespace. A process crash can safely
    # reclaim this test project's containers and volume on the next pass.
    project = "forge-verify-" + campaign_id[:16] + "-" + digest[:24]
    with tempfile.TemporaryDirectory(prefix="deploy-", dir=state) as directory:
        root = Path(directory)
        seen = set()
        with tarfile.open(fileobj=io.BytesIO(payload), mode="r:") as archive:
            for member in archive:
                path = PurePosixPath(member.name)
                if (not member.isfile() or path.is_absolute() or ".." in path.parts or
                        str(path) != member.name or member.name in seen or
                        (path.parts[0] != "app" and member.name not in {"Dockerfile", "compose.yaml", "INSTALL.md"})):
                    raise ValueError("unsafe deployment archive member")
                seen.add(member.name)
                target = root.joinpath(*path.parts)
                target.parent.mkdir(parents=True, exist_ok=True)
                with target.open("xb") as output:
                    output.write(archive.extractfile(member).read())
        if not {"Dockerfile", "compose.yaml", "INSTALL.md", "app/app.py"} <= seen:
            raise ValueError("missing deployment package files")
        (root / "verify.yaml").write_text(OVERRIDE)
        compose = ["compose", "-p", project, "-f", "compose.yaml", "-f", "verify.yaml"]
        try:
            docker(compose + ["down", "--volumes", "--remove-orphans"], root)
            docker(compose + ["up", "-d", "--build", "--wait", "--wait-timeout", "90"], root, 300)
            container = docker(compose + ["ps", "-q", "app"], root)
            if not DIGEST.fullmatch(container):
                # docker compose ps -q can emit a short ID; resolve it below.
                if not re.fullmatch(r"[0-9a-f]{12,64}", container):
                    raise ValueError("invalid container identity")
            image = docker(["inspect", "--format", "{{.Image}}", container], root)
            if not re.fullmatch(r"sha256:[0-9a-f]{64}", image):
                raise ValueError("invalid image identity")
            # The published Docker port must reach the application. With
            # networking disabled, inspect the listening socket inside the
            # container instead of exposing it to the host for verification.
            docker(["exec", container, "python3", "-I", "-c",
                    "from pathlib import Path; rows=Path('/proc/net/tcp').read_text().splitlines()[1:]; "
                    "assert any(r.split()[1]=='00000000:1F90' and r.split()[3]=='0A' for r in rows), 'app must bind 0.0.0.0:8080'; "
                    "Path('/data/.forge-volume-check').write_text('forge-volume-check')"], root)
            before = docker(["inspect", "--format", "{{.State.StartedAt}}", container], root)
            docker(compose + ["restart", "app"], root)
            # A second compose up may recreate the container, obscuring a
            # genuine restart. Wait for health of the same container ID.
            deadline = time.monotonic() + 90
            while time.monotonic() < deadline:
                status = docker(["inspect", "--format", "{{.State.Health.Status}}", container], root)
                if status == "healthy":
                    break
                if status == "unhealthy":
                    raise ValueError("container unhealthy after restart")
                time.sleep(1)
            else:
                raise ValueError("container did not become healthy after restart")
            after = docker(["inspect", "--format", "{{.State.StartedAt}}", container], root)
            if before == after:
                raise ValueError("restart not observed")
            docker(["exec", container, "python3", "-I", "-c",
                    "from pathlib import Path; assert Path('/data/.forge-volume-check').read_text()=='forge-volume-check'"], root)
            return {"package_hash": digest, "image_id": image, "passed": True, "restarted": True}
        finally:
            docker(compose + ["down", "--volumes", "--remove-orphans"], root)

def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("--url", default="http://127.0.0.1:8090")
    parser.add_argument("--token-file", type=Path)
    parser.add_argument("--state-dir", type=Path, required=True)
    parser.add_argument("--check-bundle", type=Path)
    args = parser.parse_args()
    args.state_dir.mkdir(mode=0o700, parents=True, exist_ok=True)
    with (args.state_dir / "packager.lock").open("a") as lock:
        fcntl.flock(lock, fcntl.LOCK_EX | fcntl.LOCK_NB)
        if args.check_bundle:
            data = args.check_bundle.read_bytes()
            digest = hashlib.sha256(data).hexdigest()
            print(json.dumps(verify(data, digest, digest, args.state_dir)), flush=True)
            return
        if not args.token_file or not re.fullmatch(r"http://127\.0\.0\.1:[0-9]{1,5}", args.url):
            parser.error("a protected token file and loopback HTTP URL are required")
        def request(path, body=None, binary=False):
            headers = {"Authorization": "Bearer " + args.token_file.read_text().strip()}
            data = None
            if body is not None:
                data = json.dumps(body).encode()
                headers["Content-Type"] = "application/json"
            with urllib.request.urlopen(urllib.request.Request(args.url + path, data=data, headers=headers), timeout=10) as response:
                payload = response.read(MAX_BUNDLE+1)
                if len(payload) > MAX_BUNDLE:
                    raise ValueError("response too large")
                return payload if binary else json.loads(payload)
        while True:
            try:
                for campaign in request("/v1/campaigns"):
                    cid = campaign["id"]
                    for project in campaign["projects"]:
                        if project["state"] != "deployment_pending":
                            continue
                        job, digest, pid = project["job_id"], project["package_hash"], project["id"]
                        if not all(DIGEST.fullmatch(value) for value in (cid, job, digest)) or not re.fullmatch(r"[a-zA-Z0-9_-]+", pid):
                            raise ValueError("invalid campaign identity")
                        payload = request(f"/v1/jobs/{job}/artifacts/{digest}", binary=True)
                        # Repeat transient Docker failures before recording a terminal
                        # result. An API interruption replays the same package safely.
                        report = None
                        for attempt in range(3):
                            try:
                                report = verify(payload, digest, cid, args.state_dir)
                                break
                            except (OSError, ValueError, subprocess.SubprocessError) as exc:
                                print(f"{pid}: deployment attempt {attempt+1} failed ({type(exc).__name__})", flush=True)
                                time.sleep(10)
                        if report is None:
                            report = {"package_hash": digest, "passed": False, "restarted": False}
                        request(f"/v1/campaigns/{cid}/projects/{pid}/deployment", report)
                        print(f"{pid}: Docker deployment {'passed' if report['passed'] else 'blocked'}", flush=True)
            except (OSError, ValueError, subprocess.SubprocessError) as exc:
                print(f"packager waiting ({type(exc).__name__})", flush=True)
            time.sleep(5)

if __name__ == "__main__":
    main()
