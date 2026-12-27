# Native workers and simulation scheduler

Phase 3 adds Forge's local controller-managed worker lanes, independently credentialed claims, a persistent queue pause, cancellation and recovery, an isolated Git checkout per lease generation, and deterministic native task sequencing. The scheduler is included in the Go binary. No Dex installation is required.

## Run a simulation

Start from the [queue guide](QUEUE.md). Register a clean synthetic Git repository and admit a plan with `"simulation": true` inside the approved plan object. The fixture model must be on the repository allowlist. Live plans require separate [OpenCode execution approval](OPENCODE.md).

A simulation task can specify `fake_delay_ms` (0–60000) and `fake_outcome` (success, retry_once, retry_always, blocked). These fields are rejected on non-simulation plans. A Phase 3 simulation performs no model calls, changes no source files and runs no approved verification commands. The task result is intentionally synthetic. Phase 4 verified simulations opt into actual independent checks and deterministic fixture writes through `verified_simulation: true`; see [the proof guide](VERIFICATION.md).

```sh
FORGE_WORKER_COUNT=2 ./.forge/bin/forge serve --fake
```

This runs the authenticated loopback API and local scheduler. `forge serve` retains intake-only behavior. Worker count defaults to one, with a maximum of 64. The controller emits JSON events containing job ID, lease generation, task ID and simulated result/exit status. Its SQLite state records the current simulated task cursor, attempts, classification, schedule and transitions. The fake lane honors the approved per-task attempt cap, job-wide request cap and elapsed duration. It incurs zero token/spend usage. Transient failures retry after one second, and exhausted attempts and policy failures block.

```sh
./.forge/bin/forge queue pause
./.forge/bin/forge queue status
./.forge/bin/forge queue resume
./.forge/bin/forge jobs cancel <job-id>
./.forge/bin/forge status <job-id>
```

Pause prevents fresh claims and retries; already running work continues. Cancellation of a running job sets cancelling and interrupts the worker, then records cancelled after the child process group stops. Cancel a queued job immediately. The API equivalents require the operator bearer token.

| Method | Endpoint |
| --- | --- |
| GET | /v1/queue |
| POST | /v1/queue/pause |
| POST | /v1/queue/resume |
| POST | /v1/jobs/{id}/cancel |
| POST | /v1/jobs/{id}/recover |

## Isolation and recovery

The scheduler takes an exclusive local file lock, creates a private credential for each worker lane and requires that credential plus the correct lease generation on every durable worker update. SQLite claims are atomic and cap all active leases, with a unique reservation for each repository. Worker tokens are held in memory and only hashes are persisted. These are trusted in-process lanes, not a remote worker API. The executor receives only the approved task and generation-specific isolated checkout, not the store or operator credential.

Each claim creates `FORGE_DATA_DIR/workspaces/<job-id>/<generation>/repo`, verifies the source and pinned commit, initializes a new repository and fetches only the approved commit with local or HTTPS Git transport. Checkout is detached; no push remote is configured. The worker rejects a dirty local source, changed repository identity, unsafe managed path, reused generation, or a symlink escaping the isolated checkout. Git runs with a dedicated HOME, no inherited provider credentials or global Git configuration, disabled hooks and submodule recursion, and process-group cancellation. The simulation executor executes only its built-in deterministic logic. The [Docker deployment](DOCKER.md) adds separate unprivileged containers and bounded worker workspaces.

Workers renew six-second leases every 200 ms. An expired claim becomes blocked and retains its active reservation because the controller cannot assume a prior writer stopped. The original worker can release only after its work stops; stale generations cannot mark tasks successful or publish completion. After a controller crash, a new controller can start, expire old leases and continue unrelated eligible repositories within the lane cap. For a blocked expired lease, inspect the old process and confirm it has stopped before running:

```sh
./.forge/bin/forge jobs recover <job-id> --confirm-stopped
```

The API requires JSON `{"confirmed_stopped":true}`. Recovery explicitly releases the old reservation, fences its generation and requeues the job without erasing its prior attempts or cursor. A new claim gets a new checkout. Graceful shutdown interrupts active simulation jobs, records a bounded retry or blocked state, and releases the reservation after stopping work. An expired uncertain reservation still occupies a lane until reconciled.

Local CLI workspaces are retained for inspection. Container workers remove their individual lease workspaces after processing and persist proof and checkpoints on the controller. Keep the data directory private and monitor disk use before running long simulations. The queue migration preserves existing Phase 2 records. Phase 4 adds task proof and verified checkpoints, including independent execution of approved verification commands for explicitly verified simulations. Phase 5 connects pinned OpenCode.

## Verification

Run `./scripts/verify.sh` and `go test -race ./...`. The tests use real SQLite and disposable Git repositories to exercise parallel distinct repositories, same-repository serialization, pause, bounded retries, task progress, cancellation, migration, stale credentials and generations, expiry/restart recovery, dirty checkout rejection, symlink containment, and subprocess-group cancellation.
