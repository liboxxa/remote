#!/usr/bin/env bash
set -euo pipefail

if [[ "$EUID" -ne 0 || $# -ne 4 || ! "$2" =~ ^[a-f0-9]{64}$ ]]; then
  printf '%s\n' 'Usage: sudo bash install-turn.sh <verified Coturn OCI rootfs tar.gz> <archive SHA-256> <public IPv4> <local IPv4>' >&2
  exit 2
fi
archive=$(realpath "$1")
public_ip=$3
local_ip=$4
source_dir=$(cd "$(dirname "$0")" && pwd)
python3 -c 'import ipaddress,sys; [ipaddress.IPv4Address(value) for value in sys.argv[1:]]' "$public_ip" "$local_ip"
actual_digest=$(sha256sum "$archive")
[[ "${actual_digest%% *}" == "$2" ]] || { printf '%s\n' 'Coturn rootfs archive hash mismatch.' >&2; exit 1; }
[[ -s /etc/romate/secrets/turn-secret ]] || { printf '%s\n' 'Install signaling before TURN.' >&2; exit 1; }

if ! getent passwd romate-turn >/dev/null; then
  useradd --system --user-group --home-dir /nonexistent --shell /usr/sbin/nologin romate-turn
fi
if [[ "$(getent passwd romate-turn | cut -d: -f6,7)" != '/nonexistent:/usr/sbin/nologin' ]]; then
  printf '%s\n' 'Existing romate-turn user does not match the relay service.' >&2
  exit 1
fi
install -d -m 0755 /opt/romate-turn
rootfs="/opt/romate-turn/$2"
if [[ ! -e "$rootfs" ]]; then
  staged=$(mktemp -d /opt/romate-turn/.rootfs.XXXXXXXX)
  tar --extract --gzip --file "$archive" --directory "$staged" --no-same-owner --no-same-permissions
  [[ -x "$staged/usr/bin/turnserver" ]]
  install -d -m 0755 "$staged/etc/romate-turn" "$staged/tmp"
  chmod 0755 "$staged"
  mv -- "$staged" "$rootfs"
fi
link=$(mktemp /opt/romate-turn/.current.XXXXXXXX)
rm -- "$link"
ln -s -- "$rootfs" "$link"
mv -Tf -- "$link" /opt/romate-turn/rootfs

umask 077
install -d -g romate-turn -m 0750 /etc/romate-turn
if [[ ! -e /etc/romate-turn/server.pem && ! -e /etc/romate-turn/server-key.pem ]]; then
  openssl req -x509 -newkey ec -pkeyopt ec_paramgen_curve:P-256 -nodes -sha256 -days 30 \
    -subj "/CN=$public_ip" -addext "subjectAltName=IP:$public_ip" \
    -keyout /etc/romate-turn/server-key.pem -out /etc/romate-turn/server.pem
  chgrp romate-turn /etc/romate-turn/server*.pem
  chmod 0640 /etc/romate-turn/server*.pem
elif [[ ! -s /etc/romate-turn/server.pem || ! -s /etc/romate-turn/server-key.pem ]]; then
  printf '%s\n' 'Both relay TLS files must already exist, or neither.' >&2
  exit 1
fi
secret=$(cat /etc/romate/secrets/turn-secret)
[[ "$secret" =~ ^[a-zA-Z0-9_-]{43}$ ]] || { printf '%s\n' 'Invalid TURN secret.' >&2; exit 1; }
config=$(mktemp /etc/romate-turn/.turnserver.XXXXXXXX)
trap 'rm -f -- "$config"' EXIT
sed '/^realm=/d; /^cert=/d; /^pkey=/d; /^static-auth-secret=/d' "$source_dir/turnserver.conf.example" > "$config"
printf '\nrealm=%s\nlistening-ip=%s\nrelay-ip=%s\nexternal-ip=%s/%s\n' \
  "$public_ip" "$local_ip" "$local_ip" "$public_ip" "$local_ip" >> "$config"
printf 'cert=/etc/romate-turn/server.pem\npkey=/etc/romate-turn/server-key.pem\nstatic-auth-secret=%s\n' "$secret" >> "$config"
unset secret
chgrp romate-turn "$config"
chmod 0640 "$config"
mv -f -- "$config" /etc/romate-turn/turnserver.conf
# systemd 255 无法把末级符号链接用作 RootDirectory。保留只读隔离并固定到校验过的镜像目录。
unit=$(mktemp /etc/systemd/system/.romate-turn.XXXXXXXX)
trap 'rm -f -- "$unit"' EXIT
sed "s|^RootDirectory=/opt/romate-turn/rootfs$|RootDirectory=$rootfs|" "$source_dir/romate-turn.service" > "$unit"
grep -Fxq "RootDirectory=$rootfs" "$unit"
chmod 0644 "$unit"
mv -f -- "$unit" /etc/systemd/system/romate-turn.service
systemctl daemon-reload
systemctl enable romate-turn.service
systemctl restart romate-turn.service
