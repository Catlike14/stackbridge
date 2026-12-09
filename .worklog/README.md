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

- **When:** day 4 · **Area:** architecture
- **Context:** Medium distance offered Java, Kotlin or Go; none is my home stack. Judges score how idiomatic the code is.
- **Options considered:** Kotlin + Ktor; Java + Spring Boot; Go.
- **Choice:** Go.
- **Why:** "idiomatic Go" is a narrow, well-documented target (stdlib, explicit errors, small interfaces), so it is easier to hit and to verify than idiomatic Kotlin or Spring. Fast builds and a single binary also help with a short deadline. Trade-off: more hand-written code than a framework gives.
- **Agent's role:** The agent compared the three against this challenge's scoring rules; its recommendation was checked against them and kept.
- **Commits:** `585e741`
- **Looking back:** Same choice. The stdlib covered everything (routing, templates, slog, embed), and the task reviewers kept catching non-idiomatic spots early.

### D2. Stdlib HTTP + html/template + htmx, no framework, no SPA

- **When:** day 4 · **Area:** interface
- **Context:** The demo video needs a UI; the judges read the Go code.
- **Options considered:** chi/echo + templ; JSON API + React SPA; stdlib `net/http` (Go 1.22 routing patterns) + `html/template` + vendored htmx.
- **Choice:** stdlib + htmx, with a JSON API that shares the same use-cases.
- **Why:** zero framework idioms to get wrong, no JS build chain, works offline. Trade-off: hand-written templates.
- **Agent's role:** Proposed by the agent; the design also requires the UI to work without JS (303 redirects).
- **Commits:** `022ee26`, `17b1875`, `c9c24cd`
- **Looking back:** Same. htmx kept the UI to a few templates. With more time I would split the dashboard into smaller pages; it is long.

### D3. LLM through headless CLIs behind a provider chain, with rule-based fallback

- **When:** day 4 · **Area:** agent setup
- **Context:** The first version targets logged-in Claude Code and Codex CLIs rather than an API key. Judges score how the agent feature behaves when an LLM call fails.
- **Options considered:** Anthropic API key (not available); local Ollama (weak output, slow setup); shelling out to `claude -p` / `codex exec` with JSON Schema structured output.
- **Choice:** `Completer` interface; chain claude → codex with per-attempt and total timeouts, one retry, domain validation of every answer, then a deterministic fallback. Every call goes to an agent run log; fault injection (error / timeout / garbage) can be switched on in the UI.
- **Why:** real LLM work on the subscription, and failure is a normal path rather than an exception. Trade-off: the service must run on the host where the CLIs are logged in, and a CLI call has higher latency than the API.
- **Agent's role:** The agent verified the CLI flags and output envelope on the installed versions before planning. A Codex adversarial review pushed timeouts down (25 s/45 s) and added guardrails on "skip" advice.
- **Commits:** `a8bf5e5`, `9682c60`, `a1f4a5e`, `0d243ab`, `9caa524`, `ed8a5ac`, `390502a`
- **Looking back:** Same. The most valuable work was the guardrails: reviews found answers that were valid JSON but bad advice (shortening without evidence, a fallback claiming a fake dependency). I'd add an API-key provider for people without the CLIs.

### D4. SQLite with versioned paths and completions kept apart from versions

- **When:** day 4 · **Area:** data
- **Context:** "Progress check" must say what happens when the path changes; progress must never be lost.
- **Options considered:** JSON file; Postgres in Docker; SQLite (pure-Go driver).
- **Choice:** SQLite; every regeneration or accepted reorder is a new path version; completions are stored per (profile, step key), outside the versions; saving checks the base version (optimistic locking).
- **Why:** a diff between versions is easy to show; removing and re-adding a gap keeps done steps; a slow AI answer can't overwrite newer edits. Trade-off: a slightly more complex schema.
- **Agent's role:** The Codex review flagged the missing identity model; the agent redesigned around stable step keys.
- **Commits:** `510d623`, `064fc03`, `ed8a5ac`
- **Looking back:** Same. Keeping completions outside versions made 'what happens if the path changes' simple. Version checks needed a second guard: gap edits during a slow AI call are now detected too.

### D5. Run on the host, no Docker

- **When:** day 4 · **Area:** tooling
- **Context:** Docker was considered for running the app and its tooling.
- **Options considered:** Docker Compose for app and tooling; native Go toolchain.
- **Choice:** native. `make run` is the only command needed.
- **Why:** a container would not see the host's logged-in `claude`/`codex` CLIs, so the agent feature would always fall back. Trade-off: the reviewer needs Go installed.
- **Agent's role:** Raised by the agent when choosing the LLM integration.
- **Commits:** `585e741`, `886557a`, `b88df88`
- **Looking back:** Reversed for v0.2 by D9: the CLIs answer in 3–15 s, which shapes the UX, and a container image can't see them, so the image ships with API-key providers and the CLIs stay a host-only option.

### D6. A small curriculum layer on top of the skill graph

- **When:** day 4 · **Area:** data
- **Context:** `skills.json` is a shallow taxonomy: one "Golang" node, no levels, durations or prerequisites. A path of one step per skill would be useless.
- **Options considered:** one step per skill; let the LLM invent all steps; a curated, embedded curriculum (topics per skill with level, minutes, prerequisites) and generic level steps for other skills.
- **Choice:** gaps are graph skills; steps are curriculum topics (or generic "reach level N" steps). A transfer table gives the rule-based "skip what you know" fallback.
- **Why:** the path stays deterministic and testable without an LLM, and the LLM only adjusts it, inside guardrails. Trade-off: curriculum covers only the demo-relevant skills.
- **Agent's role:** A builder-check subagent found the granularity gap in the first design; the orchestrator added this layer.
- **Commits:** `94dd418`, `d6fd172`
- **Looking back:** Same. Curriculum covers Go, REST, SQL, PostgreSQL, Docker, Microservices and Kubernetes; other skills fall back to generic level steps. Next step: let the agent propose topics for those, inside the same validation.

### D7. Daily sessions that absorb missed days instead of a fixed calendar

- **When:** day 4 · **Area:** architecture
- **Context:** The brief suggests "a path that fits into the 20 minutes before standup and still works after a day you missed".
- **Options considered:** store a fixed calendar per path and mark missed sessions red; recompute sessions from "today" on every view, splitting long steps across days.
- **Choice:** `path.Schedule` is a pure function of (open steps, daily budget, last activity, now, planned finish). It fills today's session first, splits long steps into parts, and reports missed days and how many days the finish date slipped.
- **Why:** nothing to migrate when the path changes, trivially testable with an injected clock, and a demo can "skip a day" by moving the clock. Trade-off: no history of past sessions.
- **Agent's role:** The agent proposed the pure function, with greedy filling added (a session is always full) so a 20-minute slot is never half empty.
- **Commits:** `3e75e8c`, `84b139a`, `51cd059`, `91b4226`, `390502a`
- **Looking back:** Same. Time zones bit us once (UTC storage vs local display); the fix was to normalise inside the pure function and test mixed zones.

### D8. An agent that argues about the order, bounded by prerequisites

- **When:** day 4 · **Area:** agent setup
- **Context:** The brief suggests "an agent that argues with you about the order of the steps".
- **Options considered:** free-form chat; the model returns a verdict, either defend (with reasons) or reorder (a full permutation of open steps), validated against prerequisites.
- **Choice:** verdict + message + order, strictly validated (a permutation, prerequisites first, an identical order becomes "defend"). The user must accept a reorder; accepting saves a new path version with a diff.
- **Why:** the model can disagree with the user, but it cannot produce an order that breaks the curriculum. When it fails, the rule fallback cites a real prerequisite pair or says the order follows gap priority. Trade-off: less conversational than a chat.
- **Agent's role:** A task reviewer caught the first fallback claiming dependencies that didn't exist; the agent fixed it to cite only real prerequisite pairs.
- **Commits:** `84b139a`, `48457e6`
- **Looking back:** Same. A live run shows the agent pushing back with real prerequisites instead of agreeing with the user.

## Self-hosting release (v0.2.0)

### D9. Anyone can run it: API providers, a Docker image and release binaries

- **When:** before submission · **Area:** agent setup, tooling
- **Context:** D3 only used headless CLIs and D5 ran on the host, because a container can't see a logged-in CLI. To let others self-host StackBridge it needs an install that works without Go and an AI that works with just an API key.
- **Options considered:** only the Anthropic API; only an OpenAI-compatible API; both plus the existing CLIs. Source-only install; static binaries; a Docker image; a hosted service.
- **Choice:** an `anthropic` provider on the official Go SDK (structured outputs, server-side fallbacks, SDK retries off) and an `openai` provider over stdlib `net/http` for any OpenAI-compatible server (OpenAI, Ollama, LM Studio, OpenRouter) with strict `json_schema`. A registry builds the chain from `STACKBRIDGE_PROVIDERS` (`auto` by default, `none`, or a list) and enables a provider only when its key or binary is present; keys come from the environment only and are never logged or rendered. A settings page shows the chain and tests each provider. Shipped as static binaries (linux, darwin, windows × amd64, arm64, with `SHA256SUMS`) and a distroless non-root image with a `/data` volume and a `healthcheck` subcommand; CI runs `make lint test race smoke`; a tag builds the release and a multi-arch image. MIT license.
- **Why:** it keeps the D3 chain, retries, validation and fallbacks unchanged and adds more ways to fail well; pure-Go SQLite means `CGO_ENABLED=0` and one binary is the whole product. Trade-off: a second runtime dependency (the SDK), and the image has no `claude` or `codex` CLI, so in Docker you use an API provider.
- **Agent's role:** Reviewers pushed for permanent-versus-retryable error classes and a test that no key can leak into logs, pages or errors. README claims were checked against the code (which variables each provider reads).
- **Commits:** `25b3bcf`, `584dd40`, `302a69a`, `2072eb3`, `c1c6dba`, `1d42930`, `607153e`
- **Looking back:** The Anthropic SDK can also read saved credentials, but the registry only checks the environment so that "configured" is predictable. The workflows have not run on GitHub yet.

### D10. Optional single-user login, loopback by default, CSP and CSRF

- **When:** before submission · **Area:** security
- **Context:** v0.1 had no auth. A self-hosted container is one `-p` flag away from the LAN.
- **Options considered:** accounts and roles; a reverse-proxy-only story; one optional password plus a safe default.
- **Choice:** `STACKBRIDGE_PASSWORD` enables an HMAC-signed session cookie and Basic auth for the API; the default listen address is `127.0.0.1:8080`, and a non-loopback address without a password refuses to start unless `STACKBRIDGE_ALLOW_NO_AUTH=1`. Cross-origin protection from `net/http`, a strict CSP (no inline script or style) and fault injection only behind a flag. A login limiter keyed by client address.
- **Why:** the safe path is the default and unsafe use needs an explicit word in the config. Trade-off: no multi-user support, and the limiter cannot tell clients apart behind a proxy.
- **Agent's role:** Review rounds found that the limiter could lock out valid logins and that a password change must revoke sessions; both were fixed.
- **Commits:** `36281b0`, `49e317c`, `931d222`, `7b07c9e`
- **Looking back:** Removing inline `hx-on` handlers was the main UI change the CSP needed.

### D11. Agent-written topics for skills without a curriculum

- **When:** before submission · **Area:** agent features
- **Context:** D6's curriculum is hand-written for the demo skills; any other gap skill got one generic step.
- **Options considered:** grow the hand-written curriculum; let the agent write topics on every regenerate; let it write them once per skill and store them.
- **Choice:** Regenerate with AI asks the agent for 2–8 topics for up to three uncovered skills, validates them strictly (https-only links, bounded text, backward-only prerequisites), stores them per skill and reuses them. They carry an "AI topic" badge and can be deleted.
- **Why:** paths become useful beyond the demo skills, while a hostile model answer can't inject a link or a cycle. Trade-off: one slower regenerate per new skill, bounded by a timeout.
- **Agent's role:** A reviewer found that generation could outlive the HTTP write timeout; it now has its own deadline.
- **Commits:** `b30c884`, `2144e53`
- **Looking back:** Storing per skill keeps the cost to one call per skill.

### D12. Data you can take with you: migrations, backup, export, import, delete

- **When:** before submission · **Area:** data
- **Context:** Self-hosters upgrade versions, move machines and expect to delete their data.
- **Options considered:** copy the SQLite file only; a JSON export per profile; ad-hoc schema changes.
- **Choice:** numbered embedded migrations tracked by `PRAGMA user_version` (a v0.1 database upgrades in place); `stackbridge backup` uses `VACUUM INTO`; a profile exports to and imports from JSON (`format_version` 1, one transaction, bounded sizes and lengths, catalog links taken from the catalog), and can be deleted.
- **Why:** an upgrade can't lose rows and an import can't leave a half-written profile or a page that never renders. Trade-off: generated topics are not part of the export.
- **Agent's role:** The plan listed hostile inputs up front (malformed import, forged prerequisites, `javascript:` links); a reviewer then found that huge step minutes could hang the schedule, now capped.
- **Commits:** `6e1bd10`, `e8d1313`, `ba80f80`, `a85daa6`, `ff2fe68`
- **Looking back:** Per-profile export is simpler to validate than a whole-database dump.

## Journey release (v0.3.0)

### D13. Progress, a study log and a journey page, with real work only

- **When:** before submission · **Area:** product, data
- **Context:** A path of 30 steps is easy to abandon. Progress inside a long step was lost, and nothing showed how far along you are.
- **Options considered:** leave it as a checklist; points and badges; a journey built only from what was really done (stages, streak, milestones, history).
- **Choice:** a per-step progress record and an append-only study log (part, done, skip). `internal/journey` is pure: stages are the skills of the path, the streak counts calendar days with a part or done entry, milestones are fixed rules, history merges versions and events. A journey page, a dashboard strip and notices when a stage or milestone is reached.
- **Why:** motivation and a reason to come back, without fake points: every number comes from a logged action, and skipped work does not count as study time. Trade-off: the log needs care when statuses change (undo, skip).
- **Agent's role:** Reviewers found zero-time milestones, an unstable history order and log entries without a time; each got a test.
- **Commits:** `24ae745`, `a5c2001`, `45f7733`, `cb722b2`, `25db92b`, `5bd6a13`, `045c64c`, `fe2c2bf`, `0430ad6`
- **Looking back:** Computing the journey from the log keeps it consistent after a regenerate. Clicks use a cheaper core without history.

### D14. Study sessions as a calendar feed, not CalDAV

- **When:** before submission · **Area:** integration
- **Context:** Plans get followed when they sit in the calendar you already use.
- **Options considered:** CalDAV server; a downloadable `.ics`; a subscribable `.ics` feed.
- **Choice:** `internal/calendar` writes RFC 5545 by hand (CRLF, folding, up to 60 events). Events use floating local time at the profile's study time, so no time zone data is needed. A download sits behind login; the subscribe link carries a random per-profile token and is the only public route, with a "new link" button to rotate it.
- **Why:** CalDAV means accounts, sync and a protocol server for one reader. A token link works with every calendar app. Trade-off: anyone with the link can read the plan, and only apps that can reach the server can subscribe.
- **Agent's role:** Reviewers kept the token out of logs and fixed a hang on invalid UTF-8 in the feed.
- **Commits:** `01ca84f`, `143e5b3`, `78e9a70`
- **Looking back:** Same. The reachability limit is stated in the UI and the README.

### D15. Regenerate with AI in the background, with in-memory jobs

- **When:** before submission · **Area:** UX, architecture
- **Context:** An AI regenerate takes 15 s or more; the page looked frozen.
- **Options considered:** keep it synchronous; a persistent job queue; in-memory jobs polled by htmx.
- **Choice:** `Service.StartRegenerate` runs one job per profile, detached from the request and bounded by a timeout. A "The AI is working..." panel polls every 2 s. Shutdown cancels and waits for jobs. The JSON API and the no-JS form stay synchronous.
- **Why:** single process, single user: a queue would add a table and recovery code for no gain. A restart loses a running job, and the user clicks again. Trade-off: no job history.
- **Agent's role:** Reviewers found that the panel vanished on re-render and polled forever for an unknown job; both fixed.
- **Commits:** `ca187dd`, `3dc44b5`
- **Looking back:** Same.

## Anything else

- **How the agents worked:** Opus planned and reviewed. Each plan task went to a fresh Sonnet implementer, then a fresh reviewer (Opus for the agent chain and advisor), with fix rounds until clean. A final whole-repo review on Opus found 3 important issues, all fixed before submission. Codex reviewed adversarially twice: the design on day 4, and the finished code at the end (10 important findings, fixed in two rounds and re-checked by Codex; a few rare races are left as known limitations).
- **Known limitations:** single user; auth is one optional password. The `codex` provider runs in a read-only sandbox that can still read local files. The curriculum is hand-written for the demo skills. LLM calls take 3–15 s through the CLIs. Rare races are accepted for a single-user app: a progress click that lands while a regenerate saves a new path version can count against the old step length; a part logged during a regenerate can shift its saved finish date by a day; after the 10-second shutdown grace, a late AI reply can fail to log its run. Days that start with a DST jump at midnight can misplace study minutes near midnight. A few intermediate commits (`ed8a5ac`, `d9f8247`, `b9913c2`) don't compile on their own; a later commit fixes each, and history was not rewritten.
- **Next:** a published release; a second look at the limiter behind proxies; push reminders on top of the calendar feed.
