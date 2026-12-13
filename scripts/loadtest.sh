#!/usr/bin/env bash
# Start the stack, drive it through nginx, print the load generator and nginx log summaries, stop the stack.
# Needs Docker and Go. Usage: scripts/loadtest.sh [seconds]
set -euo pipefail
cd "$(dirname "$0")/.."
secs="${1:-8}"
compose="docker compose -f deploy/compose.yaml"
trap '$compose down -v >/dev/null 2>&1' EXIT
$compose up -d --build >/dev/null
for _ in $(seq 1 30); do curl -fs http://127.0.0.1:18088/v1/ad?country=DE\&device=tv\&user=1 >/dev/null 2>&1 && break; sleep 1; done
go run ./cmd/loadgen -url http://127.0.0.1:18088 -c 64 -d "${secs}s"
$compose exec -T nginx cat /var/log/nginx/access.log </dev/null | python3 tools/logreport.py
