# StackBridge

StackBridge turns a developer's skills and a goal (role, project or new stack) into a gap
analysis and a step-by-step learning path. An LLM agent adapts the path to what you already
know, and the service keeps working with rule-based fallbacks when the agent fails.

Capabilities:

1. Profile with skills, levels, home stack and daily study time.
2. Goal interpretation (catalog template or free text) into target skill levels.
3. Gap analysis between the profile and the goal, with manual overrides.
4. Versioned learning path with transfer-aware shortening or skipping of known topics.
5. Progress tracking, path diff between versions, and an agent run log.

| Dashboard | Agent log and fault injection |
|---|---|
| ![Dashboard with an AI-adjusted learning path](docs/img/dashboard.png) | ![Agent run log with fallbacks](docs/img/agent-log.png) |

## Stack

Go 1.26, standard library `net/http` + `html/template` + htmx, SQLite via `modernc.org/sqlite`
(pure Go, no cgo).

## Requirements

- Go 1.26.
- Optional: the `claude` or `codex` CLI, installed and logged in. The service shells out to
  them headlessly. Without them it runs entirely on rule-based fallbacks.

## Quick start

```
make run
```

Open http://localhost:8080. `make run` builds the binary and starts it with a demo profile
("Demo: PHP developer") and the demo clock buttons. The fault controls on the agent page are always available. The demo starts by
clicking Regenerate on the dashboard.

## Configuration

| Variable | Default | Meaning |
|---|---|---|
| `STACKBRIDGE_ADDR` | `:8080` | Listen address (flag `-addr`) |
| `STACKBRIDGE_DB` | `stackbridge.db` | SQLite file (flag `-db`) |
| `STACKBRIDGE_PROVIDERS` | `claude,codex` | Ordered provider list; `none` disables the LLM |
| `STACKBRIDGE_MODEL_CLAUDE` | `haiku` | Model passed to the `claude` CLI |
| `STACKBRIDGE_MODEL_CODEX` | CLI default | Model passed to the `codex` CLI |
| `STACKBRIDGE_LLM_FAULT` | none | Initial injected fault: `error`, `timeout` or `garbage` |
| `STACKBRIDGE_DEMO` | unset | `1` enables the demo banner and the simulated clock ("Next day") |

Flags: `-seed` creates the demo profile if missing; `-seed-only` seeds and exits.

## JSON API

```
# list profiles and skills
curl localhost:8080/api/v1/profiles
curl 'localhost:8080/api/v1/skills?q=go'

# set a goal from a catalog template
curl -X PUT localhost:8080/api/v1/profiles/1/goal \
  -H 'Content-Type: application/json' \
  -d '{"template_id":"go-backend","kind":"stack","text":"Go backend developer"}'

# gaps, then build the path (base = current version, 0 for the first)
curl localhost:8080/api/v1/profiles/1/gaps
curl -X POST localhost:8080/api/v1/profiles/1/path \
  -H 'Content-Type: application/json' -d '{"base":0,"ai":true}'

# mark a step done (status: todo, done, skipped)
curl -X PUT localhost:8080/api/v1/profiles/1/steps/<step-key> \
  -H 'Content-Type: application/json' -d '{"status":"done"}'

# agent run log
curl localhost:8080/api/v1/agent/runs
```

## Architecture

```
cmd/stackbridge   wiring, flags, graceful shutdown
internal/web      HTTP: html/template + htmx pages, JSON API /api/v1
internal/app      use-cases shared by HTML and JSON handlers
internal/advisor  AI features (goal, transfer, debate, coach) + rule fallbacks
internal/agent    LLM provider chain, claude/codex CLI providers, faults, run log types
internal/store    SQLite, versioned paths, completions
internal/path     path building, progress, diff, reorder, schedule (pure)
internal/gap      gap analysis (pure)
internal/catalog  embedded goals, curriculum, transfer tables (pure)
internal/profile  profile domain types and validation (pure)
internal/skillgraph  embedded skill graph (pure)
```

Dependencies point down: handlers stay thin and call `app.Service`.

## How the AI fails gracefully

- Provider chain: providers are tried in order; each gets one retry for transient errors;
  timeouts, invalid output (including output over 1 MiB) and permanent errors such as "not
  logged in" go straight to the next provider.
- Timeouts: 25 s per attempt, 45 s per agent call, and the parent request cancels the chain.
- Validation guardrails: every answer must match a strict JSON schema and pass domain checks
  (a skip needs evidence from a related known skill, otherwise it is halved into a shortening;
  a shortening must be shorter; a reorder must keep open prerequisites first; an answer without
  its required fields is invalid). Invalid output counts as a failure.
- Rule fallback: on any failure the advisor uses deterministic rules, so the user always gets
  a usable path, with a badge that says why AI was not used.
- Agent log: every attempt is stored (feature, provider, outcome, error class, latency) and
  shown on the `/agent` page and at `/api/v1/agent/runs`.
- Fault injection: always available, set `error`, `timeout` or `garbage` on the agent page (or
  `STACKBRIDGE_LLM_FAULT`) to watch the fallback happen. Faults only affect the LLM provider chain; with no provider
  installed the AI features already run on rule-based fallbacks.

## Development

| Command | What |
|---|---|
| `make test` | unit tests |
| `make race` | tests with the race detector |
| `make lint` | gofmt check, `go vet`, staticcheck |
| `make smoke` | end-to-end smoke test without an LLM |
| `make integration` | one live call to the `claude` CLI (needs it logged in) |
