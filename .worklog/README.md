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
| Extensions built, if any | _filled in at the end_ |

## Decisions

### D1. Build in Go, out of Java / Kotlin / Go

- **When:** day 4
- **Area:** architecture
- **Context:** Medium distance offered Java, Kotlin or Go; none is my home stack. Judges score how idiomatic the code is.
- **Options considered:** Kotlin + Ktor; Java + Spring Boot; Go.
- **Choice:** Go.
- **Why:** "idiomatic Go" is a narrow, well-documented target (stdlib, explicit errors, small interfaces), so it is easier to hit and to verify than idiomatic Kotlin or Spring. Fast builds and a single binary also help with a short deadline. Trade-off: more hand-written code than a framework gives.
- **Agent's role:** The agent compared the three against this challenge's scoring rules; its recommendation was checked against them and kept.
- **Commits:** _filled in as we go_
- **Looking back:** _end of build_

### D2. Stdlib HTTP + html/template + htmx, no framework, no SPA

- **When:** day 4
- **Area:** interface
- **Context:** The demo video needs a UI; the judges read the Go code.
- **Options considered:** chi/echo + templ; JSON API + React SPA; stdlib `net/http` (Go 1.22 routing patterns) + `html/template` + vendored htmx.
- **Choice:** stdlib + htmx, with a JSON API that shares the same use-cases.
- **Why:** zero framework idioms to get wrong, no JS build chain, works offline. Trade-off: hand-written templates.
- **Agent's role:** Proposed by the agent; the design also requires the UI to work without JS (303 redirects).
- **Commits:** _filled in as we go_
- **Looking back:** _end of build_

### D3. LLM through headless CLIs behind a provider chain, with rule-based fallback

- **When:** day 4
- **Area:** agent setup
- **Context:** The first version targets logged-in Claude Code and Codex CLIs rather than an API key. Judges score how the agent feature behaves when an LLM call fails.
- **Options considered:** Anthropic API key (not available); local Ollama (weak output, slow setup); shelling out to `claude -p` / `codex exec` with JSON Schema structured output.
- **Choice:** `Completer` interface; chain claude → codex with per-attempt and total timeouts, one retry, domain validation of every answer, then a deterministic fallback. Every call goes to an agent run log; fault injection (error / timeout / garbage) can be switched on in the UI.
- **Why:** real LLM work on the subscription, and failure is a normal path rather than an exception. Trade-off: the service must run on the host where the CLIs are logged in, and a CLI call has higher latency than the API.
- **Agent's role:** The agent verified the CLI flags and output envelope on the installed versions before planning. A Codex adversarial review pushed timeouts down (25 s/45 s) and added guardrails on "skip" advice.
- **Commits:** _filled in as we go_
- **Looking back:** _end of build_

### D4. SQLite with versioned paths and completions kept apart from versions

- **When:** day 4
- **Area:** data
- **Context:** "Progress check" must say what happens when the path changes; progress must never be lost.
- **Options considered:** JSON file; Postgres in Docker; SQLite (pure-Go driver).
- **Choice:** SQLite; every regeneration or accepted reorder is a new path version; completions are stored per (profile, step key), outside the versions; saving checks the base version (optimistic locking).
- **Why:** a diff between versions is easy to show; removing and re-adding a gap keeps done steps; a slow AI answer can't overwrite newer edits. Trade-off: a slightly more complex schema.
- **Agent's role:** The Codex review flagged the missing identity model; the agent redesigned around stable step keys.
- **Commits:** _filled in as we go_
- **Looking back:** _end of build_

### D5. Run on the host, no Docker

- **When:** day 4
- **Area:** tooling
- **Context:** Docker was considered for running the app and its tooling.
- **Options considered:** Docker Compose for app and tooling; native Go toolchain.
- **Choice:** native. `make run` is the only command needed.
- **Why:** a container would not see the host's logged-in `claude`/`codex` CLIs, so the agent feature would always fall back. Trade-off: the reviewer needs Go installed.
- **Agent's role:** Raised by the agent when choosing the LLM integration.
- **Commits:** _filled in as we go_
- **Looking back:** _end of build_

### D6. A small curriculum layer on top of the skill graph

- **When:** day 4
- **Area:** data
- **Context:** `skills.json` is a shallow taxonomy: one "Golang" node, no levels, durations or prerequisites. A path of one step per skill would be useless.
- **Options considered:** one step per skill; let the LLM invent all steps; a curated, embedded curriculum (topics per skill with level, minutes, prerequisites) and generic level steps for other skills.
- **Choice:** gaps are graph skills; steps are curriculum topics (or generic "reach level N" steps). A transfer table gives the rule-based "skip what you know" fallback.
- **Why:** the path stays deterministic and testable without an LLM, and the LLM only adjusts it, inside guardrails. Trade-off: curriculum covers only the demo-relevant skills.
- **Agent's role:** A builder-check subagent found the granularity gap in the first design; the orchestrator added this layer.
- **Commits:** _filled in as we go_
- **Looking back:** _end of build_

### D7. Daily sessions that absorb missed days instead of a fixed calendar

- **When:** day 4
- **Area:** architecture
- **Context:** The brief suggests "a path that fits into the 20 minutes before standup and still works after a day you missed".
- **Options considered:** store a fixed calendar per path and mark missed sessions red; recompute sessions from "today" on every view, splitting long steps across days.
- **Choice:** `path.Schedule` is a pure function of (open steps, daily budget, last activity, now, planned finish). It fills today's session first, splits long steps into parts, and reports missed days and how many days the finish date slipped.
- **Why:** nothing to migrate when the path changes, trivially testable with an injected clock, and a demo can "skip a day" by moving the clock. Trade-off: no history of past sessions.
- **Agent's role:** The agent proposed the pure function, with greedy filling added (a session is always full) so a 20-minute slot is never half empty.
- **Commits:** _filled in as we go_
- **Looking back:** _end of build_

### D8. An agent that argues about the order, bounded by prerequisites

- **When:** day 4
- **Area:** agent setup
- **Context:** The brief suggests "an agent that argues with you about the order of the steps".
- **Options considered:** free-form chat; the model returns a verdict, either defend (with reasons) or reorder (a full permutation of open steps), validated against prerequisites.
- **Choice:** verdict + message + order, strictly validated (a permutation, prerequisites first, an identical order becomes "defend"). The user must accept a reorder; accepting saves a new path version with a diff.
- **Why:** the model can disagree with the user, but it cannot produce an order that breaks the curriculum. When it fails, the rule fallback cites a real prerequisite pair or says the order follows gap priority. Trade-off: less conversational than a chat.
- **Agent's role:** A task reviewer caught the first fallback claiming dependencies that didn't exist; the agent fixed it to cite only real prerequisite pairs.
- **Commits:** _filled in as we go_
- **Looking back:** _end of build_

## Anything else

_End of build._
