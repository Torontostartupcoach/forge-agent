# Risks and assumptions

## Resolved design defaults

- Go controller/worker and SQLite persistence are proposed portability defaults, with no external database service required for the single-machine v1. Use a pinned SQLite driver verified in CI.
- Initial target is a trusted single operator; workers run approved repositories and models. Parallel lanes work across repositories. Remote multi-user access is deferred.
- OpenCode is the initial real executor; a fake adapter allows the queue, safety gates, and CI to build immediately without model access.
- Forge's original code and documents are MIT; external runtimes retain their licenses.

## Risks and release gates

| Risk | Mitigation / gate |
|---|---|
| Dex original release provenance and V2 adapter compatibility remain unresolved | A pinned MIT-licensed source mirror builds Dex 0.4.9 on macOS ARM64. Use the optional source installation in the toolchain guide. Keep the OpenCode adapter independent; verify Dex execution under V2 before enabling it. |
| Model availability and cost change | Explicit model/provider allowlist, preflight, quota/cap handling and no silent fallback. Re-test at release. |
| Secret exposure or unauthorized tool actions | Enforce worker isolation, least privilege, no host socket/home mount; redaction, secret scans, approval gates and restricted network policy. |
| Duplicate work or corrupted progress | Durable transaction/lease fencing, idempotent claims, checkpoint validation and recovery tests. |
| Repository scripts may be malicious | Trusted repositories only in v1; isolated dedicated worker privileges; no production secrets, no automatic merge/deploy. |
| Long-running host failure or rate limit | Durable job state, restart recovery, bounded retries/backoff, actionable blocked states, disk and resource limits. |
| Upstream CLI versions/config drift | Pin a supported matrix, test structured output and subprocess cancellation, fail clearly on incompatible versions, update via reviewed changes. |

## Decisions required later

The initial implementation can proceed without provider credentials. Before the live-model milestone, the operator selects the approved model/provider credential and spending/usage limit. Before publishing any external runtime alongside Forge, verify its redistribution license. Before enabling remote or multi-tenant access, define separate authentication and stronger isolation requirements.
