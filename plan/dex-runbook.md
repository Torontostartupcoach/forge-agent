# Executor runbook

## Prepare

1. Read AGENTS.md, specs and implementation plan. Identify the first unchecked approved task group.
2. Run `./scripts/preflight.sh`. Check the repository is clean and no other executor holds a writer lease. Review plan approval and configuration; do not use an existing private workspace or production credentials.
3. Start with deterministic tests and the fake executor. Use Codex or another authorized coding tool for initial foundation tasks; switch to the packaged worker once the runtime works.
4. Only use the Dex CLI if the optional provenance/compatibility gate is met and the operator approved its executable. Import the approved plan with the verified Dex version, inspect the imported task groups, and stop if it diverges. Do not start a legacy wrapper with private-machine paths.

## Execute

- Work on one task group at a time with a pinned base and stable plan hash. Continue automatically when the task's independent checks pass.
- Capture command output and exit codes, keep logs redacted, apply bounded repair attempts with new evidence, and commit completed increments in the isolated job checkout.
- Pause and report scope ambiguity, unapproved dependencies/provider routing, unsafe operations, unknown strict budget, unreconciled stale lease, repeated verification failure, and any unexpected credential use.
- Do not modify another agent's checkout, force-push, merge, publish, or deploy automatically.

## Verify

Run `./scripts/verify.sh` once the runtime foundation exists and all task-specific verification commands. Planning checks alone validate documents only. For each completed task or blocked job, record task/checkpoint ID, approved plan hash, base/result SHAs, changed files, command evidence, attempts, usage, outcome and next decision. Finish each slice only when its acceptance criteria pass.
