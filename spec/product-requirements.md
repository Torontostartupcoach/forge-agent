# Product requirements

## Outcome and users

Forge serves small development teams and individual operators who want approved coding work to run continuously on their own machines or servers. The first release targets one trusted operator running a self-hosted service, with concurrent jobs on separate repositories. The user can submit a backlog, inspect progress and receive a review-ready result while the service keeps running.

## Confirmed scope

- Autonomous coding loop based on the existing Forge/Dex/OpenCode workflow, including task groups, implementation, verification, and evidence.
- Separate public repository and portable deployment bundle.
- Durable 24/7 operation, restart recovery, configurable provider/model selection, bounded spend, and parallel execution.
- Maintainable release process for Forge and independently versioned external runtimes.

## First-release capabilities

| ID | Requirement |
|---|---|
| FR-01 | A local operator can register an approved repository with a pinned base ref and immutable approved plan revision, enqueue work and view job status. |
| FR-02 | A durable scheduler claims jobs atomically, limits worker concurrency, and resumes safe work after restart. |
| FR-03 | A worker creates an isolated job checkout, executes task groups through a model adapter, and runs approved verification commands. |
| FR-04 | Automatic continuation, classified failures, backoff, bounded retries, cancellation and explicit blocked states operate without requiring a human for every successful task. |
| FR-05 | A single operator can view queue, repository, current task, model, time, budget, logs, failures, and proof; pause new jobs, resume eligible work, and cancel safely. |
| FR-06 | Each completed job has a diff, test results, commit SHA, task state, usage and a proof packet; optionally export a patch or prepare a branch for operator publication. |
| FR-07 | Docker Compose starts the service and worker lane with persistent data, minimal credentials and health checks. |
| FR-08 | Release checks build a tested, versioned image, produce provenance metadata, scan for secrets and dependencies, and verify fresh installation and upgrade. |

## Operator flow

1. Register a trusted repository and approve a plan, execution policy, selected model, verification commands and budget.
2. Enqueue a job and set desired priority; the scheduler starts eligible work when a lane is free.
3. Follow the current task and streamed, redacted log; see completed checks, remaining work, and state.
4. A failed task recovers within policy or becomes blocked with an actionable reason. A healthy job continues automatically.
5. Inspect the final evidence, fetch the patch/branch and decide whether to open or merge a pull request.

## Selection of defaults

These are reversible design assumptions for v0.1.0: one local operator, loopback-only control plane, Linux containers on AMD64 and ARM64, Go for the long-running controller/worker, SQLite for queue and state, configurable provider/model rather than a hard-coded vendor, a minimal browser interface after the CLI path works. Start with one worker and allow configuration of more lanes. Use explicit per-job spend/usage limits and no unapproved provider fallback. These defaults should be changed in the spec before implementing a conflicting option.
