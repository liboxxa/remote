#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/.."

image=${REMOTE_SIGNAL_IMAGE:-remote/signaling:local}
platform=${REMOTE_DOCKER_ARCH:-amd64}
case "$platform" in
  amd64|arm64) ;;
  *) printf '%s\n' 'REMOTE_DOCKER_ARCH must be amd64 or arm64.' >&2; exit 1 ;;
esac

temp=$(mktemp -d "${TMPDIR:-/tmp}/remote-image.XXXXXXXX")
cleanup() {
  if [[ -d "$temp" && "$(basename "$temp")" == remote-image.* ]]; then
    rm -rf -- "$temp"
  fi
}
trap cleanup EXIT

CGO_ENABLED=0 GOOS=linux GOARCH="$platform" go build -trimpath -o "$temp/remote-signaling" ./cmd/remote-signaling
docker build --platform "linux/$platform" --tag "$image" -f infra/deploy/Dockerfile.signaling "$temp"
