#!/usr/bin/env bash
set -euo pipefail

if [[ "$EUID" -ne 0 || $# -ne 3 ]]; then
  printf '%s\n' 'Usage: sudo bash install-updates.sh <Linux binary> <TLS certificate PEM> <TLS key PEM>' >&2
  exit 2
fi
binary=$(realpath -- "$1")
cert=$(realpath -- "$2")
key=$(realpath -- "$3")
source_dir=$(cd "$(dirname "$0")" && pwd)
config=/etc/romate-updates

if [[ ! -f "$binary" || ! -x "$binary" ]]; then
  printf '%s\n' 'The Linux update binary must be an executable file.' >&2
  exit 1
fi
openssl x509 -in "$cert" -noout -checkend 60
certificate_key=$(openssl x509 -in "$cert" -noout -pubkey | openssl pkey -pubin -outform DER | sha256sum)
private_key=$(openssl pkey -in "$key" -passin pass: -pubout -outform DER | sha256sum)
if [[ "$certificate_key" != "$private_key" ]]; then
  printf '%s\n' 'The update TLS certificate and key do not match.' >&2
  exit 1
fi
if [[ -e "$config/tls-cert.pem" || -e "$config/tls-key.pem" ]]; then
  if ! cmp -s -- "$cert" "$config/tls-cert.pem" || ! cmp -s -- "$key" "$config/tls-key.pem"; then
    printf '%s\n' 'Existing update TLS files differ. Use the certificate renewal procedure.' >&2
    exit 1
  fi
fi

if ! getent passwd romate-release >/dev/null; then
  useradd --system --user-group --home-dir /srv/romate-updates --shell /usr/sbin/nologin romate-release
fi
if [[ "$(getent passwd romate-release | cut -d: -f6,7)" != '/srv/romate-updates:/usr/sbin/nologin' ]]; then
  printf '%s\n' 'Existing romate-release user does not match the update service.' >&2
  exit 1
fi
install -d -o root -g romate-release -m 0750 "$config"
install -d -o root -g romate-release -m 0750 /srv/romate-updates
if [[ ! -e "$config/tls-cert.pem" ]]; then
  install -o root -g romate-release -m 0640 -- "$cert" "$config/tls-cert.pem"
  install -o root -g romate-release -m 0640 -- "$key" "$config/tls-key.pem"
fi

staged=$(mktemp /usr/local/bin/.romate-release.XXXXXXXX)
trap 'rm -f -- "$staged"' EXIT
install -o root -g root -m 0755 -- "$binary" "$staged"
mv -f -- "$staged" /usr/local/bin/romate-release
install -o root -g root -m 0644 -- "$source_dir/romate-release.service" /etc/systemd/system/romate-release.service
systemctl daemon-reload
systemctl enable romate-release.service
systemctl restart romate-release.service
systemctl is-active romate-release.service
