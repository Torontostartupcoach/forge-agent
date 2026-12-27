# Docker deployment and restart persistence

Forge provides separate controller and worker images built from the same Go source. Compose starts one controller and two independent worker lanes. The controller holds the immutable approvals, SQLite database, operator credential and proof artifacts. Workers access the queue over separate private Unix-socket volumes with scoped credentials and lease-generation fencing. Workers never mount the controller data volume, host home directory or Docker socket.

## Clean installation

Requirements are Docker Engine/Desktop with Compose v2 or newer, Linux AMD64 or ARM64 containers, Git for cloning Forge, and adequate disk and RAM for the images and worker limits. Go 1.27.5's build image and Debian Bookworm Slim runtime are pinned by manifest digest in the Dockerfile. OpenCode 2.6.7 is installed from its checksum-pinned official Linux archive. Debian package updates are resolved by APT at build time. The controller includes Git and CA certificates. The worker includes Git, shell, curl, Python 3 and OpenCode. Repositories that need other language runtimes should use a worker image extended with their approved toolchain.

```sh
git clone https://github.com/Torontostartupcoach/forge-agent.git
cd forge-agent
docker compose build
docker compose up -d --wait
docker compose ps
```

Open `http://127.0.0.1:8090/dashboard/`. Retrieve the generated operator credential privately with `docker compose exec -T controller cat /data/operator.token` and enter it in the sign-in form. Do not share or log this value. The dashboard and API are mapped only to the host loopback interface. Container processes run as UID/GID 10001 with read-only roots, all Linux capabilities dropped, and no-new-privileges enabled. Both worker services default to the native included DeepSeek V4.1 Flash Free model without an API key. A different included free route may be assigned explicitly to either lane; its zero-price catalog and exact job allowlist still apply.

## Settings

Set environment variables in the shell or in a local Compose `.env` file. Do not commit local settings containing credentials.

| Variable | Default | Effect |
| --- | --- | --- |
| `FORGE_PORT` | `8090` | Host loopback dashboard port |
| `FORGE_LANE_1_MODEL`, `FORGE_LANE_2_MODEL` | `opencode/deepseek-v4.1-flash-free` | Exact lane model; empty enables deterministic fixture mode for that lane |
| `FORGE_FREE_MAX_STEPS` | `4` | Per-attempt native model-step bound |
| `FORGE_WORKER_CPUS` | `2.0` | CPU limit per worker |
| `FORGE_WORKER_MEMORY` | `1536m` | Worker memory limit including tmpfs |
| `FORGE_WORKSPACE_BYTES` | `1073741824` | Private disposable workspace tmpfs limit per worker |
| `FORGE_CONTROLLER_IMAGE`, `FORGE_WORKER_IMAGE` | Local image tags | Choose image tags for rollback or a custom approved worker toolchain |
| `FORGE_VERSION`, `FORGE_REVISION` | `0.1.0-dev`, `unknown` | Explicit build version and source revision labels |

The controller is limited to 1 CPU and 512 MiB. Each container has a 256-process cap, 64 MiB temporary filesystem and rotating Docker logs (three 10 MiB files). Approved task wall time, request/step count, attempts, token and spend budgets are enforced by the controller/worker contract. Proof artifacts are individually size-bounded. The persistent controller and source volumes use Docker's local volume driver; monitor the host's disk capacity and back up regularly. Portable Docker local named volumes do not enforce a total disk quota. The separate private worker networks have outbound connectivity for model and Git/dependency access; per-destination egress filtering is a deployment-specific extension.

## Register repositories and submit jobs

Public HTTPS repositories can be registered in the dashboard directly. To import a committed local trusted repository, stream a Git bundle into the dedicated source volume and clone it as the controller's unprivileged user (substitute your repository path and branch):

```sh
git -C /absolute/path/to/my-repo bundle create - --all | \
  docker compose exec -T controller sh -ec \
  'bundle=$(mktemp); trap '\''rm -f "$bundle"'\'' EXIT; cat > "$bundle"; git clone --branch main "$bundle" /sources/my-repo; git -C /sources/my-repo remote remove origin'
docker compose exec -T controller git -C /sources/my-repo rev-parse HEAD
```

Register `/sources/my-repo` in the dashboard. This copies committed Git history without exposing the host checkout or its local credentials. The approved source must be a clean Git checkout whose common Git directory also resides under `/sources`. Source repos are mounted read-only in workers. Each lease creates a fresh checkout on the worker's own bounded tmpfs; checkpoint packs and cumulative diffs are returned to the controller for durable recovery, and each processed generation workspace is reclaimed. You can also use `docker compose exec -T controller forge repo add`, `forge submit`, `forge jobs list`, `forge logs`, or `forge proof` with input files inside the controller. See [approved intake](QUEUE.md), [free OpenCode execution](OPENCODE.md), and [dashboard operation](DASHBOARD.md) for plan JSON and approval examples.

## Continuous service and recovery

```sh
docker compose ps
docker compose logs -f worker-1 worker-2
docker compose stop
docker compose up -d --wait
```

The services use `restart: unless-stopped`; the controller's health check verifies its authenticated API and lane sockets, and worker health checks verify their private transport. Docker sends graceful termination to the workers before stopping the controller. A clean interruption records a bounded retry and releases the lease. Restart reconstructs the approved base and most recent verified checkpoint, while the completed task cursor and attempt history remain in SQLite. Named volumes survive container replacement and `docker compose down` without volume removal.

An abrupt death creates an expired lease with an explicit blocked state. Verify the old worker container/process has stopped, then recover the eligible job from the dashboard or:

```sh
docker compose exec -T controller forge jobs recover <job-id> --confirm-stopped
docker compose up -d --wait
```

Recovery preserves the checkpoint and attempts. Pending or unknown live usage remains fail-closed, and an exhausted or unsafe job stays blocked. This confirmation is required for uncertain ownership, not for ordinary graceful restarts. The worker is trusted within its own container; repositories and verification commands must be operator-approved. The private worker socket is a lane registration capability, and credentials are scoped to fenced leases. Treat container shell access as trusted worker access. The controller does not receive model credentials. Free lanes run signed out; custom provider credentials require an explicit worker-only Compose override and approved route as described in [OpenCode execution](OPENCODE.md).

## Cold backup and restore

Stop the stack before backup so SQLite and content-addressed evidence are consistent. Store the archive in a private durable location, since it includes the operator token and job contents. For the default Compose project `forge-agent`:

```sh
docker compose stop
umask 077
docker run --rm --network none --entrypoint tar \
  -v forge-agent_controller-data:/data:ro forge-controller:local \
  -C /data -cf - . > forge-controller-data.tar
docker run --rm --network none --entrypoint tar \
  -v forge-agent_approved-sources:/sources:ro forge-controller:local \
  -C /sources -cf - . > forge-approved-sources.tar
docker compose up -d --wait
```

Restore into new empty volumes using a separate Compose project while keeping the original volumes available. The example uses `forge-restored`; choose a free host port when running the second stack.

```sh
docker volume create forge-restored_controller-data
docker volume create forge-restored_approved-sources
docker run --rm -i --network none --entrypoint tar \
  -v forge-restored_controller-data:/data forge-controller:local \
  -C /data -xf - < forge-controller-data.tar
docker run --rm -i --network none --entrypoint tar \
  -v forge-restored_approved-sources:/sources forge-controller:local \
  -C /sources -xf - < forge-approved-sources.tar
FORGE_PORT=8091 docker compose -p forge-restored up -d --wait
FORGE_PORT=8091 docker compose -p forge-restored exec -T controller forge proof <job-id>
```

For an upgrade, pause admission, stop the stack, take a cold backup, and retain the current image tags or digests. Rebuild from the selected reviewed Git checkpoint and start. Verify health, queue state and existing proof hashes before resuming. If rollback is necessary, select the prior image tags and use the pre-upgrade backup in fresh volumes if a schema downgrade is incompatible. Do not remove original data volumes until restore verification is complete.

## Reproduce the deployment checks

```sh
python3 scripts/compose-smoke.py --cleanup
```

This creates a dedicated disposable Compose project, uses only fixture models, verifies non-root services, private data volumes and out-of-root repository denial, starts two simultaneous verified jobs, stops every container during a second task, restarts and restores the existing checkpoint, kills a worker and recovers after confirming it stopped, restarts the controller, verifies exact proof hashes and restores an independent volume. It then removes only its disposable test resources when `--cleanup` is supplied. Choose an unused port with `--port` if needed. The native Linux ARM64 Docker deployment also completed a real included DeepSeek Flash Free coding task, recording 7,029 tokens at $0.00 and a verified proof. The CI matrix builds and runs the deterministic smoke on native Linux AMD64 and ARM64 [GitHub-hosted runners](https://docs.github.com/en/actions/reference/runners/github-hosted-runners). The [release readiness guide](RELEASE.md) documents the sustained 24-hour soak and candidate image checks.
