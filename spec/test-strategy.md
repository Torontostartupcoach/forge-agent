# Test strategy

Run deterministic tests without paid calls on every change. The fake adapter drives state transitions, output streams, delayed responses, failures, usage and cancellation; synthetic disposable repositories contain public example data only.

- Unit: plan validation, state machine, retry classifier, budget policy, redaction, path validation and config.
- Integration: real SQLite transactions, idempotency, competing workers, lease expiry and fencing, restart and cancellation, local Git clones, proof artifacts, API authentication.
- Adapter contract: pinned CLI help/version, structured event samples, process-group cancellation, missing binary/model, malformed events, permission denied. Live provider test is an explicit opt-in using a synthetic repository, approved provider and finite cap.
- UI: queue list/detail, status/log updates, empty/error states, pause/resume/cancel and proof download; keyboard-accessible controls.
- Docker: clean volumes, no host binds for sensitive paths, health checks, two worker lanes, controller and worker restart, backup/restore, AMD64 and ARM64 build/pull.
- Soak: accelerated CI run and 24-hour pre-release fake-model run; enqueue periodic tasks, simulate worker crashes and rate limits, monitor state consistency, disk/log caps and duplicate claims.
- Security: scan tracked files and image layers, test unauthorized API, malicious checkout paths and attempted credential/out-of-root access; validate dependency/license manifests.

## Commands

Planning package: `./scripts/preflight.sh`, `./scripts/verify.sh --plan-only`.

After foundation: `go test ./...`, `go vet ./...`, `go build ./cmd/forge`, `./scripts/verify.sh`. Add race tests (`go test -race ./...`) where supported, integration and browser commands in the associated slices; CI runs deterministic checks. Docker integration commands and the live smoke command are finalized and documented by their slices.

Record actual command results, not merely successful model claims. Tests for AC-07 and AC-10–12 are release gates; real-model verification remains operator-authorized. Fail the verification command when implementation is missing rather than treating a planning-only check as a runtime pass.
