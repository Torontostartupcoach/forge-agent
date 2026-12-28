# Phase 8 revised — autonomous multi-project build campaign

Draft for operator approval. The purpose is to prove Forge can deliver useful software with included free OpenCode models, hand off completed projects, continue through a prepared backlog, and recover from host/worker interruptions without losing accepted work. The earlier synthetic runs remain evidence for the queue and fault machinery; the operator stopped their certification and requested a real build campaign.

## 1. What Forge must own

The complete automated lifecycle is part of Forge: campaign registration, durable job backlog and dependencies, model routing, scheduling, independent verification, repair, recovery, packaging, readiness reports and operator dashboard. Codex is the engineer preparing the campaign and implementing the missing Forge capabilities before the trial. OpenCode performs all project implementation and repairs during the trial. Neither Codex nor an external timer is permitted to advance tasks, mark acceptance checks passed, recover eligible jobs, package results, or submit the next prepared job during the qualifying run.

Existing Forge behavior: SQLite persists plans, queue, leases, verified Git commits, proof and model usage; signed-out OpenCode model execution is already available; task failures receive bounded repair; graceful restart restores a checkpoint. Abrupt lease recovery currently requires a confirmed stopped worker. Each repository is locked while a lease is active. The current proof system stores bounded Git packs and diffs.

Missing for this campaign: native campaign/dependency state; automatic verified-result promotion to a dependent job's base; automatic recovery with reliable stopped-worker evidence and usage reconciliation; protected independent acceptance fixtures; reproducible packaging and independent installation testing; per-project runtime profiles; controlled free-model selection and retry scheduling; campaign-level reporting, limits and artifact export. Implement and verify these before qualifying.

## 2. Definition of done

Every project enters the campaign as a versioned, immutable, operator-approved build pack. Include:

- Product brief, target audience, primary user workflows, scope and exclusions.
- Exact immutable source revision or clean starter, dependency lockfiles, license and public-sharing permission, build/runtime profile.
- Architecture and persistence requirements, UI wireframe/acceptance checklist, sample fixtures, expected outputs.
- Ordered task groups, each with narrowly scoped instructions, permitted paths, objective acceptance commands, independent test ownership, retry limits, dependency and checkpoint rules.
- Reproduction commands and build/package format, installation and rollback procedure, data migration/backup instructions if applicable.
- Per-project free model allowlist, request/token/attempt/time budgets, no paid fallback, disk limits, known constraints.
- Release manifest with checked commit, evidence digests, SBOM/license and vulnerability/secret scan results.

A project is ready only after all mandatory checks pass on the final verified commit, including prior task regressions. An independent verifier checks acceptance fixtures outside the editable checkout; tests supplied by OpenCode may supplement them. Missing checks, errors, altered protected tests, or missing evidence prevent completion. User-facing workflows must be tested via actual runtime entry points, including persistence across restart. A new installation must run the documented instructions and execute at least one representative workflow. Record screenshots of actual UI when applicable, with synthetic data and no credentials. Package verified content only: source bundle with license and README, checksummed installable artifact or local OCI image, version/commit and reproducible build steps. Scan exact bytes for secrets and known fixable high/critical vulnerabilities, retain SBOM and notices, flag unresolved findings. Public publishing/merging requires operator approval.

## 3. Native campaign execution

Store campaign, project/job dependency graph, immutable pack digest, admissions, terminal states, accepted base and result refs, package status, event times, attempt/usage ledger and report state in Forge's durable controller database. Register packs by manifest through CLI/API/dashboard; validate every path, exact base and dependency, authorized profile and approval. The plan references a versioned fixture set controlled by the Forge verifier. Do not admit a dependent job until its predecessor's accepted commit and proof are verified; then freeze that exact base and submit idempotently in one recoverable transaction. Independent projects may use the other worker lane; within each repository maintain one active writer and ordered task groups. Keep queue order deterministic and expose current project, task, readiness and remaining backlog in the dashboard.

Task lifecycle: claim -> reconstruct last verified checkout -> OpenCode edit -> independent checks -> bounded repair if necessary -> verified commit/checkpoint -> next task -> full regression -> package -> clean install and smoke -> project accepted -> advance eligible backlog. A failed project can block its dependents while unrelated approved projects progress. Do not repeatedly consume free quotas on permanent errors. If the entire ready queue is empty, report depletion or blockage, and wait for an approved new pack.

Native recovery must run at startup and periodically: validate durable job cursor, checkpoint digest and ancestry; idempotently reconcile stale campaign events. For a gracefully interrupted task, requeue the same job, retain prior verified task commits and attempt history, and retry only unfinished work. For abrupt death, independently prove the old lane/process cannot still execute (a trusted Forge-controlled worker lifecycle/identity mechanism, with no Docker socket granted to coding workers), fence its generation, reconcile usage, then requeue. Unknown ownership or unresolved metering stays blocked for operator intervention rather than guessing. Free route changes must be approved and priced zero; original committed checkpoints must survive route changes. Preserve logs and attempt counters across every host restart.

A packaging component owned by Forge, distinct from the untrusted edit process, builds and verifies artifacts from an accepted checkpoint in a dedicated bounded environment. Do not expose the Docker socket, host home, publishing tokens or other projects to the coder. Use trusted profile-specific build/check commands. Docker/image, browser QA and SBOM/scan capabilities belong to that packaging/verifier component; they cannot be replaced with a coding agent's assertion. Persist packages and receipt hashes under configured campaign output. Use existing artifact limits for task proof; package files held separately under explicit storage quotas. Extract/export supported Git proof without mutating the user's source checkout. Final package manifest and report can be independently revalidated by Forge.

## 4. Trial scoring

Run 24 hours of accumulated observed campaign operation; track wall time, awake/available time, productive coding/testing/packaging, rate-limit waiting, blocked/empty periods, planned interruptions and unobserved host downtime separately. Persist counters and time anchors. Sleep does not earn observed runtime. Resume the same campaign ID and queue after wake, with remaining time and accepted results retained. During a 24-hour wall-clock reporting window provide all actual totals. If all approved projects finish earlier, successful completion is valuable; report exact duration and work throughput, or consume only already-approved reserve projects if testing must continue. Never create busywork or change targets to make a 24-hour number.

Pass requirements:

- At least three distinct useful project packages accepted via native workflow; at least two observed automatic project-to-project transitions, and at least one job with multiple verified dependent task groups.
- Native free OpenCode executes every project coding task. Known reported model spend totals exactly zero; report model requests/tokens, unavailable/free rate-limit time and any unresolved usage. No paid provider calls or hidden Codex execution.
- At least one real failed mandatory check followed by bounded repair and a passing final check; deliberately include a controlled testable defect/change in approved starter inputs if needed. Do not falsify a failure.
- Interrupt after a real verified checkpoint with later task underway: graceful full-stack stop/start; abruptly terminate a known worker and prove automatic safe recovery; sleep/reboot where practical. Verify exact checkpoint SHA, unchanged completed cursor and continuation of same campaign/job, no duplicated job IDs, accepted commits or project packages; separately prove metering fail-closed behavior. Capture before/after proof, timestamps and dashboard.
- No missing/duplicate terminal work; approved task coverage complete for every accepted project; every dependency uses a verified result as its base and package install tests pass. Independent final checks cannot be waived by model.
- Preserve queue and packages across restart and reproduce one package from the exact accepted commit. No unauthorized writes, credentials in output or publication.
- Report achieved useful deliverables, blockers and operational availability honestly, even if duration/throughput threshold is missed. First release decision rests on evidence, not elapsed time alone.

## 5. Proposed build backlog, ordered

These are candidate build packs. Before admission, select the actual source roots, confirm permission and licenses, freeze each base, implement protected acceptance fixtures and verify preflight. Do not run models against live production projects. Prefer standalone small local apps with Python 3/SQLite and browser-native HTML/CSS/JS to fit the existing worker profile; no network services needed for tests. Existing Docker workers have Python, git, curl and OpenCode, without Node, Go, Tesseract or browser binaries. The native verifier currently has 30-second check limits, 16 MiB per Git proof artifact and bounded tmpfs. Use small, separately verified task groups, a lightweight profile or explicitly provisioned pinned tooling. Do not reduce validation to fit limits; support longer approved resource-bounded checks separately where needed. No large datasets, per-project heavyweight images or unnecessary dependencies on the low-space test host.

### P01 Document Automation Studio (first priority)

Source context: existing Flowgrammer Document Automation n8n starter, labelled-text and fictional invoice fixtures. Build a standalone self-hosted intake/approval reference application; do not modify deployed n8n or accounting systems.

Goals and tasks:

1. Establish application structure, SQLite schema and migrations; ingest labelled-text JSON and CSV, generate SHA-256 and idempotency key; reject unsupported, oversized or malformed inputs. Optional PDF/OCR adapter only in a separately approved profile with text extraction/OCR engine installed; credible accuracy claims require measured samples.
2. Implement deterministic invoice field extraction, decimal amount validation, mandatory-field errors, duplicate detection and audit history.
3. Build review dashboard, pending/approved/rejected/exception filters, document detail and explicit approve/reject; draft-only export CSV/JSON.
4. Add backup/restore, accessible UI, end-to-end tests, install/run documentation, versioned artifact and demo dataset. Verify packaged app in isolated instance.

Acceptance inputs: invoice INV-001 vendor Example Fabrication; subtotal 100.00, tax 13.00, total 113.00. Same raw document twice -> one record, duplicate audit, no second draft. INV-002 subtotal 100.00, tax 13.00, total 112.99 -> amount mismatch and no approval/export; missing invoice number -> exception. Approval of INV-001 -> one draft export and append-only audit; replay approval does not duplicate. Malformed JSON/oversize -> controlled rejection; rejection -> no draft. Restart and restore -> identical records and audit IDs. Browser workflow upload -> inspect -> approve -> export; mobile and keyboard navigation checked. Source fixture data fictional. No auto-payment/accounting posting. Package includes license, sample inputs, export, quickstart and limitation note.

### P02 Software Inventory & Update Review (second priority)

Source context: existing local software-inventory pilot. Generalize into a portable, read-only inventory reviewer, using contribution-approved code or a clean standalone implementation with fictional data. Never scan or expose actual machine inventory for community demos.

Goals and tasks:

1. Define JSON inventory schema and import/normalize package entries from offline Homebrew, app, container and CLI example records. Validate versions, unique host/type/name, last-seen time.
2. Implement version comparison and review states: update available/current/unknown/stale; retain last known observations on unavailable sources. No automatic upgrade.
3. Show searchable dashboard, source provenance, status filters, details, export CSV/JSON and user-managed review notes.
4. Test installation, repeat import, persistence, export and staleness; package local web service, sample inventories and documentation.

Acceptance: host A app 1.2.0 with available 1.3.0 -> update; host B app 1.3.0 and available 1.3.0 -> current; missing version -> unknown; failed collection preserves prior observation marked stale; semantic version 1.10.0 is greater than 1.9.0; unsupported version formats explicitly unverified; repeat import does not duplicate identity; user review notes persist across repeat import/restart. Filter by host and update state; export agrees with displayed set. No upgrade commands executed. Install on disposable environment and compare fixture export.

### P03 AI Readiness Assessment (third priority)

Source context: existing Flowgrammer Tools Engine assessment spec; verify current repository implementation first and extract only reusable nonprivate requirements. Deliver standalone assessment/demo without live CRM or email credentials.

Goals and tasks:

1. Implement versioned questions and deterministic scoring for strategy, data, processes, people and governance; validate inputs.
2. Build responsive form with progress, results page, per-category breakdown and rule-based next steps. Save anonymous local sessions only; allow JSON export and deletion.
3. Add tests for scoring boundaries, malformed responses, session isolation, restart; document scoring method and sample assessments.
4. Package standalone app with demo and installation guide. Integration adapters for real lead collection/CRM remain a separately approved follow-up.

Acceptance fixture: 5 categories, 4 questions each, each response 0–4. All zero -> 0/100; all 4 -> 100/100; all 2 -> 50/100; one category all 4 and remaining all zero -> 20/100 and correct category result. Reject missing, duplicate, noninteger or out-of-range answers. Anonymized session persists across refresh/restart; sessions isolated; exported JSON reproduces score and question version. Empty, low, middle and high results have sensible recommendations. Keyboard and narrow screen form usable. No email/CRM writes.

### P04 Sentinel Proof Inspector (fourth priority)

Source context: existing Sentinel verification agent's review packet direction and Forge's proof contract. A standalone community tool that checks exported proof packages (no model or repository write permissions).

Goals and tasks:

1. Define versioned proof input schema and validate required identifiers, declared checks, task counts, final state, artifacts and SHA-256.
2. Implement independent verifier that rejects digest mismatch, missing evidence, nonzero exit codes for required checks, contradictory status, invalid/duplicate attempt entries and incomplete task cursors. Path traversal and malformed archives rejected.
3. Produce JSON/Markdown verification reports and UI showing per-check evidence, failure reasons and verdict; enable offline read-only operation.
4. Ship CLI and local web inspection with test bundles, README and package integrity.

Acceptance fixture: valid completed bundle with two mandatory passing check records -> accepted; modifying one byte -> rejected checksum; missing required artifact -> incomplete; incomplete cursor -> incomplete; required failing command -> rejected even when claimed complete; repeated attempt key -> invalid; path escape archive member -> rejected; unknown schema -> unsupported. Reordered independent evidence yields the same verdict. CLI exit success only for accepted bundle. UI displays evidence without rendering injected HTML. No network or source modifications.

### P05 AI Builder Café Project Board (reserve)

Standalone local dashboard inspired by the existing read-only Café control center. Import an approved campaign manifest and Forge export fixture; show projects, dependencies, steps, outcomes, checkpoint links, timing and cost. Add stale heartbeat indicator, safe JSON/CSV export, accessibility and persistence. Acceptance: three project fixture (A completed, B eligible on A, C blocked on missing dependency); graph and counts agree; duplicate events ignored; stale data labeled; reload preserves filter; invalid/HTML-injection input rejected/escaped; no external dispatch. Package local dashboard. Native Forge dashboard retains authoritative control; this optional community board consumes exported evidence.

### P06 OpenSEO Weekly Improvement Tracker (reserve)

Source context: existing OpenSEO First Party weekly reports. Standalone snapshot comparison module/UI prepared using approved synthetic export schema, without touching Google's live data or requiring SEO provider credentials. Ingest two report snapshots; normalize query/page/date; compare clicks, impressions, observed average position and audit metrics; identify missing baselines, new/lost keywords and actionable changes; export report. Acceptance: position 10 -> 7 improves by 3; 120 -> 150 clicks rises 25%; zero prior clicks -> percentage unavailable, not infinity; missing keyword -> missing/lost evidence; no comparison across incompatible periods/property; audit score 80 -> 85 improves 5 points; exact same inputs deterministic. Keyboard-accessible view, sample files and reproducible CSV/JSON report. Integration into production fork only after review.

## 6. Build readiness checklist

Before starting, Codex as Forge engineer implements and passes independent tests for the native campaign controller, restart reconciliation, immutable test access, package lifecycle, free routes, and readiness dashboard. Review source pack permissions; prepare full approved task plans and separate contract tests, not just this prose. Verify each initial and reserve starter on its exact intended worker profile; confirm required output paths, timeout constraints and free model availability immediately before start. Verify storage capacity for all project artifacts; current Mac free space is low, so design bounded retention and use approved durable external storage if necessary. Explicitly approve the campaign manifest and package policy once; no routine approval between jobs. Begin the actual trial only when all required native functionality and approved backlog are present.

Final evidence: native campaign summary JSON and human-readable report, required check receipts, package manifest and checksums, install/rollback proof, actual screenshots at start/transition/checkpoint interruption/recovery/done, source checkpoint references and reproducible test commands. Document in the Forge journal. Any Codex intervention during execution is an exception recorded with timestamp, reason and effect; qualifying native-autonomy metrics exclude work performed by Codex. No public release until operator review.
