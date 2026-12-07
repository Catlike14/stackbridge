# Changelog

All notable changes to this project are documented here. The format follows
[Keep a Changelog](https://keepachangelog.com/en/1.1.0/) and the project uses
[Semantic Versioning](https://semver.org/).

## [Unreleased] - 0.2.0 self-hosting release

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

### Changed

- The default listen address is `127.0.0.1:8080`; a non-loopback address without a password
  refuses to start unless `STACKBRIDGE_ALLOW_NO_AUTH=1`.
- Default AI timeouts are 30 s per attempt and 60 s per call; the server write timeout is 120 s.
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
