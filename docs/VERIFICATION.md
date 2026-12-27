# Guarded native workflow and proof packets

Phase 4 connects Forge's native task loop to independent verification, bounded repair, verified Git checkpoints and content-addressed proof. The deterministic fixture executor can write explicitly approved fixture files. It uses no model and makes no external publication.

## Run a verified simulation

Use the [repository and queue guide](QUEUE.md) to register a clean, trusted synthetic Git repository. A plan must explicitly opt into both simulation and verified simulation. Old Phase 3 simulation approvals keep their original no-command behavior, and ordinary plans require explicit [live execution approval](OPENCODE.md) to run with OpenCode.

Save a submission resembling this example, replacing the repository ID and base SHA with actual values:

```json
{
  "idempotency_key": "verified-fixture-1",
  "plan": {
    "repository_id": "<repository-id>",
    "base_sha": "<full-commit-sha>",
    "approved": true,
    "simulation": true,
    "verified_simulation": true,
    "model": "fixture/model",
    "budget": {
      "max_attempts": 2,
      "max_requests": 10,
      "max_tokens": 1000,
      "max_spend_micros": 0,
      "max_seconds": 60
    },
    "tasks": [
      {
        "id": "first",
        "instructions": "Create a synthetic fixture.",
        "fake_write": {"path":"one.txt","content":"first"},
        "verify": [["sh","-c","test \"$(cat one.txt)\" = first"]]
      },
      {
        "id": "repair",
        "instructions": "Create the second fixture, then repair the initial deliberate failure.",
        "fake_write": {"path":"two.txt","first_content":"bad","content":"good"},
        "verify": [["sh","-c","test \"$(cat two.txt)\" = good"]]
      }
    ]
  }
}
```

```sh
./.forge/bin/forge submit plan.json
FORGE_WORKER_COUNT=2 ./.forge/bin/forge serve --fake
```

Each fixture write names a safe relative file path and the exact approved contents. Optional first_content applies on the first attempt only, making a deterministic failed check repairable on the next attempt. The scheduler verifies each group before advancing. During the final group, Forge re-runs all approved checks against the final candidate, catching a regression in earlier work. It stages the candidate before verification, ensures the staged tree, working tree and HEAD remain consistent, and commits only a successful candidate. Verification commands run as explicitly approved argument vectors within the dedicated checkout, with scrubbed credentials, an isolated HOME, a 30-second check timeout, bounded output and process-group termination.

**Trust boundary:** run verified simulations only against trusted disposable or purpose-built test repositories and commands. Local commands run with the Forge process's OS privileges; environment scrubbing and path validation do not constitute full OS sandboxing. Do not place credentials in plan content or commands. The real-model adapter uses these same verification gates. The [Docker deployment](DOCKER.md) runs approved checks inside isolated worker containers.

## Repair and restart

A failed check records the actual exit status and redacted output. The native executor receives the previous attempt classification and redacted check evidence when retrying the same task. The immutable task is retried within the approved per-task attempt cap, request cap and job-wide duration, using the existing one-second retry backoff. Missing commands, mutation of the checked candidate, ambiguous/policy outcomes, invalid evidence and corrupt checkpoints block. The fake executor also provides transient, rate_limit, idle_timeout and ambiguous fixtures; these are synthetic failure classes. Verification command timeouts are measured separately.

Verified checkpoints contain the actual commit SHA, a SHA-256 addressed Git object pack and cumulative binary diff relative to the approved base. When a lease changes, Forge creates a new checkout at the approved base, verifies the checkpoint pack checksum, imports its Git objects, checks ancestry and checks out the exact previous commit. Completed groups are preserved and only the unfinished task is attempted again. The expired-worker confirmation procedure and cancellation controls from [Phase 3](WORKERS.md) still apply.

## Retrieve evidence

```sh
./.forge/bin/forge status <job-id>
./.forge/bin/forge logs <job-id>
./.forge/bin/forge proof <job-id>
./.forge/bin/forge artifact <job-id> <sha256> > verified.patch
```

Logs show durable attempts and verification evidence, including command hashes, exit codes, classifications and redacted, bounded output. The proof packet identifies the approved plan hash, base and result commit, completed and remaining groups, all attempt records, checkpoint artifact hashes, zero model tokens/spend for simulation, and the terminal outcome. Both successful and blocked verified simulations can have persisted proof artifacts; an interrupted job can return a partial packet from its durable records. The completed proof requires every group to have a checkpoint and the final full check set to have passed; it is committed atomically with the completed state. Missing or corrupted evidence fails closed.

Each artifact is a private file under `FORGE_DATA_DIR/evidence/<job-id>/<sha256>`. Artifacts are bounded to 16 MiB each, written atomically, hash checked on read and accessible only by their owning job and digest. The final checkpoint's diff hash identifies the cumulative patch. The pack contains Git objects needed for the approved base-to-result commits. Patches and packs contain the actual fixture content; keep the data directory and all artifacts private.

Authenticated HTTP API equivalents:

| Method | Endpoint |
| --- | --- |
| GET | /v1/jobs/{id}/logs |
| GET | /v1/jobs/{id}/proof |
| GET | /v1/jobs/{id}/artifacts/{digest} |

All remain protected by the local operator credential. The proof response includes the packet and the persisted proof file SHA-256 when available. The artifact endpoint streams bytes.

## Verification

`./scripts/verify.sh` and `go test -race ./...` use disposable Git and SQLite fixtures to test real passing checks, false success claims, repair of a failing check, final cross-task regression, cursor/checkpoint restoration after controller restart, redaction and output caps, tampered artifacts and rejected invalid proof. The verified simulation allows up to 256 approved commands in a plan to keep the final verification sweep bounded. Phase 5 adds the supported [OpenCode adapter](OPENCODE.md) using these native proof gates and durable model usage accounting.
