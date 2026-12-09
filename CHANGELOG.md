# Changelog

All notable changes to this project are documented here. The format follows
[Keep a Changelog](https://keepachangelog.com/en/1.1.0/) and the project uses
[Semantic Versioning](https://semver.org/).

## [Unreleased] - 0.3.0 journey release

### Added

- `make doctor` (`scripts/doctor.sh`): checks Go, Docker, AI providers and the port on a new
  machine, and prints the next command. README "From zero" quick start.
- Progress inside a step split across days: a Done button per session part, `done_minutes` on
  steps and `POST /api/v1/profiles/{id}/steps/{key}/progress`.
- Study log and study time per profile (default 08:30).
- Calendar feed of the study sessions: a `.ics` download and a subscribe link with a secret
  token that can be rotated. The link is the only public route.
- Regenerate with AI runs in the background in the web UI, with a polled progress panel; the
  JSON API stays synchronous.
- Journey page with stages, streak, milestones and history, a strip on the path card, and
  notices when a stage or milestone is reached.
- Profile export and import carry study time, progress and the study log (`format_version`
  stays 1; the calendar token is never exported).
- Migration 0004, `internal/calendar` and `internal/journey`.

### Changed

- A plain Done on a step with progress keeps the recorded progress.
- Today's study budget accounts for the study already done today.
- Missed days agree with the streak, and study log entries dated in the future are ignored.
- Progress updates are atomic, so concurrent requests no longer lose minutes.
- The calendar and the dashboard stay bounded for very large paths.
- HTML pages and fragments are sent with `Cache-Control: private, no-store`, and every response
  with `Referrer-Policy: no-referrer`, so the calendar token is not cached or leaked.

## [0.2.0] - self-hosting release (untagged)

### Added

- Docker image (distroless, non-root, `/data` volume, health check), `compose.yaml` and
  `.env.example`.
- Cross-compiled release binaries with `SHA256SUMS` (`make release`), a CI workflow and a
  release workflow that publishes binaries and a multi-arch image to GHCR.
- Anthropic API provider (official Go SDK, structured outputs, server-side fallbacks) and an
  OpenAI-compatible provider (OpenAI, Ollama, LM Studio, OpenRouter), next to the `claude` and
  `codex` CLI providers. Provider registry with `STACKBRIDGE_PROVIDERS=auto`, a `/settings` page
  and `/api/v1/providers`.
- Optional single-user login (`STACKBRIDGE_PASSWORD`), session cookie, HTTP Basic for the API and
  a login rate limit.
- Export and import of a profile as JSON, and profile deletion.
- AI-generated topics for gap skills without a curriculum, validated and stored per skill.
- Numbered database migrations, `stackbridge backup`, `version` and `healthcheck` subcommands,
  `/healthz`.
- AI limits (`STACKBRIDGE_AI_ATTEMPT_TIMEOUT`, `_DEADLINE`, `_MAX_CONCURRENT`), token usage in the
  agent log, and `STACKBRIDGE_LOG_FORMAT` / `STACKBRIDGE_LOG_LEVEL`.
- MIT license, `SECURITY.md` and this changelog.
- Startup warning when a password is set on a non-loopback address without
  `STACKBRIDGE_COOKIE_SECURE=1`; the README documents an HTTPS reverse proxy (Caddy example).
- `stackbridge -h` lists the subcommands; shutdown gives in-flight requests 10 s, then closes
  connections and exits 0.
- Dependency cycles among the steps of an imported profile are rejected, and completion keys must
  be known step keys.
- Coach generation moves from GET to POST; generated topic keys are content-derived (imports
  accept both `gen-<id>-<n>` and `gen-<id>-<8 hex>`); the dashboard says "AI provider rejected the
  credentials, check Settings" on 401/403, and links to generated resources show the hostname.

### Changed

- The default listen address is `127.0.0.1:8080`; a non-loopback address without a password
  refuses to start unless `STACKBRIDGE_ALLOW_NO_AUTH=1`.
- Default AI timeouts are 30 s per attempt and 60 s per call; the server write timeout is derived
  from them: `max(120 s, 2 x AI deadline + 30 s)`. AI topic generation is bounded by the AI deadline.
- `compose.yaml` requires `STACKBRIDGE_PASSWORD` and no longer sets `STACKBRIDGE_ALLOW_NO_AUTH`.
- Boolean environment variables are parsed strictly (`1`, `true`, `0`, `false`, empty); other values
  are a startup error. `STACKBRIDGE_LLM_FAULT` without fault injection or demo mode is a startup
  error.
- `stackbridge backup` opens the source read-only without migrating it and publishes the copy
  atomically (temp file, then hard link).
- `.env.example` keeps comments on their own lines (`docker --env-file` does not strip trailing ones).
- The release workflow passes the tag through an environment variable, validates it and uses
  least-privilege job permissions.
- CLI provider names are `claude-cli` and `codex-cli` (the aliases `claude` and `codex` still work).
- Fault injection controls need `STACKBRIDGE_DEMO=1` or `STACKBRIDGE_FAULT_INJECTION=1`.
- Responses carry a strict Content-Security-Policy and other security headers; cross-origin
  state-changing requests are rejected. The UI no longer uses inline scripts or styles.
- A database created by v0.1.0-hackathon upgrades in place.

## [0.1.0-hackathon]

### Added

- Profile with skills, levels and daily study time; goal interpretation; gap analysis with manual
  overrides; versioned learning path with transfer-aware shortening and skipping.
- Progress tracking, path diff, daily sessions with missed-day rescheduling and a demo clock.
- LLM agent with a provider chain over the `claude` and `codex` CLIs, strict validation,
  rule-based fallbacks, an order debate, a per-step coach, an agent run log and fault injection.
- Server-rendered UI (htmx) and JSON API under `/api/v1`.
