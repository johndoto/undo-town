#!/bin/sh
# Bakes a ready-made town into the demo image (run by Dockerfile.demo, as the
# user "town"). A container started from the image copies it and carries on,
# so a cold start doesn't wait for initdb, the tables or the first snapshot.
set -eu
FRESH=/town/fresh
SOCKET=/town/run
export DATABASE_URL="postgres://town@/town?host=$SOCKET"
export HISTORY_DIR="$FRESH/history"

# Only the Unix socket may log in (trust: it can only be reached from inside
# the container); TCP is refused even if it is ever switched on.
initdb -D "$FRESH/pg" -U town --auth-local=trust --auth-host=reject \
	--encoding=UTF8 --locale-provider=builtin --builtin-locale=C.UTF-8
cat /etc/undo-town/postgresql.conf >> "$FRESH/pg/postgresql.conf"

pg_ctl -D "$FRESH/pg" -w start
createdb -h "$SOCKET" -U town town
undo-town bake
pg_ctl -D "$FRESH/pg" -m fast -w stop
du -sh "$FRESH/pg" "$FRESH/history"
