# Acceptance criteria

| ID | Observable acceptance |
|---|---|
| AC-01 | Fresh checkout passes plan validation; foundation builds CLI, unit tests and CI with Go. |
| AC-02 | Approved plan admitted with explicit base SHA, model/budget/policy; invalid paths, unknown repository, missing approvals and unapproved routes are rejected before execution. |
| AC-03 | Fake executor processes two successive task groups unattended, records verified checkpoints, outputs proof and completes exactly once. |
| AC-04 | Two different repositories can execute concurrently within the lane cap; duplicate submission is idempotent and concurrent jobs for the same repository never have two active writers. |
| AC-05 | Kill a worker/controller between tasks and restart. Recover durable state, fence stale writers, preserve completed task/checkpoint evidence and safely resume or surface blocked state. |
| AC-06 | Inject rate-limit, repeated test failure, idle timeout and cancellation. Backoff and retry limits are observed, cancellation ends the child process, no runaway/repeated loop; logs are redacted. |
| AC-07 | Real OpenCode smoke uses a pinned supported version and explicit approved model. Executes a small synthetic repository task, verified by tests. Unknown/unavailable or over-budget routes fail closed. Dex adapter tests run only if source/license/compatibility gate passes. |
| AC-08 | Operator can enqueue, see active task/results and logs, pause/resume queue, cancel job and download proof via CLI/UI. Requests without operator authentication are denied. |
| AC-09 | Worker does not gain access to host home, other jobs, controller queue, production credentials or host Docker socket. Boundary, credential and path traversal fixture tests pass. |
| AC-10 | Docker Compose clean install starts and becomes healthy; restart preserves jobs/evidence; two lanes run synthetic work; operator can retrieve proof from a completed job. |
| AC-11 | A 24-hour synthetic soak completes scheduled jobs with no lost work or duplicate claims; validates bounded logs, queue recovery and stable resource behavior. Short CI soak uses the same harness. |
| AC-12 | Release candidate passes CI, secret/dependency scans, multi-arch build, fresh anonymous image install and backup/restore or rollback validation, with accurate README/version notes and no private material. |
