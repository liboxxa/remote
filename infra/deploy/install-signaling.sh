#!/usr/bin/env bash
set -euo pipefail

if [[ "$EUID" -ne 0 || $# -ne 2 ]]; then
  printf '%s\n' 'Usage: sudo bash install-signaling.sh <Linux binary> <public IPv4>' >&2
  exit 2
fi
binary=$(realpath "$1")
public_ip=$2
python3 -c 'import ipaddress,sys; ipaddress.IPv4Address(sys.argv[1])' "$public_ip"
source_dir=$(cd "$(dirname "$0")" && pwd)

if ! getent passwd romate >/dev/null; then
  useradd --system --user-group --home-dir /var/lib/romate --shell /usr/sbin/nologin romate
fi
if [[ "$(getent passwd romate | cut -d: -f6,7)" != '/var/lib/romate:/usr/sbin/nologin' ]]; then
  printf '%s\n' 'Existing romate user does not match the signaling service.' >&2
  exit 1
fi
install -d -o romate -g romate -m 0700 /var/lib/romate
install -d -g romate -m 0750 /etc/romate /etc/romate/tls /etc/romate/secrets

if [[ ! -e /etc/romate/tls/server.pem && ! -e /etc/romate/tls/server-key.pem ]]; then
  umask 077
  openssl req -x509 -newkey ec -pkeyopt ec_paramgen_curve:P-256 -nodes -sha256 -days 30 \
    -subj "/CN=$public_ip" -addext "subjectAltName=IP:$public_ip" \
    -keyout /etc/romate/tls/server-key.pem -out /etc/romate/tls/server.pem
  chgrp romate /etc/romate/tls/server-key.pem /etc/romate/tls/server.pem
  chmod 0640 /etc/romate/tls/server-key.pem
  chmod 0644 /etc/romate/tls/server.pem
elif [[ ! -r /etc/romate/tls/server.pem || ! -r /etc/romate/tls/server-key.pem ]]; then
  printf '%s\n' 'Both signaling TLS files must already exist, or neither.' >&2
  exit 1
fi

if [[ ! -e /etc/romate/signaling.env ]]; then
  umask 027
  for name in enrollment-token signup-token turn-secret; do
    path=/etc/romate/secrets/$name
    if [[ ! -e "$path" ]]; then
      openssl rand -base64 32 | tr '+/' '-_' | tr -d '=' > "$path"
      chgrp romate "$path"
      chmod 0640 "$path"
    fi
  done
  cat > /etc/romate/signaling.env <<'EOF'
ROMATE_ENROLLMENT_TOKEN_FILE=/etc/romate/secrets/enrollment-token
ROMATE_SIGNUP_TOKEN_FILE=/etc/romate/secrets/signup-token
EOF
fi

staged=$(mktemp /usr/local/bin/.romate-signaling.XXXXXXXX)
trap 'rm -f -- "$staged"' EXIT
install -m 0755 "$binary" "$staged"
mv -f -- "$staged" /usr/local/bin/romate-signaling
install -m 0644 "$source_dir/romate-signaling.service" /etc/systemd/system/romate-signaling.service
systemctl daemon-reload
systemctl enable romate-signaling.service
systemctl restart romate-signaling.service
openssl x509 -in /etc/romate/tls/server.pem -noout -fingerprint -sha256
