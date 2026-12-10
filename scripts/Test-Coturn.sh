#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/.."

turnserver=${ROMATE_TEST_TURNSERVER:-turnserver}
case "$turnserver" in
  */*) turnserver=$(realpath "$turnserver") ;;
esac
port=${ROMATE_TEST_COTURN_PORT:-34780}
tls_port=${ROMATE_TEST_COTURN_TLS_PORT:-53490}
temp=$(mktemp -d "${TMPDIR:-/tmp}/romate-coturn.XXXXXXXX")
pid=''
cleanup() {
  if [[ -n "$pid" ]]; then
    kill "$pid" 2>/dev/null || true
    wait "$pid" 2>/dev/null || true
  fi
  if [[ -d "$temp" && "$(basename "$temp")" == romate-coturn.* ]]; then
    rm -rf -- "$temp"
  fi
}
trap cleanup EXIT

openssl req -x509 -newkey rsa:2048 -nodes -days 1 -sha256 -subj '/CN=Romate Coturn test CA' \
  -addext 'basicConstraints=critical,CA:TRUE' -addext 'keyUsage=critical,keyCertSign,cRLSign' \
  -keyout "$temp/ca-key.pem" -out "$temp/ca.pem" 2>"$temp/openssl.log"
openssl req -new -newkey rsa:2048 -nodes -subj '/CN=127.0.0.1' \
  -keyout "$temp/key.pem" -out "$temp/request.pem" 2>>"$temp/openssl.log"
printf '%s\n' 'subjectAltName=IP:127.0.0.1' 'extendedKeyUsage=serverAuth' > "$temp/extensions"
openssl x509 -req -days 1 -sha256 -in "$temp/request.pem" -CA "$temp/ca.pem" -CAkey "$temp/ca-key.pem" \
  -CAcreateserial -extfile "$temp/extensions" -out "$temp/cert.pem" 2>>"$temp/openssl.log"
export ROMATE_TEST_TURN_SECRET
ROMATE_TEST_TURN_SECRET=$(openssl rand -base64 32 | tr '+/' '-_' | tr -d '=\n')
umask 077
cat > "$temp/turn.conf" <<EOF
listening-ip=127.0.0.1
relay-ip=127.0.0.1
listening-port=$port
tls-listening-port=$tls_port
min-port=51900
max-port=51979
realm=romate-coturn-test
cert=$temp/cert.pem
pkey=$temp/key.pem
pidfile=$temp/turn.pid
log-file=stdout
simple-log
fingerprint
use-auth-secret
static-auth-secret=$ROMATE_TEST_TURN_SECRET
allow-loopback-peers
no-tcp-relay
no-multicast-peers
no-cli
no-dtls
EOF

"$turnserver" -c "$temp/turn.conf" >"$temp/server.log" 2>&1 &
pid=$!
ready=false
for _ in {1..20}; do
  if ! kill -0 "$pid" 2>/dev/null; then break; fi
  if timeout 2 openssl s_client -brief -verify_return_error -verify_ip 127.0.0.1 \
      -CAfile "$temp/ca.pem" -connect "127.0.0.1:$tls_port" </dev/null >"$temp/client.log" 2>&1; then
    ready=true
    break
  fi
  sleep 0.2
done
if [[ "$ready" != true ]]; then
  cat "$temp/client.log" 2>/dev/null || true
  grep -Ei 'error|failed|TLS listener|TLS listening' "$temp/server.log" || true
  printf '%s\n' 'Coturn did not open a trusted TLS listener.' >&2
  exit 1
fi

export SSL_CERT_FILE="$temp/ca.pem" SSL_CERT_DIR="$temp/no-system-roots"
export ROMATE_TEST_TURN_URLS="turn:127.0.0.1:$port?transport=udp turn:127.0.0.1:$port?transport=tcp turns:127.0.0.1:$tls_port?transport=tcp"
if [[ -n "${ROMATE_SIGNALING_TEST_BINARY:-}" ]]; then
  "$ROMATE_SIGNALING_TEST_BINARY" -test.v -test.count=1 -test.run '^TestExternalTURNRelayWebRTC$'
else
  go test -v -count=1 ./server/signaling -run '^TestExternalTURNRelayWebRTC$'
fi
