#!/usr/bin/env bash
# Starts a built image in the two ways docs/install.md describes: on its own,
# with an empty volume, and with the config in a mounted folder, as the Compose
# example has it. Each time it must turn healthy, answer from outside the
# container, run as user 10001, write where its files belong and stop cleanly.
#   check-image.sh IMAGE
set -euo pipefail

image="$1"
container=bap-image-check
folder="$(mktemp -d)"

finish() {
  status=$?
  if [ "$status" -ne 0 ]; then
    docker logs "$container" || true
  fi
  docker rm --force --volumes "$container" > /dev/null 2>&1 || true
  exit "$status"
}
trap finish EXIT

fail() {
  echo "::error::$1"
  exit 1
}

# check NAME FILES [docker run options]: the program writes FILES itself.
check() {
  echo "== $1"
  files="$2"
  shift 2
  docker run --detach --name "$container" --publish 127.0.0.1::15580 "$@" "$image" > /dev/null

  # The image's own HEALTHCHECK.
  health=starting
  for _ in $(seq 60); do
    health="$(docker inspect --format '{{.State.Health.Status}}' "$container")"
    if [ "$health" != starting ]; then break; fi
    sleep 1
  done
  [ "$health" = healthy ] || fail "the container is $health, not healthy"

  address="$(docker port "$container" 15580/tcp)"
  curl --fail --silent --show-error --max-time 10 "http://$address/healthz" ||
    fail "/healthz does not answer on the published port"

  user="$(docker exec "$container" stat -c %u:%g /proc/1)"
  [ "$user" = 10001:10001 ] || fail "the program runs as $user, not 10001:10001"

  for file in $files; do
    docker exec "$container" test -s "$file" || fail "the program did not write $file"
  done
  for file in LICENSE THIRD_PARTY_LICENSES.txt THIRD_PARTY_DATA.md; do
    docker exec "$container" test -r "/usr/share/licenses/better-acars-processor/$file" || fail "the image has no $file"
  done

  docker stop "$container" > /dev/null
  code="$(docker inspect --format '{{.State.ExitCode}}' "$container")"
  [ "$code" = 0 ] || fail "the program stopped with code $code, not 0"
  docker rm --volumes "$container" > /dev/null
}

check "on its own, with an empty volume" /data/setup-code.txt

# The two hosts of the example are not there: their names stay on this machine.
# The database is only made when the example config was read.
cp examples/config.yaml "$folder/config.yaml"
sudo chown -R 10001:10001 "$folder"
check "with the config in a mounted folder" "/config/setup-code.txt /data/messages.db" \
  --volume "$folder:/config" \
  --env ACARS_PROCESSOR_CONFIG=/config/config.yaml \
  --env DISCORD_WEBHOOK= \
  --env REFERENCE_GEOLOCATION=35.00000,-40.00000 \
  --add-host acars_router:127.0.0.1 \
  --add-host tar1090:127.0.0.1
