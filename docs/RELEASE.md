# First public release candidate

Forge 0.1.0 is the first intended public release of the standalone self-hosted coding loop. The source is MIT licensed; bundled Go runtime and module notices and the pinned OpenCode MIT notice are included in the runtime images. Distribution of Debian packages retains their package documentation and copyright files; the candidate receipt records their exact source package names and versions.

The runtime uses digest-pinned Debian Trixie. This includes the fix for [CVE-2025-7458](https://security-tracker.debian.org/tracker/CVE-2025-7458) in the worker SQLite library. Check the installed package receipt and candidate scan for that advisory.

## Validate the candidate

Use a clean source checkpoint. `forge version` reports the build's configured version; the OCI labels record the source commit and version. A local candidate build is:

```sh
export FORGE_VERSION=0.1.0-rc.2
export FORGE_REVISION=$(git rev-parse HEAD)
docker compose build
./scripts/verify.sh
python3 scripts/compose-smoke.py --project forge-phase7-release-check --no-build --cleanup
```

Run the sustained or accelerated soak using the same harness:

```sh
FORGE_CONTROLLER_IMAGE=forge-controller:local FORGE_WORKER_IMAGE=forge-worker:local \
  python3 scripts/compose-soak.py --project forge-soak-release --port 18880 \
  --duration-seconds 86400 --interval-seconds 300 --output /absolute/private/path/forge-soak
```

The sustained run uses only deterministic fixture tasks and no model calls. Each cycle submits competing jobs on two worker lanes, verifies duplicate submissions return the same job, checks same-repository attempts do not overlap, rotates rate-limit/check-failure/idle-timeout/cancellation/graceful restart/abrupt worker recovery scenarios, independently hashes proof manifests, checks worker checkout cleanup and captures resource samples. It records progress in `status.json`, append-only admissions, terminal proof and resource ledgers, and a final `summary.json`. A suspended host or an observation gap over 180 seconds fails the run. After the configured duration and at least six cycles, it restarts the controller again and verifies every proof hash. The CI run uses a short duration with all six fault scenarios. The default long run uses approximately five-minute cycles and a disk free-space floor. The test project must be unused and the output directory must be dedicated. Keep the host powered, awake and Docker running until the result is recorded. An interrupted run is incomplete and should be repeated with a new project/output directory.

The manually dispatched [release candidate workflow](https://github.com/Torontostartupcoach/forge-agent/actions/workflows/release-candidate.yml) builds native AMD64 and ARM64 images and validates their OCI manifest, config and layer digests, source/revision labels and UID. It scans the full Git history and tracked build context, runs Trivy image vulnerability, secret and license scans, creates CycloneDX SBOMs and checks fresh installation and cold restore. Reports are retained as CI artifacts for seven days. Fixable high/critical vulnerabilities and secret findings are release blockers; unfixable advisories and third-party license obligations are recorded for review. The candidate workflow does not publish registry tags. OCI archives are used inside the build runner and removed after the inspection; their verified digest receipts and scan reports are retained. A subsequent release build must repeat the image scans and verify the final published digest because Debian security package updates can change an otherwise identical source build.

## Release checklist

| Acceptance | Evidence required |
| --- | --- |
| AC-01–04 | Standard CI build, unit, approval, duplicate submission and parallel worker checks |
| AC-05–06 | Docker restart/lease recovery and bounded fault tests, redacted checks, soak ledger |
| AC-07 | Approved native free OpenCode live proof showing zero spend, budget rejection and unknown-usage tests |
| AC-08 | Authenticated dashboard/API submit, pause/resume, cancellation, proof download |
| AC-09–10 | Non-root controller/worker, isolated mounts, private transport, clean Compose install, proof and cold restore |
| AC-11 | Actual 86,400-second or longer successful synthetic soak with no lost/duplicate jobs and all fault scenarios |
| AC-12 | Both native candidate builds, OCI receipts, SBOM/license and secret/vulnerability reports, public image pull/fresh install after approval |

Review the actual final soak summary, source/image version, checks, scan findings and license notices. Obtain operator approval before publishing the first public release. Keep the public release draft and registry publication separate from the candidate workflow.

## Publish only after approval

1. Create the reviewed `v0.1.0` tag and stable build using version `0.1.0` and the exact reviewed commit. Build native AMD64 and ARM64 controller and worker images, repeat the candidate scans and preserve manifest/config digests and SBOMs for the exact output. Publish the scanned platform manifests to GHCR, then create the multi-platform tags referencing those manifests. The intended package paths are `ghcr.io/torontostartupcoach/forge-controller:0.1.0` and `ghcr.io/torontostartupcoach/forge-worker:0.1.0`.
2. Set each package's visibility to public and verify anonymous pull on a clean runner with no registry credentials. Run a fresh `docker compose up -d --no-build --wait` using `FORGE_CONTROLLER_IMAGE` and `FORGE_WORKER_IMAGE` set to the published digests. Verify health, completed fixture proof, restart and cold restore on disposable volumes.
3. Create the public GitHub release with the reviewed changelog, version, source commit, container digests, installation and rollback guide, proof summary, SBOM/license receipts and security-reporting instructions. Verify the GitHub release tag, package visibility and manifest contents independently.

All earlier CI and live-model test evidence is reproducible from `scripts/verify.sh`, `scripts/compose-smoke.py`, the soak harness, and the public CI runs. See [Docker operations](DOCKER.md), [model execution](OPENCODE.md), and [security reporting](../SECURITY.md).
