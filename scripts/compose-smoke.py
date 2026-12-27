#!/usr/bin/env python3
"""Exercise a disposable Compose installation; requires Docker and Python 3."""
import argparse
import hashlib
import json
import os
from pathlib import Path
import re
import subprocess
import time
import urllib.error
import urllib.request

parser = argparse.ArgumentParser(description=__doc__)
parser.add_argument("--project", default=f"forge-phase7-{int(time.time())}")
parser.add_argument("--port", type=int, default=18870)
parser.add_argument("--no-build", action="store_true")
parser.add_argument("--cleanup", action="store_true", help="Remove only this disposable project's containers and volumes afterward")
args = parser.parse_args()
if not re.fullmatch(r"forge-phase7-[a-z0-9-]+", args.project):
    parser.error("use a dedicated project name beginning forge-phase7-")
root = Path(__file__).resolve().parent.parent
environment = dict(os.environ, FORGE_LANE_1_MODEL="", FORGE_LANE_2_MODEL="", FORGE_PORT=str(args.port))
compose = ["docker", "compose", "-p", args.project, "-f", str(root / "compose.yaml")]
restore_volume = args.project + "-restore"


def run(*command, data=None, show=False):
    result = subprocess.run(command, input=data, stdout=None if show else subprocess.PIPE,
                            stderr=None if show else subprocess.PIPE, env=environment, cwd=root, check=False)
    if result.returncode:
        # Never print contents of an operator credential or backup archive.
        detail = (result.stderr or b"").decode(errors="replace")[-1200:]
        raise RuntimeError(f"{command[0]} command exited {result.returncode}: {detail}")
    return result.stdout or b""


def dc(*command, **kwargs):
    return run(*compose, *command, **kwargs)


def inside(service, *command, **kwargs):
    return dc("exec", "-T", service, *command, **kwargs)


def forge(*command):
    return json.loads(inside("controller", "forge", *command))


def submit_file(command, obj):
    return json.loads(inside("controller", "sh", "-c",
        'file=$(mktemp); trap \'rm -f "$file"\' EXIT; cat > "$file"; forge "$@" "$file"',
        "sh", *command, data=json.dumps(obj).encode()))


def fixture(name):
    path = "/sources/" + name
    sha = inside("controller", "sh", "-c", 'set -eu; mkdir "$1"; cd "$1"; git init -q -b main; printf "synthetic source\\n" > README.md; git add README.md; git -c user.name=Forge -c user.email=forge@example.invalid commit -qm fixture; git rev-parse HEAD', "sh", path).decode().strip()
    repo = submit_file(["repo", "add"], {"source": path, "ref": "refs/heads/main", "models": ["fixture/model"]})
    return path, repo["id"], sha


def plan(repo, key, delay, second=True):
    _, repo_id, sha = repo
    tasks = [{"id": "first-checkpoint", "instructions": "Write a synthetic checkpoint", "fake_write": {"path": "first.txt", "content": "first checkpoint\n"}, "verify": [["sh", "-c", "test -f first.txt"]]}]
    if second:
        tasks.append({"id": "resume-checkpoint", "instructions": "Complete after restart", "fake_delay_ms": delay, "fake_write": {"path": "second.txt", "content": "second checkpoint\n"}, "verify": [["sh", "-c", "test -f first.txt && test -f second.txt"]]})
    else:
        tasks[0]["fake_delay_ms"] = delay
    return submit_file(["submit"], {"idempotency_key": key, "priority": 0, "plan": {"repository_id": repo_id, "base_sha": sha, "approved": True, "simulation": True, "verified_simulation": True, "model": "fixture/model", "budget": {"max_attempts": 4, "max_requests": 12, "max_tokens": 1000, "max_spend_micros": 0, "max_seconds": 180}, "tasks": tasks}})


def await_jobs(ids, predicate, timeout=75):
    deadline = time.monotonic() + timeout
    while time.monotonic() < deadline:
        jobs = [forge("status", job_id) for job_id in ids]
        if all(predicate(job) for job in jobs):
            return jobs
        time.sleep(.3)
    raise RuntimeError("jobs did not reach expected state: " + str([(j["id"], j["state"], j["current_task"], j["reason"]) for j in jobs]))


def healthy():
    dc("up", "-d", "--no-build", "--wait", "--wait-timeout", "120", show=True)


def inspect(service):
    container_id = dc("ps", "-q", service).decode().strip()
    return json.loads(run("docker", "inspect", container_id))[0]


def report(message, **values):
    print(json.dumps({"event": message, **values}), flush=True)


def main():
    if not args.no_build:
        dc("build", show=True)
    healthy()
    for service in ("controller", "worker-1", "worker-2"):
        info = inspect(service)
        assert info["State"]["Health"]["Status"] == "healthy"
        assert info["Config"]["User"] == "10001:10001"
        assert info["HostConfig"]["ReadonlyRootfs"]
        assert not any(mount.get("Destination") == "/var/run/docker.sock" for mount in info["Mounts"])
        if service.startswith("worker"):
            assert not any(mount.get("Destination") == "/data" for mount in info["Mounts"])
            inside(service, "sh", "-ec", 'test ! -e /data/forge.sqlite; test ! -e /data/operator.token; test ! -w /sources; test ! -e /var/run/docker.sock; test "$(id -u)" = 10001')
            inside(service, "forge", "doctor", "--json")
    public = f"http://127.0.0.1:{args.port}"
    try:
        urllib.request.urlopen(public + "/v1/jobs", timeout=3)
        raise AssertionError("unauthenticated API was accepted")
    except urllib.error.HTTPError as exc:
        assert exc.code == 401
    report("healthy_isolated_install", containers=3, model_calls=0)
    # An existing Git source outside the mounted source root is inadmissible.
    inside("controller", "sh", "-ec", 'mkdir /tmp/outside; cd /tmp/outside; git init -q -b main; git -c user.name=Forge -c user.email=forge@example.invalid commit --allow-empty -qm outside')
    try:
        submit_file(["repo", "add"], {"source": "/tmp/outside", "ref": "refs/heads/main", "models": ["fixture/model"]})
        raise AssertionError("out-of-root repository admitted")
    except RuntimeError:
        pass
    fixtures = [fixture("website-restart"), fixture("service-restart")]
    forge("queue", "pause")
    jobs = [plan(repo, "restart-" + str(i), 12000) for i, repo in enumerate(fixtures)]
    ids = [job["id"] for job in jobs]
    forge("queue", "resume")
    before = await_jobs(ids, lambda j: j["state"] == "running" and j["current_task"] == 1 and j["attempt_count"] == 2)
    checkpoints = [job["checkpoint"] for job in before]
    assert all(checkpoints)
    for service in ("worker-1", "worker-2"):
        log = dc("logs", "--no-color", service).decode()
        assert any(job_id in log for job_id in ids)
    report("two_lanes_active", jobs=ids, checkpoints=checkpoints)
    dc("stop", show=True)
    healthy()
    resumed = await_jobs(ids, lambda j: j["current_task"] >= 1 and j["attempt_count"] >= 3)
    # Once resumed, the old first commit is still present until the second checkpoint completes.
    for j, original in zip(resumed, checkpoints):
        if j["current_task"] == 1:
            assert j["checkpoint"] == original
    completed = await_jobs(ids, lambda j: j["state"] == "completed")
    proofs = [forge("proof", job_id) for job_id in ids]
    for proof, original in zip(proofs, checkpoints):
        assert proof["proof"]["complete"] and proof["proof"]["completed_tasks"] == 2
        assert proof["proof"]["evidence"][0]["commit_sha"] == original
        assert proof["proof"]["spend_micros"] == 0
    for fixture_info in fixtures:
        assert inside("controller", "git", "-C", fixture_info[0], "status", "--porcelain") == b""
    report("graceful_stack_restart_completed", jobs=ids, attempts=[j["attempt_count"] for j in completed], proofs=[p["artifact_hash"] for p in proofs])
    # Stop the second lane to make the location of the next fixture deterministic.
    dc("stop", "worker-2", show=True)
    crash_repo = fixture("crash-restart")
    crash_job = plan(crash_repo, "crash-restart", 10000, second=False)
    crash_id = crash_job["id"]
    await_jobs([crash_id], lambda j: j["state"] == "running" and j["attempt_count"] == 1)
    dc("kill", "-s", "SIGKILL", "worker-1", show=True)
    # Compose kill stops the old container; stop additionally if restart policy started a replacement.
    dc("stop", "worker-1", show=True)
    blocked = await_jobs([crash_id], lambda j: j["state"] == "blocked" and j["error_class"] == "lease_expired", timeout=30)[0]
    assert blocked["current_task"] == 0
    forge("jobs", "recover", crash_id, "--confirm-stopped")
    healthy()
    recovered = await_jobs([crash_id], lambda j: j["state"] == "completed")[0]
    assert recovered["attempt_count"] == 2
    crash_proof = forge("proof", crash_id)
    assert crash_proof["proof"]["complete"]
    report("abrupt_worker_stop_recovered", job=crash_id, attempts=recovered["attempt_count"], proof=crash_proof["artifact_hash"])
    dc("restart", "controller", show=True)
    healthy()
    assert [forge("proof", job_id)["artifact_hash"] for job_id in ids] == [p["artifact_hash"] for p in proofs]
    assert forge("proof", crash_id)["artifact_hash"] == crash_proof["artifact_hash"]
    report("controller_restart_proofs_preserved", proofs=[p["artifact_hash"] for p in proofs] + [crash_proof["artifact_hash"]])
    # Cold backup/restore via an independent test volume. Never print archive contents.
    dc("stop", show=True)
    image = environment.get("FORGE_CONTROLLER_IMAGE", "forge-controller:local")
    backup = run("docker", "run", "--rm", "--network", "none", "--entrypoint", "tar", "-v", args.project + "_controller-data:/data:ro", image, "-C", "/data", "-cf", "-", ".")
    run("docker", "volume", "create", restore_volume)
    run("docker", "run", "--rm", "-i", "--network", "none", "--entrypoint", "tar", "-v", restore_volume + ":/data", image, "-C", "/data", "-xf", "-", data=backup)
    for job_id, expected in zip(ids + [crash_id], proofs + [crash_proof]):
        restored = json.loads(run("docker", "run", "--rm", "--network", "none", "-v", restore_volume + ":/data", image, "proof", job_id))
        assert restored["artifact_hash"] == expected["artifact_hash"]
    report("independent_backup_restore", archive_bytes=len(backup), archive_sha256=hashlib.sha256(backup).hexdigest(), jobs=3)
    healthy()
    report("compose_smoke_passed", jobs=ids + [crash_id], model_calls=0)


try:
    main()
finally:
    if args.cleanup:
        subprocess.run(compose + ["down", "-v"], cwd=root, env=environment, check=False)
        subprocess.run(["docker", "volume", "rm", restore_volume], cwd=root, env=environment, check=False)
