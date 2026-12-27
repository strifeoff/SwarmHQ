#!/bin/sh
# Update only the existing Agentum gateway. Preserve Compose overrides,
# the Caddy network namespace, and the mounted key and usage volume.
set -eu
bundle=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
cd "${1:-$HOME/Agentum-VPS}"
test "$(uname -m)" = x86_64
docker compose config -q
id=$(docker compose ps -q gateway)
test -n "$id"
tag=agentum-static-page-gateway:1
test "$(docker inspect --format '{{.Config.Image}}' "$id")" = "$tag"
previous=$(docker inspect --format '{{.Image}}' "$id")
backup="agentum-static-page-gateway:before-$(date -u +%Y%m%d%H%M%S)"
docker tag "$previous" "$backup"
echo "Rollback image: $backup"
(cd "$bundle" && sha256sum -c SHA256SUMS)
docker build --network=none --pull=false -t agentum-static-page-gateway:cloud "$bundle"
activate() {
    docker tag "$1" "$tag" &&
    docker compose up -d --no-deps --force-recreate gateway
}
healthy() {
    for attempt in 1 2 3 4 5 6 7 8 9 10; do
        if docker compose exec -T gateway /gateway -healthcheck; then return 0; fi
        sleep 2
    done
    return 1
}
if activate agentum-static-page-gateway:cloud && healthy; then
    docker compose ps gateway
    exit 0
fi
echo 'Gateway did not pass healthcheck. Restoring previous image.' >&2
activate "$backup" && healthy
exit 1
