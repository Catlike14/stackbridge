# StackBridge — design

Date: 2026-12-07 · Deadline: Wed 2026-12-09 09:00 CET · Stack: **Go** (medium distance)

## Intent

Hackathon "Go beyond your stack": a service that takes a developer's current
skills and a goal (role, project or new stack) and returns a personal learning path
they can work through step by step. Built in Go, a stack the author does not know,
entirely through coding agents (Claude Code orchestrating Sonnet/Haiku subagents).

Scoring (from the brief): the demo video must show the 5 core capabilities; then
judges score **how idiomatic the Go code is** and **how well the agent feature works,
including when an LLM call fails**. Extensions only break ties.

## Goals

1. Five core capabilities, all visible in a web UI and also available as a JSON API:
   - **Skill profile** — store skills (from `skills.json`), level (1–5), years of
     experience, home stack and goal (role / project / new stack).
   - **Gap analysis** — skills missing or below target level for the goal, starting
     from the skill graph; the user can add or remove gap skills.
   - **Learning path** — ordered steps to close the gaps, each with an estimate
     (minutes) and total duration.
   - **Progress check** — mark a step done/skipped, show what's next, show what
     changes when the path changes (diff: kept / added / removed / reordered;
     done steps are never lost).
   - **Agent feature** — an LLM doing real work (below), with visible, graceful
     degradation when it fails.
2. Three "angles" from the brief:
   - **Core: "skip what you already know"** — the agent compares the home stack with
     the target and marks each step `skip` / `shorten` / `full` with a one-line
     reason ("You know PHP interfaces → Go interfaces are implicit; 10 min, not 45").
   - **Extension: "argue about the order"** — the user challenges the order in a
     chat box; the agent either defends the order with reasons or proposes a
     reorder, which the user accepts or rejects.
   - **Extension: "20 minutes before standup"** — daily budget (default 20 min);
     steps are split into sessions that fit; a missed day reschedules the remaining
     sessions and says so.
3. Idiomatic Go: stdlib first, small packages, explicit errors, `context` everywhere,
   table-driven tests, `gofmt`/`go vet`/`staticcheck` clean.

## Non-goals

- Authentication, multi-tenant, deployment to the cloud.
- Content hosting (we link/describe resources, we don't host courses).
- A SPA / JS build chain.

## Anti-goals (would fail even if it "works")

- The service is useless without an LLM (must work fully in rule-based mode).
- LLM output trusted blindly (unknown skill IDs, invented steps, malformed JSON).
- Secrets, personal data, absolute paths or account IDs in the repo or logs.
- Non-idiomatic Go (framework soup, global state, panics for control flow,
  `interface{}` everywhere, Java-style getters/factories).

## Constraints

- ~42 hours. Solo. Coding agents required; work log with decisions D1..Dn linked to
  commits via `Decision: Dn` trailers; history never squashed/rebased.
- **No API key.** The author has only Claude and Codex subscriptions. The service
  calls the CLIs in headless mode: `claude -p --output-format json --json-schema …`
  and `codex exec --output-schema … -o …`. Therefore it runs **on the host**, not in
  Docker (the container would not have the CLI credentials).
- Reviewers may not have either CLI: the service must start and demo in fallback mode.

## Approaches considered

| Option | Trade-off | Verdict |
|---|---|---|
| **Go stdlib**: `net/http` (1.22+ patterns), `html/template` + htmx, SQLite (`modernc.org/sqlite`, pure Go), `log/slog` | Fewest deps, most "idiomatic Go" by community standards; more hand-written HTML | **Chosen** |
| Go + chi/echo + templ + Postgres (compose) | Nicer templating; extra deps, codegen step, DB container | Rejected: no scoring gain, more moving parts |
| Kotlin + Ktor / Java + Spring | Familiar OOP; Gradle+JVM slow, many idioms to get wrong | Rejected |
| Docker for runtime | Reproducible; cannot reach host CLI credentials | Rejected for runtime (author's preference: Docker only if it doesn't cause problems) |

## Architecture

```
cmd/stackbridge/main.go        wiring, flags/env, graceful shutdown
internal/skillgraph/           embedded skills.json; lookup by id/name, parent/children, ancestors
internal/goals/                embedded goals.json: role/stack templates → required skill ids + target level
internal/profile/              domain types: Profile, SkillLevel, Goal
internal/gap/                  Analyze(profile, goal) → []Gap; overrides (add/remove)
internal/path/                 deterministic planner: order (graph parents first, prerequisites, level),
                               step estimates, sessions under a daily budget, reschedule after missed days
internal/progress/             step state machine (todo/done/skipped), Next(), Diff(old,new) on replan
internal/agent/                LLM layer (below)
internal/store/                SQLite repository (profiles, paths, steps, agent_runs); migrations embedded
internal/web/                  handlers, html/template views, htmx partials, JSON API under /api/v1
```

Packages depend inward (web → agent/path/gap → skillgraph/profile); domain packages
have no I/O. Dependencies are passed explicitly (no globals).

### Agent layer (the scored part)

- `type Completer interface { Complete(ctx, Request) (Response, error) }` where the
  request carries a system prompt, user prompt and a JSON Schema.
- Providers: `claudecli` (exec `claude -p … --json-schema`, `--tools ""`,
  `--no-session-persistence`, model configurable, default Haiku-class for speed),
  `codexcli` (exec `codex exec --output-schema … --ephemeral`), `fake` (tests),
  and `fault` (fault injection for the demo).
- `Chain`: per-call timeout, one retry on transient errors, then next provider.
- Every agent output is **parsed and validated** against domain rules: skill IDs must
  exist in the graph, a reorder must be a permutation of existing steps, estimates in
  range. Invalid output = failure → next provider.
- Final fallback is deterministic (rule-based planner + a small built-in transfer table,
  e.g. PHP/TS/Python → Go concept mappings). The UI shows a badge: *"AI unavailable
  (reason) — rule-based plan shown"*, and a "Retry with AI" button.
- Every call is recorded in `agent_runs` (feature, provider, latency, outcome,
  error class — never prompts with personal data beyond the demo profile) and shown
  on an **Agent log** page.
- Fault injection: env `STACKBRIDGE_LLM_FAULT=timeout|error|garbage` and a toggle in
  the UI, so the video can show failure handling live.

Agent features:
1. **Goal interpreter** — free-text goal ("move to backend Go at a fintech") → skill IDs
   + target levels, constrained to the graph. Fallback: goal templates + keyword match.
2. **Transfer analysis** ("skip what you know") — per step skip/shorten/full + reason.
3. **Order debate** — chat on the path order; returns `defend` or `reorder`.
4. **Step coach** — for a step, a concrete 20-minute exercise and what to read.

LLM calls take seconds: htmx requests show a progress indicator; timeouts are 90 s
per provider by default.

## Data

SQLite file `stackbridge.db` (gitignored). Tables: `profiles`, `profile_skills`,
`gaps` (with user overrides), `paths` (version, created_at, source=ai|rules),
`steps` (path_id, skill_id, position, minutes, mode=full|shorten|skip, reason, status,
done_at), `agent_runs`. A seed command creates one demo profile (PHP developer →
Go backend developer). No real personal data.

## Interface

- Web UI at `http://localhost:8080`: Profile → Gaps → Path (with progress, today's
  session, debate box) → Agent log. Server-rendered, htmx for partial updates,
  one small CSS file (no build step).
- JSON API `/api/v1/...` mirroring the same use-cases.
- `make run`, `make test`, `make lint`, `make seed`.

## Testing

stdlib `testing`, table-driven unit tests for gap/path/progress/agent validation,
`httptest` for handlers, fake `Completer` for agent chain behaviour (timeout, garbage,
invalid IDs, fallback). CLI providers covered by an opt-in integration test
(`-tags integration`).

## Agent harness (how we build it)

- `CLAUDE.md` + `AGENTS.md` (Go conventions, package map, commit/decision rules).
- `.claude/settings.json`: hook running `gofmt -w` after edits to `.go` files,
  permission allowlist for go/make/git read commands.
- `docs/plan.md`: task list with checkboxes; each task self-contained for a
  Sonnet subagent.
- `.worklog/README.md`: decisions D1..Dn added in the same commit as the code.

## Resolved after builder check (author's calls)

1. **Granularity.** `skills.json` is a shallow taxonomy (100 nodes, one "Golang" node).
   Gaps are graph skills; **steps are topics under a gap skill**. Topics come from an
   embedded `curriculum.json` (hand-written for the demo-relevant skills: Golang,
   REST API, SQL/PostgreSQL, Docker, Microservices, Kubernetes, testing…; each topic
   has key, title, minutes, prerequisite topic keys). For skills without curriculum,
   the agent generates topics (validated: belong to a gap skill, minutes 5–240,
   max 8 per skill); rule-based fallback = one generic step per level gap.
   Validation rule becomes: every step references an existing gap skill ID.
2. **Minutes & prerequisites.** From `curriculum.json`; fallback formula
   45 min × level gap. Order: topological sort on topic prerequisites, then graph
   parent before child, then curriculum order.
3. **Gap semantics.** Skill at or above target level → no gap, no step. Transfer
   analysis applies to steps: `skip` steps stay visible (struck through, 0 min) and
   the UI shows "saved N min"; `shorten` uses the agent's minutes. Transfer table
   (fallback) is keyed by (home skill ID, topic key).
4. **Path versions & diff.** A new version is created by: editing gaps, accepting a
   reorder, "Retry with AI" / regenerate. Rescheduling after a missed day only
   recomputes session dates (no new version). Diff is between consecutive versions;
   steps are matched by topic key; done/skipped status carries over; done steps are
   pinned before todo steps when reordering.
5. **Clock.** Scheduler takes an injected clock. Demo mode
   (`STACKBRIDGE_DEMO=1`) shows a "Simulate next day" / "Skip a day" control so the
   video can show the missed-day reschedule.
6. **CLI flags.** Verified on the installed versions (claude 2.1.x: `-p`,
   `--output-format json`, `--json-schema`, `--tools`, `--no-session-persistence`,
   `--model`; codex-cli 0.174: `exec`, `--output-schema`, `-o`, `--ephemeral`,
   `--skip-git-repo-check`, `-s read-only`).
7. **Profiles.** Several profiles, list + switcher, no auth.
8. **htmx.** Vendored file served via `embed.FS` (offline demo, no CDN).

## Revisions after adversarial review (Codex)

These override earlier sections where they conflict.

1. **Timeouts.** 25 s per provider attempt, 45 s total deadline per agent call, one
   retry only for transient errors. Fault modes `error` and `garbage` return
   immediately; `timeout` mode uses a 3 s deadline so the video stays short.
   Verified: `claude -p --model haiku` answers a structured call in ~3.5 s; the JSON
   result is in the `structured_output` field (`is_error` signals failure).
2. **Priority.** Milestone 1 = the five core capabilities on one seeded PHP→Go flow,
   including transfer analysis and a visible failure case. Extensions (debate,
   sessions/missed day, coach, agent-generated topics, codex provider) come after.
3. **Durable progress.** Step keys are stable (`curriculum topic key` or
   `skill-<id>-l<n>`). Completions live in their own table keyed by
   (profile, step key), independent of path versions: remove a gap, add it back,
   the step is still done. Saving a path checks the base version; a stale AI
   regeneration is rejected (`ErrStale`) instead of overwriting newer edits.
4. **Transfer guardrails.** The model receives fixed step keys and baseline minutes.
   `shorten` must be ≥ 5 and < baseline; `skip` must cite a home skill the user has
   at level ≥ 3 (`evidence_skill_id`); steps marked `go_specific` in the curriculum
   can't be skipped. Violations → invalid output → fallback.
5. **Fewer packages.** `goals` + `curriculum` + transfer table merge into `catalog`;
   progress logic lives in `path`. Handlers stay thin; HTML and JSON call the same
   `app.Service` methods. `Completer` is defined in `agent`, where it is consumed.

## Left to the builder

Exact SQL schema, template markup, CSS, prompt wording, goal templates content,
transfer table content, error class names.
