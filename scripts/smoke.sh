#!/usr/bin/env bash
# End-to-end smoke test without an LLM: seed, regenerate (rule fallback),
# mark a step done, check the agent log. Usage: scripts/smoke.sh <binary>
set -euo pipefail

bin=${1:?usage: smoke.sh <binary>}
port=${SMOKE_PORT:-18080}
base="http://127.0.0.1:${port}"
dir=$(mktemp -d)
pid=""

cleanup() {
	if [ -n "$pid" ]; then
		kill "$pid" 2>/dev/null || true
		wait "$pid" 2>/dev/null || true
	fi
	rm -rf "$dir"
}
trap cleanup EXIT

STACKBRIDGE_PROVIDERS=none STACKBRIDGE_ADDR="127.0.0.1:${port}" \
	STACKBRIDGE_DB="$dir/smoke.db" "$bin" -seed >"$dir/server.log" 2>&1 &
pid=$!

ready=""
for _ in $(seq 1 100); do
	if curl -fsS -o /dev/null "$base/" 2>/dev/null; then
		ready=1
		break
	fi
	sleep 0.1
done
if [ -z "$ready" ]; then
	echo "server did not become ready" >&2
	cat "$dir/server.log" >&2
	exit 1
fi

profiles=$(curl -fsS "$base/api/v1/profiles")
if command -v jq >/dev/null 2>&1; then
	id=$(printf '%s' "$profiles" | jq -r '.[0].id')
else
	id=$(printf '%s' "$profiles" | grep -o '"id":[0-9]*' | head -1 | sed 's/[^0-9]//g')
fi
case "$id" in
'' | null | *[!0-9]*)
	echo "no seeded profile found: $profiles" >&2
	exit 1
	;;
esac

regen=$(curl -fsS -X POST -H 'Content-Type: application/json' \
	-d '{"base":0,"ai":true}' "$base/api/v1/profiles/${id}/path")
if ! printf '%s' "$regen" | grep -q '"fallback"'; then
	echo "expected a fallback in: $regen" >&2
	exit 1
fi
if command -v jq >/dev/null 2>&1; then
	key=$(printf '%s' "$regen" | jq -r '.path.steps[0].key')
else
	key=$(printf '%s' "$regen" | grep -o '"key":"[^"]*"' | head -1 | sed 's/"key":"\(.*\)"/\1/')
fi
if [ -z "$key" ] || [ "$key" = null ]; then
	echo "path has no steps: $regen" >&2
	exit 1
fi

code=$(curl -sS -o /dev/null -w '%{http_code}' -X PUT -H 'Content-Type: application/json' \
	-d '{"status":"done"}' "$base/api/v1/profiles/${id}/steps/${key}")
if [ "$code" != 204 ]; then
	echo "marking step done returned HTTP $code" >&2
	exit 1
fi

if ! curl -fsS "$base/agent" | grep -qi 'fallback'; then
	echo "/agent does not list a fallback run" >&2
	exit 1
fi

echo "SMOKE OK"
