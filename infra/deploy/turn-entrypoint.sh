#!/bin/sh
set -eu

realm=${REMOTE_TURN_HOST:?set REMOTE_TURN_HOST}
external=${REMOTE_TURN_EXTERNAL_IP:-}
secret=$(cat /run/secrets/turn-secret)
case "$realm" in
    *[!a-zA-Z0-9.-]*) printf '%s\n' 'TURN host must be a DNS name.' >&2; exit 1 ;;
esac
case "$external" in
    *[!0-9a-fA-F.:/]*) printf '%s\n' 'Invalid TURN external IP mapping.' >&2; exit 1 ;;
esac
case "$secret" in
    *[!a-zA-Z0-9_-]*) printf '%s\n' 'TURN secret must be unpadded Base64url.' >&2; exit 1 ;;
esac
if [ "${#secret}" -ne 43 ]; then
    printf '%s\n' 'TURN secret must encode 32 bytes.' >&2
    exit 1
fi

umask 077
config=$(mktemp /tmp/remote-turn.XXXXXXXX)
sed '/^realm=/d; /^static-auth-secret=/d' /etc/remote/turnserver.conf > "$config"
printf '\nrealm=%s\nstatic-auth-secret=%s\n' "$realm" "$secret" >> "$config"
if [ -n "$external" ]; then
    printf 'external-ip=%s\n' "$external" >> "$config"
fi
exec turnserver -c "$config" --pidfile /tmp/turnserver.pid --userdb /tmp/turndb --log-file stdout --simple-log
