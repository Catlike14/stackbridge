# Work log

Decisions that shaped StackBridge, and why. Each decision is linked to its commits with a
`Decision: Dn` trailer (`git log --grep="Decision: D3" --oneline`).

## About your build

| | |
|---|---|
| Stack you built in | Go 1.26 (stdlib `net/http`, `html/template`, `log/slog`) + htmx + SQLite (`modernc.org/sqlite`) |
| Interface (API, CLI, UI, other) | Web UI (server-rendered, htmx) and JSON API `/api/v1` |
| Coding agent(s) and model(s) | Claude Code: Opus 5.5 orchestrating, Sonnet 5.5 subagents implementing plan tasks; Codex CLI for adversarial design review |
| LLM used in the agent feature | Claude Haiku 5.5 via headless `claude -p`, Codex CLI as second provider, rule-based fallback |
| Extensions built, if any | "Skip what you know" transfer analysis; order debate with the agent; 20-minute daily sessions with missed-day rescheduling and a demo clock; per-step AI coach; agent run log with live fault injection; JSON API mirroring the UI |

## Decisions

### D1. Build in Go, out of Java / Kotlin / Go

- **When:** day 4
- **Area:** architecture
- **Context:** Medium distance offered Java, Kotlin or Go; none is my home stack. Judges score how idiomatic the code is.
- **Options considered:** Kotlin + Ktor; Java + Spring Boot; Go.
- **Choice:** Go.
- **Why:** "idiomatic Go" is a narrow, well-documented target (stdlib, explicit errors, small interfaces), so it is easier to hit and to verify than idiomatic Kotlin or Spring. Fast builds and a single binary also help with a short deadline. Trade-off: more hand-written code than a framework gives.
- **Agent's role:** The agent compared the three against this challenge's scoring rules; its recommendation was checked against them and kept.
- **Commits:** `585e741`
- **Looking back:** Same choice. The stdlib covered everything (routing, templates, slog, embed), and the task reviewers kept catching non-idiomatic spots early.

### D2. Stdlib HTTP + html/template + htmx, no framework, no SPA

- **When:** day 4
- **Area:** interface
- **Context:** The demo video needs a UI; the judges read the Go code.
- **Options considered:** chi/echo + templ; JSON API + React SPA; stdlib `net/http` (Go 1.22 routing patterns) + `html/template` + vendored htmx.
- **Choice:** stdlib + htmx, with a JSON API that shares the same use-cases.
- **Why:** zero framework idioms to get wrong, no JS build chain, works offline. Trade-off: hand-written templates.
- **Agent's role:** Proposed by the agent; the design also requires the UI to work without JS (303 redirects).
- **Commits:** `022ee26`, `17b1875`, `c9c24cd`
- **Looking back:** Same. htmx kept the UI to a few templates. With more time I would split the dashboard into smaller pages; it is long.

### D3. LLM through headless CLIs behind a provider chain, with rule-based fallback

- **When:** day 4
- **Area:** agent setup
- **Context:** The first version targets logged-in Claude Code and Codex CLIs rather than an API key. Judges score how the agent feature behaves when an LLM call fails.
- **Options considered:** Anthropic API key (not available); local Ollama (weak output, slow setup); shelling out to `claude -p` / `codex exec` with JSON Schema structured output.
- **Choice:** `Completer` interface; chain claude → codex with per-attempt and total timeouts, one retry, domain validation of every answer, then a deterministic fallback. Every call goes to an agent run log; fault injection (error / timeout / garbage) can be switched on in the UI.
- **Why:** real LLM work on the subscription, and failure is a normal path rather than an exception. Trade-off: the service must run on the host where the CLIs are logged in, and a CLI call has higher latency than the API.
- **Agent's role:** The agent verified the CLI flags and output envelope on the installed versions before planning. A Codex adversarial review pushed timeouts down (25 s/45 s) and added guardrails on "skip" advice.
- **Commits:** `a8bf5e5`, `9682c60`, `a1f4a5e`, `0d243ab`, `9caa524`, `ed8a5ac`, `390502a`
- **Looking back:** Same. The most valuable work was the guardrails: reviews found answers that were valid JSON but bad advice (shortening without evidence, a fallback claiming a fake dependency). I'd add an API-key provider for people without the CLIs.

### D4. SQLite with versioned paths and completions kept apart from versions

- **When:** day 4
- **Area:** data
- **Context:** "Progress check" must say what happens when the path changes; progress must never be lost.
- **Options considered:** JSON file; Postgres in Docker; SQLite (pure-Go driver).
- **Choice:** SQLite; every regeneration or accepted reorder is a new path version; completions are stored per (profile, step key), outside the versions; saving checks the base version (optimistic locking).
- **Why:** a diff between versions is easy to show; removing and re-adding a gap keeps done steps; a slow AI answer can't overwrite newer edits. Trade-off: a slightly more complex schema.
- **Agent's role:** The Codex review flagged the missing identity model; the agent redesigned around stable step keys.
- **Commits:** `510d623`, `064fc03`, `ed8a5ac`
- **Looking back:** Same. Keeping completions outside versions made 'what happens if the path changes' simple. Version checks needed a second guard: gap edits during a slow AI call are now detected too.

### D5. Run on the host, no Docker

- **When:** day 4
- **Area:** tooling
- **Context:** Docker was considered for running the app and its tooling.
- **Options considered:** Docker Compose for app and tooling; native Go toolchain.
- **Choice:** native. `make run` is the only command needed.
- **Why:** a container would not see the host's logged-in `claude`/`codex` CLIs, so the agent feature would always fall back. Trade-off: the reviewer needs Go installed.
- **Agent's role:** Raised by the agent when choosing the LLM integration.
- **Commits:** `585e741`, `886557a`, `b88df88`
- **Looking back:** Reversed for v0.2 by D9 and D10: the CLIs answer in 3–15 s, which shapes the UX, and a container image can't see them, so the image ships with API-key providers and the CLIs stay a host-only option.

### D6. A small curriculum layer on top of the skill graph

- **When:** day 4
- **Area:** data
- **Context:** `skills.json` is a shallow taxonomy: one "Golang" node, no levels, durations or prerequisites. A path of one step per skill would be useless.
- **Options considered:** one step per skill; let the LLM invent all steps; a curated, embedded curriculum (topics per skill with level, minutes, prerequisites) and generic level steps for other skills.
- **Choice:** gaps are graph skills; steps are curriculum topics (or generic "reach level N" steps). A transfer table gives the rule-based "skip what you know" fallback.
- **Why:** the path stays deterministic and testable without an LLM, and the LLM only adjusts it, inside guardrails. Trade-off: curriculum covers only the demo-relevant skills.
- **Agent's role:** A builder-check subagent found the granularity gap in the first design; the orchestrator added this layer.
- **Commits:** `94dd418`, `d6fd172`
- **Looking back:** Same. Curriculum covers Go, REST, SQL, PostgreSQL, Docker, Microservices and Kubernetes; other skills fall back to generic level steps. Next step: let the agent propose topics for those, inside the same validation.

### D7. Daily sessions that absorb missed days instead of a fixed calendar

- **When:** day 4
- **Area:** architecture
- **Context:** The brief suggests "a path that fits into the 20 minutes before standup and still works after a day you missed".
- **Options considered:** store a fixed calendar per path and mark missed sessions red; recompute sessions from "today" on every view, splitting long steps across days.
- **Choice:** `path.Schedule` is a pure function of (open steps, daily budget, last activity, now, planned finish). It fills today's session first, splits long steps into parts, and reports missed days and how many days the finish date slipped.
- **Why:** nothing to migrate when the path changes, trivially testable with an injected clock, and a demo can "skip a day" by moving the clock. Trade-off: no history of past sessions.
- **Agent's role:** The agent proposed the pure function, with greedy filling added (a session is always full) so a 20-minute slot is never half empty.
- **Commits:** `3e75e8c`, `84b139a`, `51cd059`, `91b4226`, `390502a`
- **Looking back:** Same. Time zones bit us once (UTC storage vs local display); the fix was to normalise inside the pure function and test mixed zones.

### D8. An agent that argues about the order, bounded by prerequisites

- **When:** day 4
- **Area:** agent setup
- **Context:** The brief suggests "an agent that argues with you about the order of the steps".
- **Options considered:** free-form chat; the model returns a verdict, either defend (with reasons) or reorder (a full permutation of open steps), validated against prerequisites.
- **Choice:** verdict + message + order, strictly validated (a permutation, prerequisites first, an identical order becomes "defend"). The user must accept a reorder; accepting saves a new path version with a diff.
- **Why:** the model can disagree with the user, but it cannot produce an order that breaks the curriculum. When it fails, the rule fallback cites a real prerequisite pair or says the order follows gap priority. Trade-off: less conversational than a chat.
- **Agent's role:** A task reviewer caught the first fallback claiming dependencies that didn't exist; the agent fixed it to cite only real prerequisite pairs.
- **Commits:** `84b139a`, `48457e6`
- **Looking back:** Same. A live run shows the agent pushing back with real prerequisites instead of agreeing with the user.

## Self-hosting release (v0.2.0)

### D9. Ship as a Docker image and release binaries

- **When:** before submission
- **Area:** tooling
- **Context:** D5 chose "run on the host" because a container could not see the logged-in CLIs. To let others run StackBridge, it needs a one-command install that works without Go.
- **Options considered:** source-only install; one static binary per platform; a Docker image; a Helm chart or a hosted service.
- **Choice:** both a static binary (linux, darwin, windows × amd64, arm64, with `SHA256SUMS`) and a distroless non-root image with a `/data` volume and a built-in `healthcheck` subcommand. `compose.yaml` binds the host port to loopback. CI runs `make lint test race smoke`; a tag builds the release and a multi-arch image on GHCR. MIT license, `SECURITY.md`, `CHANGELOG.md`.
- **Why:** pure-Go SQLite means `CGO_ENABLED=0` and a tiny image without libc, and one binary is the whole product. Trade-off: the image has no `claude` or `codex` CLI, so it needs an API provider (D10).
- **Agent's role:** The agent wrote the Dockerfile, workflows and docs; the claims in the README were checked against the code (for example which environment variables each provider reads).
- **Commits:** the packaging commit with trailer `Decision: D9`
- **Looking back:** Not yet released; the image and binaries were built and smoke-tested locally.

### D10. API providers next to the CLIs

- **When:** before submission
- **Area:** agent setup
- **Context:** D3 only used headless CLIs, which cannot run in a container and need a subscription login.
- **Options considered:** only the Anthropic API; only an OpenAI-compatible API; both plus the existing CLIs.
- **Choice:** an `anthropic` provider on the official Go SDK (structured outputs, server-side fallbacks, SDK retries off) and an `openai` provider over stdlib `net/http` for any OpenAI-compatible server (OpenAI, Ollama, LM Studio, OpenRouter) with strict `json_schema`. A registry builds the chain from `STACKBRIDGE_PROVIDERS` (`auto` by default, `none`, or a list) and enables a provider only when its key or binary is present. Keys come from the environment only and are never logged or rendered.
- **Why:** it keeps the D3 chain, retries, validation and fallbacks unchanged and adds more ways to fail well. Trade-off: a second runtime dependency (the SDK) and a provider matrix to document.
- **Agent's role:** Reviewers pushed for permanent-versus-retryable error classes and a test that no key can leak into logs, pages or errors.
- **Commits:** `25b3bcf`, `584dd40`, `302a69a`, `2072eb3`, `c1c6dba`, `1d42930`, `64ba925`
- **Looking back:** The Anthropic SDK can also read saved profiles, but the registry only checks the environment so that "configured" is predictable.

### D11. Optional single-user login, loopback by default, CSP and CSRF

- **When:** before submission
- **Area:** security
- **Context:** v0.1 had no auth. A self-hosted container is one `-p` flag away from the LAN.
- **Options considered:** accounts and roles; a reverse-proxy-only story; one optional password plus a safe default.
- **Choice:** `STACKBRIDGE_PASSWORD` enables an HMAC-signed session cookie and Basic auth for the API; the default listen address is `127.0.0.1:8080`, and a non-loopback address without a password refuses to start unless `STACKBRIDGE_ALLOW_NO_AUTH=1`. Cross-origin protection from `net/http`, a strict CSP (no inline script or style) and fault injection only behind a flag. A login limiter keyed by client address.
- **Why:** the safe path is the default and unsafe use needs an explicit word in the config. Trade-off: no multi-user support and the limiter cannot tell clients apart behind a proxy.
- **Agent's role:** Review rounds found that the limiter could lock out valid logins and that a password change must revoke sessions; both were fixed.
- **Commits:** `36281b0`, `49e317c`, `931d222`, `7b07c9e`
- **Looking back:** Removing inline `hx-on` handlers was the main UI change the CSP needed.

### D12. Data you can take with you: export, import, delete, migrations, backup, AI topics

- **When:** before submission
- **Area:** data
- **Context:** Self-hosters upgrade versions, move machines and expect to delete their data. D6's next step was agent-written topics for skills without a curriculum.
- **Options considered:** copy the SQLite file only; a JSON export per profile; ad-hoc schema changes.
- **Choice:** numbered embedded migrations tracked by `PRAGMA user_version` (a v0.1 database upgrades in place); `stackbridge backup` uses `VACUUM INTO`; a profile exports to and imports from JSON (`format_version` 1, one transaction, bounded size), and can be deleted. For a gap skill with no curriculum, Regenerate asks the agent for 2–8 topics, validates them strictly (https-only links, bounded text, backward-only prerequisites), stores them per skill and reuses them.
- **Why:** an upgrade can't lose rows, an import can't leave a half-written profile, and a hostile model answer can't inject a link or a cycle. Trade-off: generated topics are not part of the export.
- **Agent's role:** The plan listed hostile inputs up front (malformed import, forged prerequisites, `javascript:` links) and each got a test.
- **Commits:** `6e1bd10`, `e8d1313`, `b30c884`, `2144e53`, `ba80f80`, `a85daa6`, `ff2fe68`
- **Looking back:** Per-profile export is simpler to validate than a whole-database dump.

## Anything else

- **How the agents worked:** Opus planned and reviewed. Each plan task went to a fresh Sonnet implementer, then a fresh reviewer (Opus for the agent chain and advisor), with fix rounds until clean. A final whole-repo review on Opus found 3 important issues, all fixed before submission. Codex reviewed adversarially twice: the design on day 4, and the finished code at the end (10 important findings, fixed in two rounds and re-checked by Codex; a few rare races are left as known limitations).
- **Known limitations:** single user; auth is one optional password. Progress inside a step split across days isn't saved, so the next session restarts at part 1. The `codex` provider runs in a read-only sandbox that can still read local files. The curriculum is hand-written for the demo skills. LLM calls take 3–15 s through the CLIs. One intermediate commit (`ed8a5ac`) doesn't compile on its own; the next commit fixes it, and history was not rewritten.
- **Next:** path history view; a published release (D9) and a second look at the limiter behind proxies.
