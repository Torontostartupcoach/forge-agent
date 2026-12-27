# Forge

Forge is an open-source project for a self-hosted autonomous coding agent. It aims to keep a queue of approved software development tasks moving around the clock, using an iterative coding loop, durable execution state, and verifiable results.

The initial repository contains the implementation plan. Runtime software and installation images will arrive as the plan is completed.

## What Forge will do

- Run approved specifications and implementation plans against Git repositories.
- Execute tasks with OpenCode and configurable provider/model routes, with a Dex adapter where availability and redistribution rights permit.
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

These commands validate the planning files only at this stage. The first implementation slice establishes the Go runtime and CI.

## License

[MIT](LICENSE) applies to original Forge materials in this repository. External tools and dependencies retain their own licenses. See the provenance gate in the implementation plan for the optional Dex adapter.
