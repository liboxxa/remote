#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/.."

image=${ROMATE_SIGNAL_IMAGE:-romate/signaling:local}
platform=${ROMATE_DOCKER_ARCH:-amd64}
case "$platform" in
  amd64|arm64) ;;
  *) printf '%s\n' 'ROMATE_DOCKER_ARCH must be amd64 or arm64.' >&2; exit 1 ;;
esac

temp=$(mktemp -d "${TMPDIR:-/tmp}/romate-image.XXXXXXXX")
cleanup() {
  if [[ -d "$temp" && "$(basename "$temp")" == romate-image.* ]]; then
    rm -rf -- "$temp"
  fi
}
trap cleanup EXIT

CGO_ENABLED=0 GOOS=linux GOARCH="$platform" go build -trimpath -o "$temp/romate-signaling" ./cmd/romate-signaling
docker build --platform "linux/$platform" --tag "$image" -f infra/deploy/Dockerfile.signaling "$temp"
