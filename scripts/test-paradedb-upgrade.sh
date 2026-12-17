#!/usr/bin/env bash
# Starts the released 0.8.0 ParadeDB all-in-one image (pg_search 0.26.6) on an
# empty volume, builds a BM25 index, then starts the given image on the same
# volume and checks that the extension was updated and the index still answers.
#
#   scripts/test-paradedb-upgrade.sh <new image>
set -euo pipefail

new="${1:?usage: $0 <new image>}"
old="ragmux/ragmux:0.8.0-paradedb@sha256:3de964f40a64bfcab62c6d8e3bbf6e9f7609bbb8b994f2c89371ff557daab4c6"
name="ragmux-paradedb-upgrade-$$"

cleanup() {
  docker rm -f "$name" >/dev/null 2>&1 || true
  docker volume rm "$name" >/dev/null 2>&1 || true
}
trap cleanup EXIT

start() {
  docker rm -f "$name" >/dev/null 2>&1 || true
  docker run -d --name "$name" --network none -v "$name:/data" "$1" postgres-only >/dev/null
  for _ in $(seq 1 180); do
    if docker logs "$name" 2>&1 | grep -q 'postgres ready'; then return 0; fi
    if [ "$(docker inspect -f '{{.State.Running}}' "$name")" != true ]; then break; fi
    sleep 0.5
  done
  docker logs "$name"
  return 1
}
sql() { docker exec -i "$name" psql -v ON_ERROR_STOP=1 -qAt -h /var/run/postgresql -U "$1" -d ragmux 2>/dev/null; }
fail() { echo "FAIL: $*"; docker logs "$name" 2>&1 | tail -40; exit 1; }

search="SELECT count(*) FROM (SELECT paradedb.score(id) FROM upgrade_probe
  WHERE id @@@ paradedb.boolean(must => ARRAY[paradedb.term('store', 1::bigint), paradedb.match('content', 'gateway')])) s;"
version="SELECT extversion FROM pg_extension WHERE extname = 'pg_search';"
shipped="SELECT default_version FROM pg_available_extensions WHERE name = 'pg_search';"

start "$old"
sql ragmux_app <<'SQL'
CREATE TABLE upgrade_probe (id bigint PRIMARY KEY, store bigint, content text);
INSERT INTO upgrade_probe SELECT g, 1 + g % 2, CASE WHEN g % 4 = 0 THEN 'gateway ' ELSE 'other ' END || g FROM generate_series(1, 2000) g;
CREATE INDEX upgrade_probe_bm25 ON upgrade_probe USING bm25 (id, store, content) WITH (key_field = 'id');
SQL
before="$(sql postgres <<<"$version")"
[ "$(sql ragmux_app <<<"$search")" = 500 ] || fail "setup: the old image does not find 500 rows"
docker stop -t 60 "$name" >/dev/null

# Twice: the second start must find nothing left to update.
for run in first second; do
  start "$new"
  want="$(sql postgres <<<"$shipped")"
  have="$(sql postgres <<<"$version")"
  [ -n "$have" ] && [ "$have" = "$want" ] || fail "$run start: pg_search is at '$have', the image ships '$want'"
  hits="$(sql ragmux_app <<<"$search")"
  [ "$hits" = 500 ] || fail "$run start: found '$hits' rows, want 500"
  docker stop -t 60 "$name" >/dev/null
done
[ "$before" != "$have" ] || fail "nothing was upgraded, both images carry pg_search $have"
echo "OK: pg_search $before -> $have, the BM25 index answers as before"
