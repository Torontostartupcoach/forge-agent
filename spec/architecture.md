# Architecture

## Boundaries

```mermaid
flowchart LR
    O[Operator CLI and web UI] --> C[Go controller]
    C <--> DB[(SQLite job state)]
    C --> S[Scheduler and lease manager]
    S <--> W[Isolated worker lanes]
    W --> A[Executor adapters]
    A --> OC[OpenCode CLI]
    A -. optional .-> D[Dex CLI]
    OC --> M[Configured model provider]
    W --> E[Verification and evidence]
    E --> C
```

**Controller:** owns the database, queue, admission, budgets, cancellation, leases, state transitions, operator API and durable evidence metadata. A transient worker or model failure never changes the approved plan.

**Workers:** Phase 3 uses trusted controller-managed local lanes with scoped credentials and generation fencing. Phase 7 runs isolated worker containers over separate private Unix-socket volumes. Workers authenticate with controller-generated credentials, claim scoped leases on the controller-selected route, create a job-specific checkout, perform a task, verify, and return evidence. The controller alone opens SQLite and stores content-addressed proof. Each lane runs with constrained filesystem/process privileges and its own work directory. A worker receives no controller database access, administrative GitHub credential, production credential, host home directory, or host Docker socket.

**Executors:** a common interface with a fake adapter for tests and an OpenCode adapter for the first real workflow. The optional Dex adapter uses the operator-installed executable only after provenance and compatibility are established. Do not copy or distribute the historical binary.

**Verification:** [Phase 4](../docs/VERIFICATION.md) implements an explicit verified simulation approval, independent command checks, bounded repair, Git checkpoint packs, redacted evidence and atomic terminal proof. Run operator-approved commands independently of the model's claim of success. Export redacted logs, check exit codes, collect diff, commit, and an evidence manifest referenced by a proof packet. Independent verification can be integrated later as an optional capability.

## Job state and persistence

SQLite and local artifact files on a durable controller volume. [Phase 3](../docs/WORKERS.md) implements the native scheduler and lease recovery; Phase 2 implements the registry, immutable plan intake, job records, audit events and schema constraints. See the [queue guide](../docs/QUEUE.md). Use schema migrations and transactions. All time values are UTC; identifiers are opaque; paths stored relative to managed job roots.

| Entity | Essential fields |
|---|---|
| Repository | id, canonical repository identity, approved URL/ref, approval revision, enabled flag |
| Plan | id, repository id, content hash, task group IDs, approved commands, policy/version |
| Job | id, repository/plan ids, pinned base SHA, priority, state, timestamps, model route, budget caps, attempts, current task, checkpoint and reason |
| Lease | repository id, job id, worker id, generation, heartbeat and expiry |
| Attempt | job/task, ordinal, provider/model, timestamps, exit/error classification, reported usage, output/event references |
| Proof | job id, base/result SHAs, artifact paths and hashes, check results, remaining decisions |

States: queued, preparing, running, verifying, retry_wait, blocked, cancelling, cancelled, failed, completed. Transition atomically and record a reason. A paused global queue admits no new work; running jobs follow their cancellation or completion policy. Scheduled times and attempts persist across restarts.

One active lease per repository identity. Claim using a transaction and generation fencing; stale generations cannot mark success. Lease expiry alone does not authorize a duplicate writer: the controller must prove the prior worker/process is stopped or isolate the retry in a new checkout. With uncertain ownership transition to blocked. Idempotency key prevents duplicate submissions. Retry only unfinished task groups with a verified checkpoint; otherwise create a new job at an approved base.

## Execution isolation and security

Use a job-scoped worktree/clone on a dedicated managed path. Reject symlink/traversal and root escape; do not use an existing dirty user checkout. Each worker is unprivileged, runs one job at a time, and receives only approved Git access, scoped model API credential and a bounded workspace. Controller uses a separate volume and no model credential. Docker Compose uses controller and dedicated worker service(s); no host Docker socket, broad home bind mount or production secret mount. Each worker has a bounded private tmpfs workspace, a read-only shared approved-source volume, and CPU, memory, PID, log and wall-time limits. Persistent controller storage uses a separate named volume.

Require a trusted repository and pinned revisions in v1. This is a single-operator runner, not a hostile multi-tenant code execution environment. Arbitrary repository test code may execute within worker privileges; the approved repository policy and container isolation are necessary. Prevent the coding executor from pushing, requesting deployment, or obtaining broad credentials. Use explicit model configuration and deny out-of-scope operations; validate permissions in the pinned CLI version. Prefer network egress bounded by worker deployment policy, provider and approved dependency hosts. Never assume a prompt or model policy alone is an operating-system isolation boundary.

## Model adapter contract

Implement `Probe`, `ExecuteTask`, and cancellation around a streamed structured event interface. Capture progress, completion, diagnostics, and reliable usage when provided. Expose timeout, unreachable provider, unavailable model, rate limit and policy-denied error classes. Required tool versions are pinned and verified; model route is configured per job and provider secrets are injected only at runtime.

The legacy harness used Dex 0.4.9 and OpenCode 1.18.32. Forge pins OpenCode 2.6.7. The implemented adapter invokes `opencode --standalone run --archived --format json --model <provider/model>` using a subprocess working directory set to the isolated job checkout. The adapter enforces V2 ordered permissions and isolated configuration, and meters native free-model steps or explicitly configured compatible-provider requests. See the [OpenCode execution guide](../docs/OPENCODE.md). See the [verified toolchain guide](../docs/TOOLCHAIN.md).

Budget rules: explicit allowed models and usage/cost/duration limits; never silently move to a paid or unapproved route. Record actual reported usage and pricing source when known. Unknown metrics remain unknown; if a strict limit cannot be enforced safely, block the job rather than estimate success. Use request/step and wall-time limits when token-level metering is unavailable. Recover rate limits with bounded backoff.

## Interface and deployment

Go CLI and local HTTP API share the controller's application services. Expose repository registration, queue submission, job list/detail, logs, pause/resume/cancel, health, artifact download. The [operator dashboard](../docs/DASHBOARD.md) uses embedded server-rendered templates, minimal client scripting, periodic authenticated updates, and a manual reconnect for durable activity and logs. It uses the generated operator credential to establish a signed, expiring, HTTP-only browser session and requires CSRF validation and explicit confirmation for mutations. The API retains bearer authentication and loopback binding; remote access is outside v1 unless separately configured and authenticated. No open unauthenticated control endpoint.

The [Docker deployment](../docs/DOCKER.md) uses pinned base images and OpenCode archives, separate non-root controller and worker images, named controller and source volumes, health checks, restart policy and graceful shutdown. The Compose smoke tests interruption, stale leases, verified checkpoint restoration, and independent cold backup/restore on ARM64 and AMD64 native CI runners.
