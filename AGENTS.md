# AGENTS.md — StackBridge

StackBridge turns a developer's skills and a goal (role, project or new stack) into a
gap analysis and a step-by-step learning path, with an LLM agent that degrades
gracefully when it fails. Go 1.26, stdlib first.

## Source of truth

- Design: `docs/superpowers/specs/2026-12-07-stackbridge-design.md` (the "Resolved" and
  "Revisions" sections override earlier ones).
- Plan: `docs/superpowers/plans/2026-12-07-stackbridge.md` — tasks with exact
  signatures. Implement **only your task**; use the names in its Interfaces block.
- Decision log: `.worklog/README.md` (decisions D1..Dn).

## Commands

| Command | What |
|---|---|
| `make test` | unit tests |
| `make race` | tests with the race detector |
| `make lint` | gofmt check, `go vet`, `go tool staticcheck` — must be clean |
| `make run` | build and run on :8080 with demo seed and demo controls |
| `make smoke` | end-to-end smoke test without an LLM |
| `make integration` | one live call to the `claude` CLI (needs it logged in) |

## Package map (dependencies point down)

```
cmd/stackbridge   wiring, flags, graceful shutdown
internal/web      HTTP: html/template + htmx pages, JSON API /api/v1
internal/app      use-cases shared by HTML and JSON handlers
internal/advisor  AI features (goal, transfer, debate, coach) + rule fallbacks
internal/agent    LLM provider chain, claude/codex CLI providers, faults, run log types
internal/store    SQLite (modernc.org/sqlite), versioned paths, completions
internal/path     path building, progress, diff, reorder, schedule (pure)
internal/gap      gap analysis (pure)
internal/catalog  embedded goals, curriculum, transfer tables (pure)
internal/profile  profile domain types and validation (pure)
internal/skillgraph  embedded skills.json graph (pure)
```

## Go conventions (judged on idiomatic Go)

- Stdlib first. Only runtime dep: `modernc.org/sqlite`. Tests: stdlib `testing` only.
- `context.Context` is the first parameter of anything doing I/O or LLM calls.
- Errors: return them, wrap with `fmt.Errorf("doing x: %w", err)`, sentinel
  `var ErrX = errors.New("pkg: ...")`, check with `errors.Is/As`. No panics for control flow.
- No package-level mutable state; pass dependencies explicitly (struct fields).
- Small interfaces, defined where they are consumed. No getters/setters, no
  `I`-prefixed interfaces, no `utils`/`common` packages.
- Table-driven tests with `t.Run`; `t.TempDir()` for files; `httptest` for HTTP.
- `log/slog` for logging. Doc comments on every exported identifier.
- Keep handlers thin: parse → call `app.Service` → render.

## Workflow rules

1. TDD: write the failing test, see it fail, implement, see it pass.
2. Before committing: `make lint test` must be clean.
3. Commit with Conventional Commit subjects (`feat(path): ...`). If the task names
   a decision, add the trailer line `Decision: Dn` at the end of the message.
   Never squash, rebase or force-push.
4. Never commit secrets, `.env`, `*.db`, absolute home paths or personal data.
5. All repository content is in English.
