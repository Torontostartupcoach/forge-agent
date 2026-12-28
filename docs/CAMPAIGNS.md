# Native community build campaigns

Forge can prepare a six-project starter backlog, persist an immutable approved campaign, submit one project at a time through its existing live queue, verify each task against embedded acceptance contracts and produce a checksummed source archive from the accepted Git checkpoint. A project with a failed acceptance or source-package check is blocked; independent pending projects remain eligible. Explicit prerequisites must be accepted before dispatch. Projects in a campaign use separate registered Git repositories; additional groups in one repository belong in the same plan and inherit its verified checkpoint.

## Prepare and approve

Use a fresh deployment and retain its controller-data and approved-sources volumes. Enable exclusive lane recovery on the controller and live workers by setting `FORGE_AUTO_RECOVER=1` before Compose startup. The dedicated lane filesystem lock proves the previous trusted worker no longer owns its lane; an expired lease can then be released and fenced. Recovery of known zero-cost usage requeues the same job. Unresolved usage blocks the job while other work can continue. Legacy and synthetic lanes retain explicit operator recovery.

The worker requires the selected signed-out native OpenCode free route. Verify the live catalog before admission. A host installation needs Python 3.12+ (including safe tar extraction), Git and the Gitleaks scanner available to the controller. Docker workers use pinned Python 3.13 from Debian and the pinned OpenCode CLI.

```sh
export FORGE_AUTO_RECOVER=1
docker compose up -d --wait
# Start the host-side packager before resuming the campaign (see below).
docker compose exec -T controller forge queue pause
docker compose exec -T controller forge campaign prepare /sources/community-builds-v1 opencode/deepseek-v4.1-flash-free > campaign-draft.json
```

The draft is **unapproved**. Review the six generated repository identities and exact base SHAs, free budgets, guides and immutable check commands. Edit only the top-level approval to true after review, then submit it inside the controller using a private temporary file or the authenticated API. Example for local CLI with the same data directory:

```sh
forge campaign create campaign-approved.json
forge campaign list
forge queue resume
forge campaign status <campaign-id>
```

The CLI and authenticated HTTP API support create, list and status; the existing operator dashboard shows campaign progress, model usage, proof/job and package links. The native controller reconciles the campaign once per second. A stable admission key makes submission and admission recording replayable after a controller crash. Upgrade only after clean shutdown and backup. No external heartbeat advances a campaign.

## Contracts and output

The six bundled source guides and independent Python checks are in [the campaign packs](../internal/campaignpacks/packs/). The starter contains only guide and license; the acceptance fixture is carried in the immutable plan, executed from a trusted Python command, and uses a temporary installation extracted from the staged Git tree. CLI, HTTP and actual headless Chromium form workflows run against separate temporary SQLite databases. The browser check uses ChromeDriver to select each operation, populate its form, click submit and verify the visible JSON response. Final regression runs earlier checks again. Tests written by the coding agent may supplement those independent checks.

The controller reconstructs the final verified commit from its durable Git object pack, checks ancestry and archives only its source. It rejects unsafe archive paths/symlinks and scanner override files, requires README/LICENSE/app.py, scans the extracted package with Gitleaks using trusted configuration, and generates a pinned Python Docker Compose deployment tar containing the verified app under app/, INSTALL.md, Dockerfile and compose.yaml, then stores the bundle under its SHA-256 with a downloadable receipt and CycloneDX source-file inventory. The embedded contracts also validate static imports against Python standard library and local modules; third-party dependency manifests require a separate approved runtime profile. Missing scanner or failed scan blocks package acceptance. The campaign status records source commit, proof and package digest and usage. Download with `forge artifact <job-id> <package-hash> > project.tar` and independently hash the result. No publication occurs.

The current profile produces a Python-standard-library Compose deployment bundle and verifies actual Chromium interactions with the fresh staged installation. Extract the tar into a new directory and run docker compose up -d --build --wait. The included Dockerfile pins the Python base image by digest; Compose publishes only on loopback and persists SQLite in the state volume. New built-in campaigns require a Docker deployment receipt from the host packager before acceptance, including actual image ID and successful container restart. Runtime vulnerability assessment, publication, arbitrary runtime profiles and independent multi-model rerouting remain separate release gates; no successful 24-hour trial is claimed here. A settled or unused free-model reservation can resume safely, but an interrupted unknown request remains blocked. Existing per-job wall-time budget still applies. The campaign separately records observed controller time with separate active/building, packaging and waiting counters, excludes long observation gaps and marks the duration target reached; it can finish earlier when all projects are accepted.

Do not start a qualification run until the actual deployment and selected free route have been validated, the candidate plans and fixtures approved, and the agreed remaining release gates resolved.

## Native host deployment verifier

Run the Forge host packager alongside the Compose stack (Python 3.12+ and Docker Compose required). Keep the operator credential in a protected file, and use a private persistent state directory. The coding worker has no access to this credential or Docker socket.

```sh
umask 077
mkdir -p "$HOME/.forge-packager"
docker compose exec -T controller cat /data/operator.token > "$HOME/.forge-packager/operator.token"
python3 scripts/campaign-packager.py --url http://127.0.0.1:8090 \
  --token-file "$HOME/.forge-packager/operator.token" --state-dir "$HOME/.forge-packager"
```

Run this process under the host service manager for unattended operation. The controller holds the project in deployment_pending after source verification. The packager retrieves the content-addressed bundle, verifies its digest and safe member paths, then builds and starts it under a deterministic isolated Compose project, with networking and published ports disabled. It requires health checks and an observed restart, removes only the test application's temporary containers and volume, and records the matching package digest and actual Docker image ID through the authenticated Forge API. Three unsuccessful deployment attempts block that project; other independent projects can proceed. The receipt is replay-safe and stored in the controller database. The application image is local to the Docker host; the portable deployment tar is available as a Forge artifact. No registry publication occurs.
