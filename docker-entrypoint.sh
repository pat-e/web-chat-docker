#!/bin/sh
set -eu

: "${PUID:=1000}" "${PGID:=1000}" "${UMASK:=002}" "${TZ:=UTC}" "${DATA_DIR:=/data}"
export TZ DATA_DIR
umask "$UMASK"

# Started with "user:" in Compose or "docker run --user": no rights to change.
if [ "$(id -u)" != 0 ]; then
    exec /usr/local/bin/webchat
fi

mkdir -p "$DATA_DIR"
# Only what has another owner, so a large uploads folder does not slow the start.
find "$DATA_DIR" \( ! -user "$PUID" -o ! -group "$PGID" \) -exec chown -h "$PUID:$PGID" {} +

exec su-exec "$PUID:$PGID" /usr/local/bin/webchat
