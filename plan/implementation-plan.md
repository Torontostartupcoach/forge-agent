# Forge v0.1.0 implementation plan

Status: Phase 7 isolated Docker deployment and stack restart, stale-worker recovery and cold backup/restore verified. Phase 8 continuous-operation soak and release-candidate verification in progress. Complete slices in order. The first milestone is a reproducible controller that finishes approved tasks unattended using a deterministic fake executor. Then ship a real OpenCode loop and a portable Docker service. The core Dex-inspired loop is implemented in Forge and the optional Dex adapter is independently gated. See the [maintenance evaluation](../docs/DEX-STRATEGY.md).

## 1. Foundation and provenance

**Objective:** Establish a buildable Go CLI with deterministic checks and verified external runtime boundaries.

**References:** AC-01, AC-07, AC-12; architecture and risks.

**Verification:** Go build, tests and vet pass from a clean checkout; CLI help and version return successfully; dependency and runtime matrix documented.

- [x] Initialize Go module and `cmd/forge`; add `version`, `help`, `doctor` commands and config validation, with a fixture-based doctor test.
- [x] Set up pinned Go/tool dependencies and GitHub Actions for build, test, vet, race where supported and secret/dependency scanning.
- [x] Implement structured errors, redacted logger and configuration defaults with tests for invalid settings and secret masking.
- [x] Document Dex provenance, pinned MIT-licensed source and tested installation path; record unavailable original release checksum and unresolved OpenCode V2 adapter compatibility. Do not redistribute Dex.
- [x] Select and pin a supported OpenCode release and capture its CLI/version/permission compatibility using help and source documentation. Record version, license/source and update policy.
- [x] Update verification script and document the exact foundation commands.

## 2. Durable queue and plan intake

**Objective:** Accept approved jobs with persistent state, explicit scope, pinned revisions and budgets.

**References:** AC-02, AC-04, FR-01, FR-02; architecture data model.

**Verification:** Transaction, state-machine, validation and restart integration tests pass with synthetic Git fixtures.

- [x] Implement SQLite migrations for repositories, immutable plans, jobs, lease records, attempts and proof metadata. Enforce unique idempotency and active lease constraints.
- [x] Register allowed repositories and validate canonical identity, source path/URL, base SHA, plan hash, task IDs, allowed commands, model route and limits.
- [x] Implement local API/CLI `repo add`, `submit`, `jobs list`, `status`; include authenticated operator API and clear errors for unauthorized callers.
- [x] Implement explicit job state transitions, state reasons and audit timestamps; cover illegal transitions and duplicate requests.
- [x] Verify queue persistence through restart and preserve immutable approved configuration per job.

## 3. Worker leases and isolated checkout

**Objective:** Run queued jobs continuously without overlapping repository writers.

**References:** AC-03–06, AC-09; worker security and lease contracts.

**Verification:** Competing worker, crash and cancellation fixture tests pass.

- [x] Add controller service, queue scheduler and worker registration with scoped credentials, lane cap and atomic claims/fencing.
- [x] Create job-specific managed checkout paths at the approved SHA; reject traversal, symlink escape, dirty user checkout and unauthorized repository.
- [x] Implement worker heartbeat, lease expiry and recovery; fence stale workers, require proof of termination or safe isolated retry before reassigning.
- [x] Add fake executor with deterministic structured events, controlled exit status, delays, retryable and blocked failure fixtures.
- [x] Add queue pause/resume, cancellation and process-group termination semantics. Persist error class/backoff and attempt counters.
- [x] Verify two repositories progress in parallel under a lane cap, same-repository jobs serialize, and recovery does not double-claim.

## 4. Guarded implementation loop and proof packet

**Objective:** Apply the original Forge loop semantics to the durable job state.

**References:** AC-03, AC-05, AC-06; FR-03, FR-04, FR-06.

**Verification:** Fake executor goes through multiple approved groups automatically, handles a failed check with bounded repair, produces valid evidence and marks completion only after final verification.

- [x] Implement task-group selection from immutable approved plan and checkpoint cursor; record task evidence.
- [x] Execute approved verification commands after each task; record command, exit code, redacted output and resulting commit/diff.
- [x] Classify transient provider, command failure, idle timeout, policy and ambiguity; retry only within approved cap/backoff and block unsafe or repeated failures.
- [x] Implement process cancellation and durable checkpoint handling; verify job resume preserves previously completed groups and stale attempts fail fencing.
- [x] Produce artifact files, hashes, base/result SHAs, checks and remaining-risk proof packet. Implement CLI logs and artifact retrieval.
- [x] Add tests for false success claims, invalid evidence, failing verification and blocked job recovery.

## 5. Real model routing and OpenCode adapter

**Objective:** Run the same bounded loop using OpenCode on a real synthetic repository.

**References:** AC-07, AC-09; risks and model adapter contract.

**Verification:** Adapter fixture tests pass; operator-authorized synthetic live run delivers the same evidence contract.

- [x] Implement common executor interface with probe, execution event stream, cancellation and error classification.
- [x] Add OpenCode invocation using the pinned CLI and a validated provider/model configuration, structured JSON parsing, deadline and subprocess group termination.
- [x] Enforce worker-only scoped credential injection, explicit approved model and permission allow/deny policy; prevent secret output and external publishing.
- [x] Account for available usage/cost metrics; enforce request/step, wall-time and configured usage/spend caps; block on unknown metrics where strict limit requires them.
- [x] Add malformed event, unavailable model, auth failure, rate-limit, idle timeout, denial and unknown-usage tests.
- [x] Run an approved live smoke on a disposable repository with operator-selected provider and cap; document exact results.
- [x] Defer the optional Dex adapter pending V2 compatibility; the native Forge workflow is usable independently.

## 6. Operator dashboard

**Objective:** Make the continuously running service manageable by one operator.

**References:** AC-08, FR-05.

**Verification:** UI/API tests cover active and blocked states, controls, authentication, keyboard access and artifact downloads.

- [x] Add local server-rendered dashboard with queue list, filters, repo/model and current task, time, budget/usage and error state.
- [x] Add job detail with redacted logs, checkpoint/attempt history, check results, proof download and clear missing-data states.
- [x] Add submit, pause/resume, cancel and retry-eligible controls, reusing API rules and explicit confirmation for state-changing operations.
- [x] Validate authenticated requests, operator auth failures, live log polling and reconnection, and unauthorized artifact access.
- [x] Add synthetic browser smoke for submit-to-complete and blocked-job flow.

## 7. Docker deployment and restart persistence

**Objective:** Deliver an easy portable service install with persistent jobs and independent worker lanes.

**References:** AC-09–11, FR-07.

**Verification:** Clean Compose install healthy, restart persists state, two workers finish synthetic jobs, credentials/files isolated.

- [x] Build pinned non-root controller and worker images; document supported platform/dependency matrix.
- [x] Create Docker Compose with persistent controller volume, dedicated per-lane workspaces, private worker communication, loopback operator binding, generated credential onboarding and health checks.
- [x] Add configuration examples and support per-lane model authorization without host bind mounts or host Docker socket. Enforce CPU/memory/disk/log/time caps.
- [x] Verify clean install, shutdown, graceful restart, stale worker recovery and backup/restore on disposable volumes; test unauthorized access and out-of-root attempts.
- [x] Build both AMD64 and ARM64 images and document verification commands and safe rollback.

## 8. Release candidate and continuous operation

**Objective:** Prove that Forge is operable for a full day before publishing the first release.

**References:** AC-01–12, FR-08.

**Verification:** 24-hour synthetic soak succeeds, all acceptance criteria evaluated, release image and install independently verified.

- [x] Implement accelerated CI soak and 24-hour synthetic queue soak with simulated outages, rate limits, shutdowns and competing jobs; record duration, job counts and resource measurements.
- [ ] Complete the actual 24-hour soak and verify no lost or duplicate work.
- [x] Verify explicit model budget enforcement and the approved live smoke, including safe stop and provider failure behavior (Phase 5 and Phase 7 evidence plus existing adapter tests).
- [ ] Run secret/dependency/license scans against tracked history, build context and image layers. Record provenance, dependency versions and OCI digest.
- [ ] Prepare versioned README quickstart, changelog, architecture/operations guide, security reporting instructions and troubleshooting.
- [ ] Build multi-platform release candidate and test fresh installation, backup/restore or rollback and anonymous image access after publication.
- [ ] Deliver proof packet and obtain operator approval for the first release. Publish and verify tag, package visibility, image digests and installation result.

## Later iterations

After the first working release: multi-host workers, repository issue intake and recurring maintenance jobs, configurable independent verifier, model routing based on measured quality/cost, optional approved pull-request publishing, release update automation with compatibility verification, and richer observability. These features require their own acceptance criteria before implementation.
