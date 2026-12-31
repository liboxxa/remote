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
config=/etc/remote-updates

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

if ! getent passwd remote-release >/dev/null; then
  useradd --system --user-group --home-dir /srv/remote-updates --shell /usr/sbin/nologin remote-release
fi
if [[ "$(getent passwd remote-release | cut -d: -f6,7)" != '/srv/remote-updates:/usr/sbin/nologin' ]]; then
  printf '%s\n' 'Existing remote-release user does not match the update service.' >&2
  exit 1
fi
install -d -o root -g remote-release -m 0750 "$config"
install -d -o root -g remote-release -m 0750 /srv/remote-updates
if [[ ! -e "$config/tls-cert.pem" ]]; then
  install -o root -g remote-release -m 0640 -- "$cert" "$config/tls-cert.pem"
  install -o root -g remote-release -m 0640 -- "$key" "$config/tls-key.pem"
fi

staged=$(mktemp /usr/local/bin/.remote-release.XXXXXXXX)
trap 'rm -f -- "$staged"' EXIT
install -o root -g root -m 0755 -- "$binary" "$staged"
mv -f -- "$staged" /usr/local/bin/remote-release
install -o root -g root -m 0644 -- "$source_dir/remote-release.service" /etc/systemd/system/remote-release.service
systemctl daemon-reload
systemctl enable remote-release.service
systemctl restart remote-release.service
systemctl is-active remote-release.service
