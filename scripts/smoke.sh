#!/usr/bin/env bash
# End to end check through nginx: shared frequency cap across two servers, then failover.
# Usage: scripts/smoke.sh [base-url]   (compose stack from deploy/compose.yaml must be up)
set -euo pipefail
BASE="${1:-http://127.0.0.1:18088}"
fail() { echo "FAIL: $*" >&2; exit 1; }

for _ in $(seq 1 30); do curl -fs "$BASE/healthz" >/dev/null 2>&1 && curl -fs "$BASE/v1/ad?country=DE&device=tv&user=1" >/dev/null 2>&1 && break; sleep 1; done

user=$((RANDOM * 1000 + RANDOM))
premium=0
for i in 1 2 3 4 5 6; do
  body="$(curl -fs "$BASE/v1/ad?country=US&device=desktop&user=$user")"
  case "$body" in *'"campaign":1'*) premium=$((premium+1));; esac
done
[ "$premium" -eq 3 ] || fail "frequency cap is 3 across both servers, premium ad served $premium times"
echo "ok: cap of 3 held across two servers behind nginx (premium served $premium of 6)"

docker compose -f "$(dirname "$0")/../deploy/compose.yaml" stop adserve-1 >/dev/null
bad=0
for i in $(seq 1 40); do
  code="$(curl -s -o /dev/null -w '%{http_code}' "$BASE/v1/ad?country=DE&device=tv&user=$i")"
  [ "$code" = "200" ] || bad=$((bad+1))
done
[ "$bad" -eq 0 ] || fail "$bad of 40 requests failed with one server down"
echo "ok: 40 of 40 requests served with adserve-1 stopped"
