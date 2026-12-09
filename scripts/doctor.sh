#!/usr/bin/env bash
# doctor.sh checks what this machine needs to build and run StackBridge and
# prints the next command. It changes nothing and never prints secret values.
set -u

ok=0
pass() { printf '  ok    %s\n' "$1"; }
warn() { printf '  note  %s\n' "$1"; }
fail() { printf '  FAIL  %s\n' "$1"; ok=1; }
has() { command -v "$1" >/dev/null 2>&1; }

echo "StackBridge doctor"
echo
echo "Build from source:"
if has go; then
	v=$(go env GOVERSION 2>/dev/null | sed 's/^go//')
	major=${v%%.*}
	rest=${v#*.}
	minor=${rest%%.*}
	if [ "${major:-0}" -gt 1 ] || { [ "${major:-0}" -eq 1 ] && [ "${minor:-0}" -ge 26 ]; }; then
		pass "Go $v"
	else
		fail "Go $v found, 1.26 or newer needed (https://go.dev/dl/)"
	fi
else
	fail "Go not found; install Go 1.26+ (https://go.dev/dl/) or use Docker"
fi
has make && pass "make" || fail "make not found"

echo
echo "Docker (optional):"
if has docker; then
	pass "docker"
	if [ -f .env ]; then
		pass ".env present (compose reads STACKBRIDGE_PASSWORD from it)"
	else
		warn "no .env: for Docker run 'cp .env.example .env' and set STACKBRIDGE_PASSWORD"
	fi
else
	warn "docker not found (only needed for the Docker quick start)"
fi

echo
echo "AI providers (optional; without any, AI features use rule-based fallbacks):"
found=0
for v in ANTHROPIC_API_KEY ANTHROPIC_AUTH_TOKEN OPENAI_API_KEY STACKBRIDGE_OPENAI_BASE_URL; do
	if [ -n "${!v:-}" ]; then pass "$v is set"; found=1; fi
done
if has claude; then pass "claude CLI on PATH (log in once with 'claude')"; found=1; fi
if has codex; then pass "codex CLI on PATH (log in once with 'codex')"; found=1; fi
[ "$found" -eq 1 ] || warn "no provider found; see 'Configure AI' in README.md"

echo
echo "Listen address:"
addr=${STACKBRIDGE_ADDR:-127.0.0.1:8080}
port=${addr##*:}
next="make run    then open http://${addr}"
if (exec 3<>"/dev/tcp/127.0.0.1/$port") 2>/dev/null; then
	warn "port $port is in use; pick another one with STACKBRIDGE_ADDR"
	next="STACKBRIDGE_ADDR=127.0.0.1:8081 make run    then open http://127.0.0.1:8081"
else
	pass "port $port is free"
fi

echo
echo "Data: the SQLite file (${STACKBRIDGE_DB:-stackbridge.db}) is created on first start; no setup needed."
echo
if [ "$ok" -eq 0 ]; then
	echo "Next: $next"
else
	echo "Fix the FAIL lines above, or use the Docker quick start."
fi
exit "$ok"
