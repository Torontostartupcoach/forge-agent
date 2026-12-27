#!/bin/sh
set -eu
root=$(CDPATH= cd -- "$(dirname -- "$0")/.." && pwd)
cd "$root"

for file in README.md LICENSE AGENTS.md .env.example \
  spec/product-requirements.md spec/architecture.md spec/non-goals.md \
  spec/risks-and-assumptions.md spec/acceptance-criteria.md spec/test-strategy.md \
  plan/implementation-plan.md plan/dex-runbook.md; do
  [ -s "$file" ] || { echo "Missing or empty: $file" >&2; exit 1; }
done
sh -n scripts/preflight.sh
sh -n scripts/verify.sh
grep -q '^## 1\. Foundation and provenance' plan/implementation-plan.md
grep -q 'AC-12' spec/acceptance-criteria.md

if [ "${1:-}" = "--plan-only" ]; then
  [ "$#" -eq 1 ] || { echo "Usage: $0 [--plan-only]" >&2; exit 2; }
  echo "Planning package checks passed."
  exit 0
fi
[ "$#" -eq 0 ] || { echo "Usage: $0 [--plan-only]" >&2; exit 2; }
[ -f go.mod ] && [ -d cmd/forge ] || {
  echo "Runtime foundation has not been implemented. Use --plan-only to check the planning package." >&2
  exit 1
}
sh -n scripts/install-opencode.sh
test -s internal/toolchain/opencode.version
test -s internal/toolchain/opencode.sha256
test -s docs/TOOLCHAIN.md
if [ -n "$(gofmt -l cmd internal)" ]; then
  echo "Go source needs formatting." >&2
  exit 1
fi
go test ./...
go vet ./...
go build -o /dev/null ./cmd/forge
