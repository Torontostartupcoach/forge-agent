#!/bin/sh
# Validate the planning checkout without touching credentials or starting a build.
set -eu
root=$(CDPATH= cd -- "$(dirname -- "$0")/.." && pwd)
cd "$root"
test "$(git rev-parse --show-toplevel)" = "$root" || { echo "Invalid Forge repository root" >&2; exit 1; }
if [ -n "$(git status --porcelain)" ]; then
  echo "Checkout has uncommitted changes; preserve them and reconcile before starting a job." >&2
  exit 1
fi
./scripts/verify.sh --plan-only
printf '%s\n' "Plan preflight passed. Runtime and live-model checks are separate release gates."
