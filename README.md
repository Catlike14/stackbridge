# StackBridge

StackBridge turns a developer's skills and a goal (role, project or new stack) into a gap
analysis and a step-by-step learning path. An LLM agent adapts the path to what you already
know, and the service keeps working with rule-based fallbacks when the agent fails.
It is a single-user, self-hosted app: one Go binary (or one small Docker image) and one SQLite file.

**Stack:** Go 1.26 (standard library `net/http`, `html/template`, `log/slog`), htmx and SQLite
(`modernc.org/sqlite`), with the official Anthropic Go SDK for the API provider.

Capabilities:

1. Profile with skills, levels, home stack and daily study time.
2. Goal interpretation (catalog template or free text) into target skill levels.
3. Gap analysis between the profile and the goal, with manual overrides.
4. Versioned learning path with transfer-aware shortening or skipping of known topics.
5. Progress tracking, including progress inside a step split across days, path diff between
   versions, and an agent run log.
6. Calendar feed of the daily study sessions (download or subscribe).
7. Regenerate with AI in the background, with a progress panel.
8. Journey page with stages, a streak, milestones and history.

| Dashboard | Agent log and fault injection |
|---|---|
| ![Dashboard with an AI-adjusted learning path](docs/img/dashboard.png) | ![Agent run log with fallbacks](docs/img/agent-log.png) |

## Quick start

### From zero

A fresh clone needs no `.env` and no database: the SQLite file is created on first start, and
without an AI provider every AI feature falls back to rules (and says so in the UI).

1. Install Go 1.26+ (or use Docker, below). Optional for AI: a logged-in `claude` or `codex`
   CLI, or an API key (see [Configure AI](#configure-ai)).
2. Run `make doctor`. It checks Go, Docker, AI providers and the port, changes nothing, and
   prints the next command.
3. Run `make run` and open http://127.0.0.1:8080. If the port is taken, run
   `STACKBRIDGE_ADDR=127.0.0.1:8081 make run`.
4. Optional: run `make test smoke` to check the build on your machine. No credentials needed.

### Docker

```
cp .env.example .env        # set STACKBRIDGE_PASSWORD (required); add an API key for AI (optional)
docker compose up -d
```

Open http://localhost:8080 and sign in with `STACKBRIDGE_PASSWORD` (any user name). Compose
refuses to start while the password is empty. The compose file publishes the port on `127.0.0.1` only and keeps
data in the `stackbridge-data` volume (`/data/stackbridge.db`). The image is distroless and runs
as a non-root user. It does not contain the `claude` or `codex` CLIs, so inside Docker use an API
provider (see below). Without any provider the app runs on rule-based fallbacks.

Without compose:

```
docker build -t stackbridge .
docker run -d -p 127.0.0.1:8080:8080 -v stackbridge-data:/data --env-file .env stackbridge
```

The container listens on `:8080` (non-loopback), so it refuses to start without
`STACKBRIDGE_PASSWORD` in `.env`.

### Binary

When a version is tagged, the release workflow publishes binaries on the GitHub releases page
(linux, darwin and windows, amd64 and arm64, with `SHA256SUMS`). With no release yet, build
from source (below) or run `make release` to cross-compile them into `dist/`. Then:

```
./stackbridge_linux_amd64            # listens on 127.0.0.1:8080, creates stackbridge.db here
./stackbridge_linux_amd64 version
```

### From source

Needs Go 1.26.

```
make run     # builds and starts on 127.0.0.1:8080 with the demo profile and demo controls
make build   # bin/stackbridge only
```

`make run` seeds "Demo: PHP developer" and enables the demo banner and clock buttons. Start the
demo by clicking Regenerate on the dashboard.

## Journey

The path card on the dashboard shows a strip with your streak, minutes studied and stages
cleared, and links to the journey page.

![Journey page with stages, streak and milestones](docs/img/journey.png)

- Stages: one per skill of the path. A stage is cleared when all its steps are done or skipped.
- Streak: consecutive days with at least one study part or finished step. Best streak is kept.
- Milestones: first step, 3-day and 7-day streak, first stage cleared, halfway, finish line.
- History: path versions, finished steps, cleared stages and milestones, newest first.
- Progress inside a step: the Today card has a Done button for each session part. A step split
  across days remembers the parts you finished, so the next session continues where you stopped.

Everything comes from what you really did. Nothing is awarded for opening the app, and skipped
steps add no study time. A notice celebrates a cleared stage or a new milestone.

## Calendar

The Today card has two ways to put the study sessions in your calendar app:

1. **Add to calendar** downloads `calendar.ics` (behind the login, if you set a password).
2. **Subscribe** shows a feed link such as `/calendar/<32 hex>.ics`. Paste it into your calendar
   app to follow the plan. **New link** rotates the secret token and the old link stops working.

- The feed link is the only public route: anyone who has it can read your plan. Treat it like a
  password and rotate it if it leaks.
- Subscribing works only for calendar apps that can reach the server. A server on `127.0.0.1` is
  not reachable from a phone or a hosted calendar; use a LAN address or an HTTPS reverse proxy.
- Sessions start at the profile's study time (default 08:30, set on the profile form) in floating
  local time, so they show at that wall-clock time in any time zone. The feed has up to 60 events.

## Configure AI

AI is optional. Providers are tried in order; each is configured only when its credentials or
binary are found. `STACKBRIDGE_PROVIDERS` is `auto` (default: every configured provider, in the
table order), `none`, or a comma list such as `openai,claude`. A name listed explicitly but not
configured is skipped with a startup warning. See the current set on the `/settings` page.

| Provider | Configured when | Model |
|---|---|---|
| `anthropic` (Anthropic Messages API, structured outputs) | `ANTHROPIC_API_KEY` or `ANTHROPIC_AUTH_TOKEN` is set | `STACKBRIDGE_ANTHROPIC_MODEL` (`claude-opus-5-5`), effort `STACKBRIDGE_ANTHROPIC_EFFORT` (`low`) |
| `openai` (any OpenAI-compatible `/chat/completions`) | `OPENAI_API_KEY` or `STACKBRIDGE_OPENAI_BASE_URL` is set | `STACKBRIDGE_OPENAI_MODEL` (`gpt-5.4-mini`); base URL default `https://api.openai.com/v1` |
| `claude-cli` (alias `claude`) | `claude` is on `PATH` | `STACKBRIDGE_MODEL_CLAUDE` (`haiku`) |
| `codex-cli` (alias `codex`) | `codex` is on `PATH` | `STACKBRIDGE_MODEL_CODEX` (CLI default) |

API keys are read from the environment only. They are never logged, rendered, stored or put in
error messages; the settings page only says "configured".

### Anthropic API

```
export ANTHROPIC_API_KEY=...        # or ANTHROPIC_AUTH_TOKEN
```

StackBridge enables the `anthropic` provider only when one of these variables is set. Credentials
saved by other tools (for example a CLI login) are not detected.

### OpenAI and OpenAI-compatible servers

```
export OPENAI_API_KEY=...
```

The same provider works with Ollama, LM Studio, OpenRouter and similar servers. The server must
support `response_format` of type `json_schema`; a model that cannot follow it falls back to rules.

```
# Ollama running locally, no key needed
export STACKBRIDGE_PROVIDERS=openai
export STACKBRIDGE_OPENAI_BASE_URL=http://localhost:11434/v1
export STACKBRIDGE_OPENAI_MODEL=llama3.1
```

From Docker, reach a server on the host with `http://host.docker.internal:11434/v1` (on Linux add
`extra_hosts: ["host.docker.internal:host-gateway"]` to the compose service).

### Use your existing Claude or ChatGPT subscription

Run StackBridge on the host (binary or source, not Docker) next to the logged-in `claude` and/or
`codex` CLI. StackBridge calls them headlessly, so no API key is needed.

```
claude        # log in once
codex login   # log in once
./stackbridge
```

### Other settings

| Variable | Default | Meaning |
|---|---|---|
| `STACKBRIDGE_ADDR` | `127.0.0.1:8080` (`:8080` in Docker) | Listen address (flag `-addr`) |
| `STACKBRIDGE_DB` | `stackbridge.db` (`/data/stackbridge.db` in Docker) | SQLite file (flag `-db`) |
| `STACKBRIDGE_PASSWORD` | unset | Turns on the single-user login (required by `compose.yaml`) |
| `STACKBRIDGE_ALLOW_NO_AUTH` | unset | `1` allows a non-loopback address without a password |
| `STACKBRIDGE_COOKIE_SECURE` | unset | `1` marks the session cookie `Secure` (behind TLS) |
| `STACKBRIDGE_AI_ATTEMPT_TIMEOUT` | `30s` | Timeout of one provider attempt |
| `STACKBRIDGE_AI_DEADLINE` | `60s` | Timeout of one agent call, across attempts |
| `STACKBRIDGE_AI_MAX_CONCURRENT` | `2` | AI calls in flight; others wait |
| `STACKBRIDGE_LOG_FORMAT` | `text` | `text` or `json` |
| `STACKBRIDGE_LOG_LEVEL` | `info` | `info` or `debug` |
| `STACKBRIDGE_DEMO` | unset | `1` enables the demo banner, the simulated clock and fault controls |
| `STACKBRIDGE_FAULT_INJECTION` | unset | `1` enables fault controls without the demo |
| `STACKBRIDGE_LLM_FAULT` | none | Initial injected fault: `error`, `timeout` or `garbage`; needs `STACKBRIDGE_DEMO=1` or `STACKBRIDGE_FAULT_INJECTION=1`, else startup fails |

Boolean variables accept `1`, `true`, `0`, `false` or empty (case-insensitive); any other value
stops the server at startup and names the variable. The HTTP write timeout is derived from the
AI deadline: `max(120 s, 2 x deadline + 30 s)`.

Flags: `-seed` creates the demo profile if missing; `-seed-only` seeds and exits.
Subcommands: `stackbridge [serve]`, `backup`, `version`, `healthcheck`.

## Security

- Default listen address is `127.0.0.1:8080`: only your machine can connect.
- Set `STACKBRIDGE_PASSWORD` to turn on a login (an HMAC-signed `HttpOnly`, `SameSite=Lax`
  session cookie, 30 days). The JSON API accepts the same cookie or HTTP Basic auth with any
  user name and that password. Changing the password signs everyone out. Failed logins are
  rate limited per client address.
- Listening on a non-loopback address without a password refuses to start, unless
  `STACKBRIDGE_ALLOW_NO_AUTH=1`. Use that only when something else protects the port.
- State-changing requests from other origins are rejected (cross-origin protection), and every
  response carries a strict Content-Security-Policy (no inline script or style) and other
  security headers.
- StackBridge has no built-in TLS. Over plain HTTP on a LAN or any non-loopback address, the
  password and the session cookie can be sniffed by anyone on the network path. Serve it behind
  an HTTPS reverse proxy and set `STACKBRIDGE_COOKIE_SECURE=1`; the server logs a warning at
  startup when a password is set, the address is not loopback and the cookie is not `Secure`.
  The login limiter sees the proxy's address for every client, so add rate limiting at the proxy.

  Minimal Caddy example (automatic HTTPS):

  ```
  stackbridge.example.com {
      reverse_proxy 127.0.0.1:8080
  }
  ```
- Fault injection and the demo clock are off unless `STACKBRIDGE_DEMO=1` or
  `STACKBRIDGE_FAULT_INJECTION=1`.
- It is a single-user app: there are no accounts and no per-user separation.

See [SECURITY.md](SECURITY.md) to report a vulnerability.

## AI-generated topics

For a gap skill that has no curriculum, Regenerate (with an AI provider) asks the model for a
short list of topics, validates them (https-only resources, strict shape) and stores them per
skill. Such steps carry an "AI topic" badge, and their links show the hostname they point to.
Topic keys are derived from the content, so the same topic keeps the same key. Without AI, or
when the call fails, the path uses generic steps. Reset a skill's stored topics with
`DELETE /api/v1/skills/{id}/topics`. Coach cards are generated on request with a POST, not a GET.
If the provider rejects the credentials (HTTP 401 or 403), the dashboard says "AI provider
rejected the credentials, check Settings".

In the web UI, Regenerate with AI runs in the background: a "The AI is working..." panel polls
the job and swaps in the new path when it ends, so you can wait or come back later. Rules-only
Regenerate, the form without JavaScript and the JSON API (`POST /api/v1/profiles/{id}/path`)
stay synchronous.

## Backups and upgrades

The whole state is one SQLite file.

```
stackbridge backup ./backup.db                            # consistent copy (VACUUM INTO)
docker compose exec stackbridge /stackbridge backup /data/backup.db
```

`backup` opens the source read-only (it never migrates it), writes to a temporary file next to
the destination and publishes it atomically. It refuses to overwrite an existing file. Upgrades run numbered migrations when the app
starts, so an older database is upgraded in place: stop the app, back up, start the new version.
A profile can also be exported as JSON (`format_version` 1), imported again, or deleted from the
profile page and the API. An import keeps progress, the study log and the latest path, but the
path version history starts again at v1.

## JSON API

With `STACKBRIDGE_PASSWORD` set, add `-u :PASSWORD` (any user name) to each `curl`.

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

# log minutes inside a step (a part of a split step); the step turns done at 0 remaining
curl -X POST localhost:8080/api/v1/profiles/1/steps/<step-key>/progress \
  -H 'Content-Type: application/json' -d '{"minutes":10}'

# agent run log
curl localhost:8080/api/v1/agent/runs

# export one profile, import it, delete it
curl localhost:8080/api/v1/profiles/1/export > profile.json
curl -X POST localhost:8080/api/v1/profiles/import -H 'Content-Type: application/json' -d @profile.json
curl -X DELETE localhost:8080/api/v1/profiles/1

# configured providers (no secrets) and health
curl localhost:8080/api/v1/providers
curl localhost:8080/healthz
```

## Architecture

```
cmd/stackbridge   wiring, config, subcommands, graceful shutdown
internal/web      HTTP: html/template + htmx pages, JSON API /api/v1, auth, headers
internal/app      use-cases shared by HTML and JSON handlers
internal/advisor  AI features (goal, transfer, debate, coach, topics) + rule fallbacks
internal/agent    provider chain; Anthropic API, OpenAI-compatible and claude/codex CLI providers; registry; faults
internal/store    SQLite, embedded migrations, versioned paths, completions, backup
internal/calendar  RFC 5545 calendar feed writer (pure)
internal/journey  stages, streak, milestones and history (pure)
internal/path     path building, progress, diff, reorder, schedule (pure)
internal/gap      gap analysis (pure)
internal/catalog  embedded goals, curriculum, transfer tables (pure)
internal/profile  profile domain types and validation (pure)
internal/skillgraph  embedded skill graph (pure)
```

Dependencies point down: handlers stay thin and call `app.Service`. Go 1.26 and the standard
library; the only runtime dependencies are `modernc.org/sqlite` (pure Go, no cgo) and the
Anthropic Go SDK.

## How the AI fails gracefully

- Provider chain: providers are tried in order; each gets one retry for transient errors;
  timeouts, invalid output (including output over 1 MiB) and permanent errors such as "not
  logged in" go straight to the next provider.
- Timeouts: 30 s per attempt, 60 s per agent call (configurable), and the parent request cancels the chain.
- Validation guardrails: every answer must match a strict JSON schema and pass domain checks
  (a skip needs evidence from a related known skill, otherwise it is halved into a shortening;
  a shortening must be shorter; a reorder must keep open prerequisites first; an answer without
  its required fields is invalid). Invalid output counts as a failure.
- Rule fallback: on any failure the advisor uses deterministic rules, so the user always gets
  a usable path, with a badge that says why AI was not used.
- Agent log: every attempt is stored (feature, provider, outcome, error class, latency) and
  shown on the `/agent` page and at `/api/v1/agent/runs`.
- Fault injection: with `STACKBRIDGE_DEMO=1` or `STACKBRIDGE_FAULT_INJECTION=1`, set `error`, `timeout` or `garbage` on the agent page (or
  `STACKBRIDGE_LLM_FAULT`) to watch the fallback happen. Faults only affect the LLM provider chain; with no provider
  configured the AI features already run on rule-based fallbacks.

## Development

| Command | What |
|---|---|
| `make test` | unit tests |
| `make race` | tests with the race detector |
| `make lint` | gofmt check, `go vet`, staticcheck |
| `make run` | build and run with the demo seed and demo controls |
| `make smoke` | end-to-end smoke test without an LLM |
| `make integration` | live calls to configured providers (`claude` CLI, `ANTHROPIC_API_KEY`, `OPENAI_API_KEY`); skipped without credentials |
| `make docker` | build the Docker image |
| `make release` | cross-compile binaries and `SHA256SUMS` into `dist/` |

See [AGENTS.md](AGENTS.md) for conventions, [CHANGELOG.md](CHANGELOG.md) for releases and
`.worklog/README.md` for the decision log. Licensed under the [MIT License](LICENSE).
