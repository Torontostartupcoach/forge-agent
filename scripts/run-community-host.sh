#!/bin/sh
# Native Forge campaign supervisor for an existing isolated Colima profile.
# Run under a service manager to resume the same controller volumes on reboot.
set -eu
umask 077
if [ "$#" -ne 3 ]; then
    echo "usage: run-community-host.sh PROFILE PORT PRIVATE_STATE_DIR" >&2
    exit 2
fi
profile=$1
port=$2
state=$3
case "$profile" in
    forge-*) ;;
    *) echo "a dedicated forge-* Colima profile is required" >&2; exit 2 ;;
esac
case "$port" in
    ''|*[!0-9]*) echo "invalid port" >&2; exit 2 ;;
esac
mkdir -p "$state"
chmod 700 "$state"
cd "$(dirname "$0")/.."
export DOCKER_CONTEXT="colima-$profile"
export FORGE_CONTROLLER_IMAGE="${FORGE_CONTROLLER_IMAGE:-forge-controller:campaign-v1}"
export FORGE_WORKER_IMAGE="${FORGE_WORKER_IMAGE:-forge-worker:campaign-v1}"
export FORGE_PORT="$port"
export FORGE_AUTO_RECOVER=1
export FORGE_WORKER_CPUS="${FORGE_WORKER_CPUS:-1.5}"
export FORGE_WORKER_MEMORY="${FORGE_WORKER_MEMORY:-1536m}"
export FORGE_FREE_MAX_STEPS="${FORGE_FREE_MAX_STEPS:-12}"
export FORGE_LANE_1_MODEL="${FORGE_LANE_1_MODEL:-opencode/deepseek-v4.1-flash-free}"
export FORGE_LANE_2_MODEL=""
if ! docker info >/dev/null 2>&1; then
    colima start "$profile" --activate=false
fi
docker image inspect "$FORGE_CONTROLLER_IMAGE" "$FORGE_WORKER_IMAGE" >/dev/null
docker compose -p forge-community-build up -d --wait --no-build --no-recreate controller worker-1
token=$(mktemp "$state/operator.XXXXXX")
trap 'rm -f "$token"' EXIT HUP INT TERM
docker compose -p forge-community-build exec -T controller cat /data/operator.token > "$token"
mv "$token" "$state/operator.token"
trap - EXIT HUP INT TERM
exec python3 scripts/campaign-packager.py --url "http://127.0.0.1:$port" --token-file "$state/operator.token" --state-dir "$state"
