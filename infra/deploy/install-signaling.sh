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

if ! getent passwd remote >/dev/null; then
  useradd --system --user-group --home-dir /var/lib/remote --shell /usr/sbin/nologin remote
fi
if [[ "$(getent passwd remote | cut -d: -f6,7)" != '/var/lib/remote:/usr/sbin/nologin' ]]; then
  printf '%s\n' 'Existing remote user does not match the signaling service.' >&2
  exit 1
fi
install -d -o remote -g remote -m 0700 /var/lib/remote
install -d -g remote -m 0750 /etc/remote /etc/remote/tls /etc/remote/secrets

if [[ ! -e /etc/remote/tls/server.pem && ! -e /etc/remote/tls/server-key.pem ]]; then
  umask 077
  openssl req -x509 -newkey ec -pkeyopt ec_paramgen_curve:P-256 -nodes -sha256 -days 30 \
    -subj "/CN=$public_ip" -addext "subjectAltName=IP:$public_ip" \
    -keyout /etc/remote/tls/server-key.pem -out /etc/remote/tls/server.pem
  chgrp remote /etc/remote/tls/server-key.pem /etc/remote/tls/server.pem
  chmod 0640 /etc/remote/tls/server-key.pem
  chmod 0644 /etc/remote/tls/server.pem
elif [[ ! -r /etc/remote/tls/server.pem || ! -r /etc/remote/tls/server-key.pem ]]; then
  printf '%s\n' 'Both signaling TLS files must already exist, or neither.' >&2
  exit 1
fi

if [[ ! -e /etc/remote/signaling.env ]]; then
  umask 027
  for name in enrollment-token signup-token turn-secret; do
    path=/etc/remote/secrets/$name
    if [[ ! -e "$path" ]]; then
      openssl rand -base64 32 | tr '+/' '-_' | tr -d '=' > "$path"
      chgrp remote "$path"
      chmod 0640 "$path"
    fi
  done
  cat > /etc/remote/signaling.env <<'EOF'
REMOTE_ENROLLMENT_TOKEN_FILE=/etc/remote/secrets/enrollment-token
REMOTE_SIGNUP_TOKEN_FILE=/etc/remote/secrets/signup-token
EOF
fi

staged=$(mktemp /usr/local/bin/.remote-signaling.XXXXXXXX)
trap 'rm -f -- "$staged"' EXIT
install -m 0755 "$binary" "$staged"
mv -f -- "$staged" /usr/local/bin/remote-signaling
install -m 0644 "$source_dir/remote-signaling.service" /etc/systemd/system/remote-signaling.service
systemctl daemon-reload
systemctl enable remote-signaling.service
systemctl restart remote-signaling.service
openssl x509 -in /etc/remote/tls/server.pem -noout -fingerprint -sha256
