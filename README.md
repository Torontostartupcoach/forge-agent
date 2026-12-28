# Forge

Forge is an open-source project for a self-hosted autonomous coding agent. It aims to keep a queue of approved software development tasks moving around the clock, using an iterative coding loop, durable execution state, and verifiable results.

Phases 1–7 supply the Go CLI, verified OpenCode installer, durable SQLite queue, approved intake, authenticated loopback API, isolated native worker lanes, guarded verification, durable checkpoints and proof packets for real OpenCode coding jobs. A live DeepSeek Flash free-model test completed at $0.00. The authenticated operator dashboard and isolated Docker deployment are available. The Phase 8 sustained soak harness and release-candidate checks are available; a successful full-day run and operator approval gate the first public release.

## What Forge will do

- Run approved specifications and implementation plans against Git repositories.
- Execute tasks with OpenCode and configurable provider/model routes, with an optional Dex adapter after compatibility testing.
- Persist work, progress, logs, retries, and verification results through restarts.
- Run isolated workers in parallel across repositories, respecting model and resource limits.
- Produce test evidence, diffs, commits, and approval-ready handoffs.
- Offer an operator view for submitting, pausing, resuming, cancelling, and inspecting jobs.

Forge is designed for a continuously available service. It can complete approved work unattended and surface bounded failures or decisions to the operator. Code merges, external publication, and deployment require a separate operator action.

## Start here

- [Implementation plan](plan/implementation-plan.md) — ordered build tasks and verification gates.
- [Product requirements](spec/product-requirements.md) — first-release scope.
- [Architecture](spec/architecture.md) — control plane, workers, queue, isolation, and model adapters.
- [Acceptance criteria](spec/acceptance-criteria.md) — objective release requirements.
- [Executor runbook](plan/dex-runbook.md) — how a coding agent should execute the plan.

To check the planning package, clone the repository and run:

```sh
./scripts/preflight.sh
./scripts/verify.sh --plan-only
```

## Install with Docker

Clone the repository, then build and start the two worker lanes and controller. Both workers default to the native included DeepSeek Flash free route.

```sh
git clone https://github.com/Torontostartupcoach/forge-agent.git
cd forge-agent
docker compose build
docker compose up -d --wait
docker compose ps
```

Open `http://127.0.0.1:8090/dashboard/` and sign in using the private credential from `docker compose exec -T controller cat /data/operator.token`. See the [Docker deployment guide](docs/DOCKER.md) for source registration, per-lane model settings, recovery, backup and verification.

## Install Forge locally

Requirements are Git, Go 1.27.5 (or Go toolchain selection), curl, and unzip or tar on macOS/Linux (ARM64 or AMD64).

```sh
git clone https://github.com/Torontostartupcoach/forge-agent.git
cd forge-agent
mkdir -p .forge/bin
go build -o .forge/bin/forge ./cmd/forge
./scripts/install-opencode.sh
./.forge/bin/forge version
./.forge/bin/forge doctor --json
./scripts/verify.sh
```

The installer downloads the pinned official OpenCode release, checks its SHA-256 and installs it under `.forge/tools`. Doctor checks the CLI without credentials or model requests. Configure settings using exported environment variables in [.env.example](.env.example).

See the [toolchain guide](docs/TOOLCHAIN.md) for supported versions, an optional Dex source installation, and the upgrade procedure.

## Release readiness

See the [release candidate and soak guide](docs/RELEASE.md) and [security reporting](SECURITY.md). The first public version will be 0.1.0 after successful release verification and approval.

## Queue and workflow

- [Operator dashboard](docs/DASHBOARD.md) — browser queue, approved intake, live status, controls and evidence downloads.

- [Run OpenCode with included free models](docs/OPENCODE.md) — zero-spend coding, budgets and live proof.
- [Queue and API guide](docs/QUEUE.md) — register repositories and submit immutable, budgeted plans.
- [Native workers and simulation guide](docs/WORKERS.md) — start the scheduler, test parallel jobs and recover expired leases.
- [Guarded workflow and proof guide](docs/VERIFICATION.md) — run a verified simulation, inspect logs and retrieve checkpoint evidence.
- [Dex maintenance evaluation](docs/DEX-STRATEGY.md) — native Forge workflow and optional legacy compatibility.

## License

[MIT](LICENSE) applies to original Forge materials in this repository. External tools and dependencies retain their own licenses. See the provenance gate in the implementation plan for the optional Dex adapter.

## Native build campaigns

See [campaigns](docs/CAMPAIGNS.md) for the six prepared starter guides, persistent queue, free-model build plans, recovery, independent checks and source packaging.
