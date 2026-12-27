# Forge

Forge is an open-source project for a self-hosted autonomous coding agent. It aims to keep a queue of approved software development tasks moving around the clock, using an iterative coding loop, durable execution state, and verifiable results.

Phase 1 supplies a Go CLI, configuration validation, toolchain diagnostics and a verified OpenCode installer. The durable queue, worker loop and deployment images are subsequent milestones.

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

## Install the Phase 1 foundation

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

## License

[MIT](LICENSE) applies to original Forge materials in this repository. External tools and dependencies retain their own licenses. See the provenance gate in the implementation plan for the optional Dex adapter.
