# Operator dashboard

Forge's dashboard is embedded in the Go binary and served alongside the existing authenticated API. No Node.js build, additional package or external frontend service is required.

## Start and sign in

Build Forge and install OpenCode following the [README](../README.md). For a real free-model worker:

```sh
export FORGE_MODEL=opencode/deepseek-v4.1-flash-free
export FORGE_FREE_MAX_STEPS=4
./.forge/bin/forge serve --opencode
```

For a deterministic synthetic test, use `./.forge/bin/forge serve --fake`. Start `./.forge/bin/forge serve` for a queue-only controller without an executor. Open `http://127.0.0.1:8090/dashboard/` (or use the configured loopback address). Copy the operator credential from the owner-only `operator.token` file in `FORGE_DATA_DIR` (default `./data`) and paste it into the sign-in form. Keep the credential and the data directory private. Browser sessions expire after eight hours. Sign out when finished. The existing `/v1/` API continues to require the bearer credential.

## Submit approved work

Choose **Submit work**. Register a trusted repository with an approved ref and exact model allowlist, then use the returned repository ID in the plan. Paste the complete JSON approved plan, review its immutable base SHA, execution mode, instructions, verification commands, model and budget, check the approval confirmation and submit. Use the examples in the [queue guide](QUEUE.md), [free OpenCode guide](OPENCODE.md) or [verified simulation guide](VERIFICATION.md). The dashboard and CLI/API use the same admission and idempotency rules. Duplicate identical submissions return the existing job.

## Monitor and manage work

- Queue summary shows active, waiting, blocked/failed and completed jobs. Search repository, model, job ID, state or reason, or use state filters. The table shows current task, task count, reported tokens/spend, cap, elapsed time and most recent update.
- Select a job for its approved execution plan, task groups, exact base/checkpoint/plan hashes, budget and usage reservations, recent state transitions, attempt records, model usage and independent verification output. Unknown or pending usage is identified separately. Native free model request counts represent OpenCode steps.
- Queue and job details refresh from durable state every five seconds while the page is visible and its interactive content is idle. Focused controls and expanded task instructions pause replacement of the content. The Refresh button reconnects immediately and failures display a disconnected status. The recent activity list contains up to 100 state transitions; verification logs and attempt history are persisted by the controller. This is polling-based live updates.
- Pause or resume admission of new jobs using the explicit confirmation checkbox. Running jobs continue when the queue is paused. Cancellation uses the job state machine. If a worker lease expired, the eligible blocked job exposes recovery after you explicitly confirm that the previous worker has stopped. Jobs with exhausted or unsafe budgets remain blocked under the existing queue rules.
- Download the complete or partial proof JSON and job-scoped evidence, cumulative diff and Git pack artifacts. Downloads use the controller's ownership and digest checks. Proof status and missing evidence are explicit.

## Access and operating boundaries

The local browser session is derived from the generated operator credential and signed with an expiry. Its cookie is HTTP-only, SameSite Strict, and scoped to the dashboard; the API accepts only its existing bearer authorization. The dashboard enforces loopback Host validation, same-origin form requests, CSRF tokens, explicit confirmation for state changes, HTML escaping, and a restrictive Content Security Policy. Do not expose the current local controller to an untrusted network. Use the [Docker deployment guide](DOCKER.md) for the isolated worker services.

The dashboard surfaces the approved queue and job proof; publishing, merging or deploying code remains an operator action. Local verification commands execute under the local Forge user's privileges. The Docker deployment executes checks in isolated unprivileged worker containers; use trusted repositories and approved commands.

## Verification

`go test ./internal/operator -run TestDashboardWorkflow` exercises sign-in and access denial, CSRF and cross-origin protection, strict plan approval, idempotency, pause/resume, cancellation, completed and blocked jobs, filtered/live fragments, proof download and artifact ownership using a real SQLite queue and deterministic worker. The Phase 6 browser smoke used the same synthetic execution path, submitted a plan through the dashboard while paused, resumed the queue, observed automatic completion and downloaded the proof JSON. No model calls were needed.
