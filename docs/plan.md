# StackBridge Implementation Plan

> Executed task by task: one implementer subagent per task, then a reviewer. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** A Go web service + JSON API that turns a developer's skills and goal into a gap analysis, an ordered, timed learning path with progress tracking, and LLM-powered features ("skip what you know", goal interpretation, order debate, step coach) that degrade gracefully when the LLM fails.

**Architecture:** Pure domain packages (`skillgraph`, `profile`, `catalog`, `gap`, `path`) with no I/O; `agent` runs LLM calls through a provider chain (headless `claude`/`codex` CLIs) with timeouts, validation and fault injection; `advisor` implements the AI features with rule-based fallbacks; `store` persists to SQLite; `app.Service` holds the use-cases shared by the HTML (`html/template` + htmx) and JSON handlers in `web`.

**Tech Stack:** Go 1.26 stdlib (`net/http` patterns, `html/template`, `log/slog`, `embed`, `database/sql`), `modernc.org/sqlite`, vendored htmx 2.x. No other runtime deps.

**Spec:** `docs/design.md` (read "Resolved after builder check" and "Revisions after adversarial review": they override earlier sections).

## Global Constraints

- Module path: `github.com/Catlike14/stackbridge`. Go 1.26. Runs on the host (no Docker).
- Only third-party runtime dep: `modernc.org/sqlite`. Tests use stdlib `testing` only (no testify).
- Idiomatic Go: errors wrapped with `%w`, sentinel errors `var ErrX = errors.New(...)`, `context.Context` first param on anything doing I/O or LLM calls, no package-level mutable state, no panics outside `main`/init of embedded data, `log/slog` for logging, small interfaces defined where consumed, table-driven tests.
- `gofmt`, `go vet ./...` and `staticcheck ./...` (via `make lint`) must be clean at every commit.
- Levels are 1..5: 1 Novice, 2 Beginner, 3 Intermediate, 4 Advanced, 5 Expert.
- Agent timeouts: 25 s per attempt, 45 s total per agent call, 1 retry for non-validation errors. Fault `timeout` mode: 3 s.
- LLM JSON schemas must be OpenAI-strict compatible (every object: all properties in `required`, `additionalProperties: false`) so the same schema works for `claude --json-schema` and `codex --output-schema`.
- Never store or log secrets, absolute home paths, emails. Agent run log stores feature/provider/outcome/error class/latency, plus a ≤200-char detail.
- Every commit message ends with `Decision: Dn` trailers when it carries out a logged decision (see `.worklog/README.md`), then `Co-Authored-By: Claude Opus 5.5 <noreply@anthropic.com>`.
- Repo content is English and product-focused: no chat transcripts.

## Review Focus

1. **Remove a gap with a done step, add it back** → step is still done (completions keyed by profile+step key). Test in Task 5 (`TestCompletionsSurviveGapRemoval`) and Task 9.
2. **LLM returns valid JSON that breaks rules** (unknown step key, shorten ≥ baseline, skip without evidence, skip of `stack_specific` topic, reorder not a permutation) → treated as invalid, next provider, then rules. Tests in Task 8.
3. **Concurrent/stale regeneration** (slow AI call finishes after user edited gaps) → `ErrStale`, UI says "path changed meanwhile, reload". Test in Task 5 and Task 9.
4. **No CLI installed / CLI not logged in** (reviewer machine) → app starts, every page works, badge "AI unavailable: no provider". Test in Task 8 (`nil` chain) and Task 11 smoke run with `STACKBRIDGE_PROVIDERS=none`.
5. **Profile with zero gaps** (already at target) or empty goal → path page says "Nothing to learn for this goal" instead of erroring; Next returns false. Tests in Task 4 and Task 10.

---

## Milestone 1 — five core capabilities (Tasks 1–11)

### Task 0: Bootstrap & harness — DONE by orchestrator

Repo, `go.mod`, `Makefile`, `CLAUDE.md`/`AGENTS.md`, `.claude/settings.json`, `.worklog/README.md`, `internal/skillgraph/skills.json` copied from the starter kit.

### Task 1: skillgraph

**Files:** Create `internal/skillgraph/graph.go`, `internal/skillgraph/graph_test.go` (data file `skills.json` already present).

**Interfaces — Produces:**
```go
type Skill struct { ID int `json:"id"`; Name string `json:"name"`; ParentID int `json:"-"` } // 0 = root (decode parent_id null→0)
type Graph struct { /* unexported maps */ }
var ErrUnknownParent = errors.New("skillgraph: unknown parent")
func Parse(r io.Reader) (*Graph, error)
func Default() (*Graph, error)                      // parses embedded skills.json
func (g *Graph) Skill(id int) (Skill, bool)
func (g *Graph) ByName(name string) (Skill, bool)  // case-insensitive, trimmed
func (g *Graph) Children(id int) []Skill           // sorted by Name
func (g *Graph) Ancestors(id int) []Skill          // nearest parent first
func (g *Graph) Depth(id int) int                  // root = 0
func (g *Graph) All() []Skill                      // sorted by Name
func (g *Graph) Search(q string, limit int) []Skill // case-insensitive substring; prefix matches first
```

- [ ] **Step 1: Write failing tests** — table-driven:
  - `TestDefault`: 100 skills; `Skill(52).Name == "Golang"`; `ByName("golang").ID == 52`; `Ancestors(14)` == `[SQL(92)]`; `Depth(88) == 1` (Kubernetes→DevOps); `Children(92)` contains PostgreSQL(14), MySQL(5), SQLite(277).
  - `TestParseUnknownParent`: `[{"id":1,"name":"A","parent_id":9}]` → `errors.Is(err, ErrUnknownParent)`.
  - `TestParseCycle`: two nodes parenting each other → non-nil error.
  - `TestSearch`: `Search("sql", 10)` returns SQL first (prefix), then contains PostgreSQL, MySQL; limit honoured.
- [ ] **Step 2:** `go test ./internal/skillgraph/` → FAIL (undefined).
- [ ] **Step 3:** Implement. Use `//go:embed skills.json`; decode into a private struct with `ParentID *int`.
- [ ] **Step 4:** `go test ./internal/skillgraph/` → PASS; `make lint` clean.
- [ ] **Step 5:** Commit `feat(skillgraph): load and query the embedded skill graph` with trailer `Decision: D2`.

### Task 2: profile + catalog (goals, curriculum, transfers)

**Files:** Create `internal/profile/profile.go`, `internal/profile/profile_test.go`, `internal/catalog/catalog.go`, `internal/catalog/catalog_test.go`, `internal/catalog/data/goals.json`, `internal/catalog/data/curriculum.json`, `internal/catalog/data/transfers.json`.

**Interfaces — Produces:**
```go
// package profile
type Level int
const ( Novice Level = 1; Beginner; Intermediate; Advanced; Expert ) // iota-based
func (l Level) String() string // "Novice".."Expert"; invalid → "Unknown"
func (l Level) Valid() bool
type SkillLevel struct { SkillID int; Level Level }
type GoalKind string
const ( GoalRole GoalKind = "role"; GoalProject GoalKind = "project"; GoalStack GoalKind = "stack" )
type Goal struct { Kind GoalKind; Text string }
type Profile struct {
    ID int64; Name string; YearsExperience int; HomeSkillID int
    Skills []SkillLevel; Goal Goal; DailyMinutes int; CreatedAt time.Time
}
var ErrInvalid = errors.New("profile: invalid")
func (p Profile) Validate(g *skillgraph.Graph) error // wraps ErrInvalid; name required, years 0..60, skills exist & unique & Valid level, home skill exists if != 0, DailyMinutes 5..240, Goal.Kind one of the 3 or "" with empty text
func (p Profile) LevelOf(skillID int) Level          // 0 if absent

// package catalog
type Requirement struct { SkillID int `json:"skill_id"`; Level profile.Level `json:"level"` }
type Goal struct { ID, Title string; Kind profile.GoalKind; Keywords []string; Requires []Requirement } // json tags snake_case
type Topic struct { Key string; SkillID int; Title string; Level profile.Level; Minutes int; Requires []string; StackSpecific bool; Resource string } // json: key, skill_id, title, level, minutes, requires, stack_specific, resource
type Transfer struct { FromSkillID int; TopicKey string; Mode string; Minutes int; Reason string } // json: from_skill_id, topic_key, mode ("skip"|"shorten"), minutes, reason
type Catalog struct { /* unexported */ }
func Load(g *skillgraph.Graph) (*Catalog, error) // embedded data/*.json; validates every skill id, topic key uniqueness, requires keys exist, no prerequisite cycles, minutes 5..240, transfer topic keys exist, shorten minutes < topic minutes
func (c *Catalog) Goals() []Goal
func (c *Catalog) Goal(id string) (Goal, bool)
func (c *Catalog) Match(text string) (Goal, bool) // lowercase word overlap with Keywords; highest score wins; 0 score → false
func (c *Catalog) Topics(skillID int) []Topic     // curriculum order
func (c *Catalog) Topic(key string) (Topic, bool)
func (c *Catalog) Transfers(fromSkillID int) []Transfer
```

**Data content (write it, keep it accurate):**
- `goals.json` (6 goals): `go-backend` (stack; Golang 52→4, REST API 377→3, SQL 92→3, PostgreSQL 14→3, Docker 13→3, Git 233→3, Linux 204→2), `go-microservices` (role; Golang 52→4, Microservices 71→3, Docker 13→3, Kubernetes 88→2, RabbitMQ 238→2, REST API 377→3), `rest-api-project` (project "Build a REST API in Go"; Golang 52→3, REST API 377→3, JSON 256→3, SQLite 277→2, JWT 1203→2), `devops-engineer` (role; Linux 204→4, Bash 97→3, Docker 13→4, Kubernetes 88→3, Terraform 152→3, GitHub Actions 1183→3, AWS 17→3), `ai-engineer` (role; Python 75→3, Prompt Engineering 559→3, OpenAI API 558→3, RAG 1319→3, LangChain 612→2, AI Engineering 1574→3), `kotlin-android` (stack; Kotlin 124→4, Android 110→3, Git 233→3, REST API 377→2). Keywords lowercase.
- `curriculum.json`: Golang (52) 12–14 topics across levels 1–4 (toolchain & modules, types & zero values, slices & maps, structs & methods, interfaces (implicit), errors as values, packages & visibility, testing (table-driven), goroutines & channels, context, net/http server, database/sql, generics, profiling); REST API (377) 4 topics; SQL (92) 3; PostgreSQL (14) 3; Docker (13) 4; Microservices (71) 3; Kubernetes (88) 3. Minutes 15–90. Mark Go-only concepts (`goroutines & channels`, `interfaces (implicit)`, `errors as values`, `context`, `zero values`) `stack_specific: true`. Resources: official URLs only (go.dev/tour, go.dev/doc, pkg.go.dev, postgresql.org/docs, docs.docker.com, kubernetes.io/docs).
- `transfers.json`: from PHP (1), TypeScript (26), JavaScript (7), Python (75), Java (56) into Go/REST/SQL topics, ~15 entries, e.g. PHP→`go-packages` shorten 15 "Composer namespaces map to Go packages and modules"; PHP→`rest-basics` skip "You build REST endpoints in Laravel daily"; never transfer a `stack_specific` topic with `skip`.

- [ ] **Step 1: Failing tests** — `TestLevelString`, `TestValidate` (table: valid; empty name; unknown skill 9999; duplicate skill; level 6; DailyMinutes 0 → all `errors.Is(err, ErrInvalid)`), `TestLoadCatalog` (loads; every goal requirement skill exists; `Topics(52)` ≥ 12 and sorted by Level non-decreasing; `Match("I want to become a backend Go developer").ID == "go-backend"`; `Match("pottery")` false), `TestCatalogRejectsSkipOfStackSpecific` (call internal `validate` with a crafted transfer → error).
- [ ] **Step 2:** run → FAIL. **Step 3:** implement. Validation lives in an unexported `func (c *Catalog) validate(g *skillgraph.Graph) error` so tests can feed crafted data via an unexported `parse(goals, topics, transfers io.Reader, g)`.
- [ ] **Step 4:** `go test ./internal/...` PASS, lint clean.
- [ ] **Step 5:** Commit `feat(catalog): goals, curriculum and transfer data` (trailer `Decision: D6`).

### Task 3: gap analysis

**Files:** Create `internal/gap/gap.go`, `internal/gap/gap_test.go`.

**Interfaces — Consumes:** Task 1, Task 2. **Produces:**
```go
type Source string
const ( FromGoal Source = "goal"; FromUser Source = "user" )
type Gap struct { SkillID int; Name string; Current, Target profile.Level; Source Source }
type Overrides struct { Add []catalog.Requirement; Remove []int }
func Analyze(p profile.Profile, reqs []catalog.Requirement, ov Overrides, g *skillgraph.Graph) []Gap
```
Rules: requirement with `p.LevelOf(id) < Level` → gap; ids in `ov.Remove` excluded; `ov.Add` merged (if the skill is also a goal requirement, the higher target wins, Source stays `goal`); unknown skill ids dropped; order: `g.Depth` ascending, then first appearance (reqs then Add).

- [ ] **Step 1: Failing tests** `TestAnalyze` table: PHP dev (PHP 1@4, SQL 92@3, Git 233@4) vs go-backend reqs → gaps Golang 0→4, REST 377 0→3, PostgreSQL 0→3, Docker, Linux; SQL and Git absent (already ≥ target); Remove [13] drops Docker; Add {Redis 19, 2} appended with Source FromUser; parent-before-child (SQL gap before PostgreSQL when both present); zero gaps when everything at target → empty (not nil-panic).
- [ ] **Steps 2–4** fail → implement → pass + lint.
- [ ] **Step 5:** Commit `feat(gap): analyze missing skills for a goal`.

### Task 4: path (build, adjust, progress, diff, reorder)

**Files:** Create `internal/path/path.go` (types, Build), `internal/path/progress.go` (WithProgress, Next, Totals, Compare, Reorder, Apply), tests `internal/path/path_test.go`, `internal/path/progress_test.go`.

**Interfaces — Consumes:** Tasks 1–3. **Produces:**
```go
type Mode string;   const ( Full Mode = "full"; Shorten Mode = "shorten"; Skip Mode = "skip" )
type Status string; const ( Todo Status = "todo"; Done Status = "done"; Skipped Status = "skipped" )
type Step struct {
    Key string; SkillID int; Title string; Level profile.Level
    BaseMinutes, Minutes int; Mode Mode; Reason string; EvidenceSkillID int
    Resource string; Requires []string; StackSpecific bool
    Status Status; DoneAt time.Time
}
type Path struct { ID, ProfileID int64; Version int; Source, Provider string; Steps []Step; CreatedAt, PlannedFinish time.Time }
type Completion struct { Key string; Status Status; At time.Time }
type Adjustment struct { Key string; Mode Mode; Minutes int; Reason string; EvidenceSkillID int }
type Diff struct { Added, Removed, Moved []string; Kept int }
var ErrBadOrder = errors.New("path: order must list every open step exactly once")
func Build(gaps []gap.Gap, cat *catalog.Catalog) []Step
func GenericKey(skillID int, level profile.Level) string // "skill-52-l3"
func Apply(steps []Step, adj []Adjustment) []Step
func WithProgress(steps []Step, cs []Completion) []Step
func Next(steps []Step) (Step, bool)            // first Status==Todo && Mode!=Skip
func Totals(steps []Step) (remaining, planned, saved int) // remaining = sum Minutes of Todo non-skip; planned = sum Minutes; saved = sum(BaseMinutes-Minutes)
func Compare(old, new []Step) Diff              // by Key; Moved = keys in both whose relative order changed
func Reorder(steps []Step, order []string) ([]Step, error)
```
Build: for each gap, topics with `Current < t.Level <= Target`; if a gap has none, one generic step per missing level (`Title: "<Skill>: reach <Level>"`, 45 min, Resource ""). Order with Kahn's algorithm over prerequisites restricted to selected keys; ready set ordered by (gap index, curriculum index); steps get `Mode Full`, `Minutes = BaseMinutes`, `Status Todo`.
Apply: unknown keys ignored; Skip → Minutes 0. Reorder: done/skipped steps keep their relative order at the front; `order` must equal the set of open keys.

- [ ] **Step 1: Failing tests:** `TestBuildPHPToGo` (go-backend gaps → first step key is the Golang level-1 toolchain topic; every step's prerequisites appear earlier; no duplicate keys), `TestBuildGenericSteps` (gap Redis 0→2, no curriculum → keys `skill-19-l1`, `skill-19-l2`), `TestBuildNoGaps` (nil → empty, `Next` false, Totals all 0), `TestApply` (skip sets Minutes 0 and saved = base), `TestWithProgressAndNext`, `TestCompare` (added/removed/moved/kept), `TestReorder` (valid permutation; missing key → ErrBadOrder; duplicate → ErrBadOrder; done step stays first).
- [ ] **Steps 2–4** fail → implement → pass + lint.
- [ ] **Step 5:** Commit `feat(path): build ordered learning paths and track progress`.

### Task 5: store (SQLite)

**Files:** Create `internal/store/store.go`, `internal/store/schema.sql`, `internal/store/profiles.go`, `internal/store/paths.go`, `internal/store/runs.go`, `internal/store/store_test.go`. `go get modernc.org/sqlite`.

**Interfaces — Consumes:** profile, catalog, gap, path, agent.Run (Task 6 — if Task 6 isn't merged yet, implement Task 6's `Run`/`Outcome` types first in `internal/agent/run.go` exactly as specified there). **Produces:**
```go
var ( ErrNotFound = errors.New("store: not found"); ErrStale = errors.New("store: stale path version") )
type Store struct { db *sql.DB }
func Open(ctx context.Context, dsn string) (*Store, error) // driver "sqlite"; PRAGMA foreign_keys=ON, journal_mode=WAL, busy_timeout=5000; applies embedded schema.sql (CREATE TABLE IF NOT EXISTS)
func (s *Store) Close() error
func (s *Store) CreateProfile(ctx, p *profile.Profile) error   // sets p.ID, p.CreatedAt
func (s *Store) UpdateProfile(ctx, p profile.Profile) error    // replaces skills in a tx
func (s *Store) Profile(ctx, id int64) (profile.Profile, error)
func (s *Store) Profiles(ctx) ([]profile.Profile, error)
func (s *Store) Requirements(ctx, profileID int64) ([]catalog.Requirement, error)
func (s *Store) SetRequirements(ctx, profileID int64, rs []catalog.Requirement) error
func (s *Store) Overrides(ctx, profileID int64) (gap.Overrides, error)
func (s *Store) SetOverrides(ctx, profileID int64, ov gap.Overrides) error
func (s *Store) SavePath(ctx, p *path.Path, baseVersion int) error // tx: latest version must == baseVersion (0 = none) else ErrStale; sets ID, Version=base+1, CreatedAt
func (s *Store) LatestPath(ctx, profileID int64) (path.Path, error) // with completions applied via path.WithProgress
func (s *Store) PathVersion(ctx, profileID int64, version int) (path.Path, error)
func (s *Store) SetCompletion(ctx, profileID int64, c path.Completion) error // Todo deletes the row
func (s *Store) Completions(ctx, profileID int64) ([]path.Completion, error)
func (s *Store) RecordRun(ctx, r agent.Run) error                 // satisfies agent.Recorder
func (s *Store) Runs(ctx, limit int) ([]agent.Run, error)         // newest first
func (s *Store) Setting(ctx, key string) (string, error)          // "" if absent
func (s *Store) SetSetting(ctx, key, value string) error
```
Tables: `profiles`, `profile_skills`, `requirements`, `gap_overrides`, `paths` (UNIQUE(profile_id, version)), `steps` (path_id, position, all Step fields except Status/DoneAt; `requires` as JSON text), `completions` (PK profile_id, step_key), `agent_runs`, `settings`. Times stored as RFC3339 UTC text.

- [ ] **Step 1: Failing tests** (each opens `t.TempDir()+"/t.db"`): `TestProfileRoundTrip`, `TestProfileNotFound` (`errors.Is(err, ErrNotFound)`), `TestSavePathVersions` (base 0 → v1; base 1 → v2; base 1 again → ErrStale), `TestCompletionsSurviveGapRemoval` (save v1 with key K, complete K, save v2 without K, save v3 with K → LatestPath step K is Done), `TestRunsNewestFirst`, `TestSettings`.
- [ ] **Steps 2–4** fail → implement → pass + lint.
- [ ] **Step 5:** Commit `feat(store): SQLite persistence with versioned paths` (trailer `Decision: D4`).

### Task 6: agent core (chain, faults, run log)

**Files:** Create `internal/agent/agent.go` (Request, Completer, errors), `internal/agent/run.go`, `internal/agent/chain.go`, `internal/agent/fault.go`, `internal/agent/chain_test.go`.

**Interfaces — Produces:**
```go
type Request struct { Feature, System, Prompt string; Schema json.RawMessage }
type Completer interface { Name() string; Complete(ctx context.Context, req Request) (json.RawMessage, error) }
var ( ErrTimeout = errors.New("agent: timeout"); ErrUnavailable = errors.New("agent: provider unavailable");
      ErrInvalidOutput = errors.New("agent: invalid output"); ErrNoProvider = errors.New("agent: no provider configured") )
type Outcome string
const ( OK Outcome = "ok"; Failed Outcome = "error"; TimedOut Outcome = "timeout"; Invalid Outcome = "invalid"; Fallback Outcome = "fallback" )
type Run struct { ID int64; Feature, Provider string; Outcome Outcome; ErrorClass, Detail string; Latency time.Duration; At time.Time }
type Recorder interface { RecordRun(ctx context.Context, r Run) error }
type FaultMode string
const ( NoFault FaultMode = ""; FaultError FaultMode = "error"; FaultTimeout FaultMode = "timeout"; FaultGarbage FaultMode = "garbage" )
type FaultSwitch struct { /* atomic.Value */ }
func (f *FaultSwitch) Set(m FaultMode); func (f *FaultSwitch) Mode() FaultMode // nil-safe
type Chain struct {
    Providers []Completer; AttemptTimeout, Deadline time.Duration
    Recorder Recorder; Faults *FaultSwitch; Logger *slog.Logger; Now func() time.Time
}
type Result struct { Provider string; Output json.RawMessage }
func (c *Chain) Do(ctx context.Context, req Request, validate func(json.RawMessage) error) (Result, error)
```
Do: no providers → `ErrNoProvider`. Overall `context.WithTimeout(ctx, Deadline)`. Per provider: attempt with `AttemptTimeout` (3 s when fault = timeout); with a fault active, the provider call is replaced by the fault (`error` → `ErrUnavailable`; `timeout` → block until ctx done → `ErrTimeout`; `garbage` → `{"oops":` bytes) and Run.Provider = `"<name>+fault:<mode>"`. `context.DeadlineExceeded` maps to `ErrTimeout`. Validate output (JSON syntax first, then `validate`); failure wraps `ErrInvalidOutput`. Retry once only on non-invalid errors while overall deadline remains; then next provider. Each attempt records a Run (Outcome mapped from error; Detail ≤ 200 chars). All failed → error wrapping the last cause, message `"agent: all providers failed: …"`. Defaults when zero: 25 s / 45 s, `time.Now`, `slog.Default()`.

- [ ] **Step 1: Failing tests** with a `stubCompleter` (func field): `TestChainFirstOK`, `TestChainFallsBackOnInvalid` (first returns `{"x":1}` rejected by validate → second ok; recorder has Invalid then OK), `TestChainRetryThenOK` (first errors once then ok → 2 runs, result from first), `TestChainTimeout` (stub blocks on ctx; AttemptTimeout 50ms → `errors.Is(err, ErrTimeout)`), `TestChainNoProvider`, `TestChainFaultGarbage` (fault switch set → Invalid recorded, error returned, stub never called), `TestChainHonoursParentCancel`.
- [ ] **Steps 2–4** fail → implement → pass (`go test -race ./internal/agent/`) + lint.
- [ ] **Step 5:** Commit `feat(agent): provider chain with timeouts, validation and fault injection` (trailer `Decision: D3`).

### Task 7: CLI providers (claude, codex)

**Files:** Create `internal/agent/claude.go`, `internal/agent/codex.go`, `internal/agent/detect.go`, `internal/agent/cli_test.go`, `internal/agent/cli_integration_test.go` (`//go:build integration`).

**Interfaces — Produces:**
```go
type ClaudeCLI struct { Path, Model string; command func(ctx context.Context, name string, args ...string) *exec.Cmd } // Name() "claude"
type CodexCLI  struct { Path, Model string; command func(ctx context.Context, name string, args ...string) *exec.Cmd } // Name() "codex"
func Detect(spec string) []Completer // spec = STACKBRIDGE_PROVIDERS ("claude,codex" default; "none" → nil); exec.LookPath each
```
Claude args: `-p --output-format json --json-schema <schema> --tools "" --no-session-persistence --strict-mcp-config --disable-slash-commands --setting-sources "" --model <Model|haiku> --system-prompt <System>`; prompt on stdin; `cmd.Dir = os.TempDir()`. Parse stdout envelope `{"is_error":bool,"result":string,"structured_output":object}`: `is_error` → error wrapping `ErrUnavailable` with `result` text; prefer `structured_output`, else `result` if it is valid JSON, else `ErrInvalidOutput`.
Codex args: `exec --skip-git-repo-check --ephemeral -s read-only --output-schema <tmpSchemaFile> -o <tmpOutFile> [-m Model] -`; stdin = System + "\n\n" + Prompt; read the out file. Temp files in `os.MkdirTemp`, removed with `defer`.
Both: `exec.ErrNotFound` → `ErrUnavailable`; ctx deadline → `ErrTimeout`; non-zero exit → error with ≤200 chars of stderr.

- [ ] **Step 1: Failing tests** using the stdlib helper-process pattern (`TestHelperProcess` + `GO_WANT_HELPER_PROCESS`): `TestClaudeParsesStructuredOutput`, `TestClaudeIsError`, `TestClaudeResultFallback` (no structured_output, JSON in result), `TestClaudeTimeout`, `TestCodexReadsOutputFile` (helper writes to the `-o` path), `TestDetectNone`.
- [ ] **Step 2–4:** fail → implement → pass + lint.
- [ ] **Step 5:** Integration test (`go test -tags integration -run TestClaudeLive ./internal/agent/`) does one real call with a tiny schema; run it once manually, expect PASS in < 20 s.
- [ ] **Step 6:** Commit `feat(agent): headless claude and codex CLI providers` (trailer `Decision: D3`).

### Task 8: advisor (AI features + rule fallbacks)

**Files:** Create `internal/advisor/advisor.go` (Result, Advisor, fallback recording), `internal/advisor/goal.go`, `internal/advisor/transfer.go`, `internal/advisor/debate.go`, `internal/advisor/coach.go`, tests per file + `internal/advisor/advisor_test.go` (fake completer helpers). Prompts as Go `const` strings in each file; schemas as `json.RawMessage` constants.

**Interfaces — Consumes:** agent.Chain/Run/Recorder, catalog, profile, path, skillgraph. **Produces:**
```go
type Result[T any] struct { Value T; AI bool; Provider string; Fallback string } // Fallback = human reason when AI == false
type Advisor struct { Chain *agent.Chain; Graph *skillgraph.Graph; Catalog *catalog.Catalog; Recorder agent.Recorder }
func (a *Advisor) InterpretGoal(ctx context.Context, kind profile.GoalKind, text string) Result[[]catalog.Requirement]
func (a *Advisor) Transfer(ctx context.Context, p profile.Profile, steps []path.Step) Result[[]path.Adjustment]
func (a *Advisor) RuleTransfer(p profile.Profile, steps []path.Step) []path.Adjustment // catalog-based fallback, also used when the user asks for a rules-only path
type DebateReply struct { Verdict string /* "defend"|"reorder" */; Message string; Order []string }
func (a *Advisor) Debate(ctx context.Context, p profile.Profile, steps []path.Step, message string) Result[DebateReply]
type CoachCard struct { Exercise string; Read []string; DoneWhen string }
func (a *Advisor) Coach(ctx context.Context, p profile.Profile, step path.Step) Result[CoachCard]
```
Each method: build prompt (include only skill names/levels/years/home stack — no profile name), call `Chain.Do` with a validator, on error compute the fallback, record a Run{Outcome: Fallback, Provider: "rules"} and return `Result{AI:false, Fallback: reason}` where reason is short and user-facing ("AI timed out after 45s", "AI returned invalid output", "No AI provider installed"). `Chain == nil` → fallback with "No AI provider installed".
Validators:
- InterpretGoal: 1..12 requirements, skill ids exist in graph, levels valid, no duplicates. Fallback: `Catalog.Match(text)` requires; no match → empty slice + reason "Couldn't map the goal; pick a template".
- Transfer: keys ⊆ given step keys, no duplicates; `shorten` minutes ≥5 and < BaseMinutes; `skip` requires `evidence_skill_id` the user has at level ≥ 3 and step not `StackSpecific`; `full` allowed. Fallback: catalog transfers for every skill the user has at ≥ 3 (same guardrails).
- Debate: verdict in {defend, reorder}; message 1..600 chars; reorder ⇒ `path.Reorder(steps, order)` succeeds; defend ⇒ order empty. Fallback: defend, message built from prerequisites of the first two open steps ("X comes before Y because Y builds on it").
- Coach: exercise 20..800 chars, 1..3 read items, done_when non-empty. Fallback: exercise "Spend 20 minutes on <title>: read the resource, then write a small program that uses it.", read = [step.Resource] if set.

- [ ] **Step 1: Failing tests** (fake completer returning fixed JSON per test): `TestInterpretGoalAI`, `TestInterpretGoalUnknownSkillFallsBack` (id 99999 → AI false, falls back to Match), `TestTransferRejectsSkipWithoutEvidence`, `TestTransferRejectsShortenLonger`, `TestTransferRejectsSkipStackSpecific`, `TestTransferFallbackUsesCatalog` (PHP@4 → at least one adjustment, all with evidence 1), `TestDebateReorderMustBePermutation`, `TestDebateFallbackDefends`, `TestCoachAI`, `TestNilChainFallsBack` (records a Fallback run).
- [ ] **Steps 2–4:** fail → implement → pass + lint.
- [ ] **Step 5:** Commit `feat(advisor): AI goal, transfer, debate and coach with rule fallbacks` (trailer `Decision: D3`).

### Task 9: app.Service (use-cases)

**Files:** Create `internal/app/service.go`, `internal/app/service_test.go`.

**Interfaces — Consumes:** everything above. **Produces:**
```go
type Service struct { Store *store.Store; Graph *skillgraph.Graph; Catalog *catalog.Catalog; Advisor *advisor.Advisor; Now func() time.Time }
type Dashboard struct {
    Profile profile.Profile; Requirements []catalog.Requirement; Gaps []gap.Gap
    Path path.Path; HasPath bool; Next path.Step; HasNext bool
    Remaining, Planned, Saved int; Diff *path.Diff // vs previous version, nil if v1
}
type Regenerated struct { Path path.Path; Diff path.Diff; AI bool; Provider, Fallback string }
func (s *Service) CreateProfile(ctx, p profile.Profile) (int64, error)       // Validate first
func (s *Service) UpdateProfile(ctx, p profile.Profile) error
func (s *Service) SetGoal(ctx, id int64, g profile.Goal, templateID string) (advisor.Result[[]catalog.Requirement], error) // templateID != "" → catalog goal, no AI; else Advisor.InterpretGoal; stores requirements + goal
func (s *Service) AddGap(ctx, id int64, skillID int, level profile.Level) error
func (s *Service) RemoveGap(ctx, id int64, skillID int) error
func (s *Service) Regenerate(ctx, id int64, baseVersion int, useAI bool) (Regenerated, error) // gaps → path.Build → (useAI ? Advisor.Transfer : Advisor.RuleTransfer) → path.Apply → SavePath(base) → Compare with previous
func (s *Service) SetStepStatus(ctx, id int64, key string, st path.Status) error // key must exist in latest path else store.ErrNotFound
func (s *Service) Dashboard(ctx, id int64) (Dashboard, error)
func (s *Service) Debate(ctx, id int64, msg string) (advisor.Result[advisor.DebateReply], error)
func (s *Service) AcceptOrder(ctx, id int64, baseVersion int, order []string) (Regenerated, error) // path.Reorder + SavePath
func (s *Service) Coach(ctx, id int64, key string) (advisor.Result[advisor.CoachCard], error)
func (s *Service) Runs(ctx, limit int) ([]agent.Run, error)
```
- [ ] **Step 1: Failing tests** (real store in TempDir, advisor with fake chain): `TestEndToEndPHPToGo` (create → SetGoal template go-backend → Regenerate(0,true) → v1, Saved>0 → SetStepStatus(first, Done) → Dashboard.Next is the second step → RemoveGap(13) → Regenerate(1,…) → Diff.Removed has Docker keys, first step still Done), `TestRegenerateStale` (base 0 twice → second `errors.Is(err, store.ErrStale)`), `TestZeroGaps` (profile already at target → Regenerate yields empty path, HasNext false, no error).
- [ ] **Steps 2–4:** fail → implement → pass + lint.
- [ ] **Step 5:** Commit `feat(app): learning-path use-cases`.

### Task 10: web (HTML + htmx + JSON API)

**Files:** Create `internal/web/server.go` (NewServer, routes, middleware: slog request log, recover → 500), `internal/web/render.go` (template parsing from embed, `render(w, status, name, data)`, `writeJSON`, error → status mapping: `profile.ErrInvalid`→422, `store.ErrNotFound`→404, `store.ErrStale`→409, `path.ErrBadOrder`→422), `internal/web/pages.go` (HTML handlers), `internal/web/api.go` (JSON handlers), `internal/web/templates/*.html` (`layout`, `profiles`, `dashboard`, partials `gaps`, `path`, `ai_badge`, `debate`, `coach`, `agent_log`), `internal/web/static/app.css`, `internal/web/static/htmx.min.js` (download htmx 2.0.x once from unpkg into the repo), `internal/web/server_test.go`.

**Interfaces — Consumes:** `app.Service`, `agent.FaultSwitch`. **Produces:** `func NewServer(svc *app.Service, faults *agent.FaultSwitch, demo bool, log *slog.Logger) http.Handler`.

Routes (Go 1.22 patterns):
- HTML: `GET /` profiles list + create form · `POST /profiles` · `GET /profiles/{id}` dashboard · `POST /profiles/{id}` update skills/years/home/daily minutes · `POST /profiles/{id}/goal` (template select or free text) · `POST /profiles/{id}/gaps` add · `POST /profiles/{id}/gaps/{skill}/remove` · `POST /profiles/{id}/path` (fields `base`, `ai`) · `POST /profiles/{id}/steps/{key}` (field `status`) · `POST /profiles/{id}/debate` · `POST /profiles/{id}/order` · `GET /profiles/{id}/steps/{key}/coach` · `GET /agent` run log + fault form · `POST /agent/fault` · `GET /static/` via `http.FileServerFS`.
- htmx: forms use `hx-post` + `hx-target` on the section partial and `hx-indicator` ("Asking the AI…"); handlers return the partial when `HX-Request` header is set, otherwise redirect (303) — the page works without JS.
- JSON `/api/v1`: `GET/POST /profiles`, `GET/PUT /profiles/{id}`, `PUT /profiles/{id}/goal`, `GET /profiles/{id}/gaps`, `POST /profiles/{id}/gaps`, `DELETE /profiles/{id}/gaps/{skill}`, `GET /profiles/{id}/path`, `POST /profiles/{id}/path`, `PUT /profiles/{id}/steps/{key}`, `POST /profiles/{id}/debate`, `GET /skills?q=`, `GET /agent/runs`. JSON errors: `{"error": "..."}`.
- UI copy: AI badge "✨ AI · <provider>" or "⚠ AI unavailable — <Fallback>. Showing rule-based result." with a "Retry with AI" button; skipped steps struck through with reason and "saved N min"; diff banner "Path v3: +2 added, −1 removed, 3 moved. Your progress is kept."; zero gaps → "Nothing to learn for this goal 🎉".

- [ ] **Step 1: Failing tests** with `httptest` + real Service on temp DB + fake chain: `TestCreateProfileAPI` (201, JSON id), `TestInvalidProfile422`, `TestDashboardHTML` (200, contains profile name and "Gap analysis"), `TestHTMXPartial` (HX-Request → no `<html`), `TestStale409`, `TestUnknownProfile404`, `TestStaticHTMX` (200, JS content type).
- [ ] **Steps 2–4:** fail → implement → pass + lint.
- [ ] **Step 5:** Commit `feat(web): server-rendered UI and JSON API` (trailer `Decision: D2`).

### Task 11: main, seed, README, smoke — Milestone 1 gate

**Files:** Create `cmd/stackbridge/main.go`, `internal/app/seed.go` (`func (s *Service) Seed(ctx) (int64, error)` — demo profile "Demo: PHP developer", 6 years, home PHP@4, Laravel@4, SQL@3, MySQL@3, Git@4, JavaScript@3, Docker@1, goal go-backend, daily 20 min; idempotent by name), modify `README.md`, `Makefile` (targets already exist), `scripts/smoke.sh`.

main: flags/env `-addr` (`STACKBRIDGE_ADDR`, default `:8080`), `-db` (`STACKBRIDGE_DB`, default `stackbridge.db`), `-seed`, `STACKBRIDGE_PROVIDERS`, `STACKBRIDGE_MODEL_CLAUDE` (default `haiku`), `STACKBRIDGE_LLM_FAULT`, `STACKBRIDGE_DEMO=1`; `signal.NotifyContext` + `http.Server.Shutdown` with 5 s timeout; `slog` text handler; logs which providers were detected.

- [ ] **Step 1:** Implement main + seed; `go build ./...` ok.
- [ ] **Step 2:** `scripts/smoke.sh`: starts the binary on a temp DB with `STACKBRIDGE_PROVIDERS=none -seed`, curls `/`, `/api/v1/profiles`, regenerates the path via API, marks a step done, checks `/agent` lists a `fallback` run, stops the server. Run `make smoke` → exit 0.
- [ ] **Step 3:** Manual live check with claude: `make run`, open the dashboard, regenerate with AI → badge shows `claude`; set fault `garbage` on `/agent` → regenerate → warning badge + usable path.
- [ ] **Step 4:** README: what it is, stack (Go 1.26), requirements (Go; optional `claude` or `codex` CLI logged in), `make run`, env vars, API examples, architecture sketch, "How the AI fails gracefully".
- [ ] **Step 5:** Commit `feat: runnable service with demo seed and smoke test` (trailer `Decision: D5`).

---

## Milestone 2 — extensions (Tasks 12–14)

### Task 12: 20-minute sessions & missed days

**Files:** Create `internal/path/schedule.go`, `internal/path/schedule_test.go`; modify `internal/app/service.go` (Dashboard gets `Plan path.Plan`; `AdvanceDay(ctx)` increments setting `clock_offset_days`; `Now` honours it when demo), web dashboard "Today (20 min)" card + demo buttons "Next day" / "Skip a day".

```go
type SessionItem struct { Key, Title string; Minutes, Part, Parts int }
type Session struct { Date time.Time; Minutes int; Items []SessionItem }
type Plan struct { Today Session; Upcoming []Session; Finish time.Time; MissedDays, SlipDays int }
func Schedule(steps []Step, budget int, lastActive, now, plannedFinish time.Time) Plan
```
Open non-skip steps fill sessions of `budget` minutes in order; a step longer than the remaining budget is split into parts. Dates are calendar days in `now`'s location starting today. `MissedDays = max(0, days(now) − days(lastActive) − 1)`; `SlipDays = max(0, days(Finish) − days(plannedFinish))`. `Regenerate` sets `PlannedFinish` from a Schedule at creation. lastActive = latest completion At, else path CreatedAt.
- [ ] Tests: `TestScheduleSplitsLongStep` (50-min step, budget 20 → parts 1/3, 2/3, 3/3), `TestScheduleMissedDays` (lastActive 3 days ago → MissedDays 2, SlipDays 2 when nothing done), `TestScheduleEmpty`. Implement, pass, lint, commit `feat(path): daily sessions and missed-day rescheduling` (trailer `Decision: D7`).

### Task 13: Debate + coach UI

**Files:** Modify `internal/web/pages.go`, templates `debate.html`, `coach.html`, dashboard. Debate box under the path: user message → reply bubble; when verdict `reorder`, show the proposed order with "Accept" (posts `order[]` + `base`) and "Keep mine". Coach: "Coach me" button per open step → card with exercise, reads, done-when.
- [ ] Tests: `TestDebateReorderAccept` (fake chain returns a reorder → POST order → new version, Diff.Moved non-empty), `TestCoachPartial`. Implement, pass, lint, commit `feat(web): order debate and step coach` (trailer `Decision: D8`).

### Task 14: Release hygiene

- [ ] `make lint test smoke` clean; `go test -race ./...` clean.
- [ ] Whole-branch code review (fresh reviewer, most capable model); fix findings.
- [ ] `.worklog/README.md`: fill "About your build", commits per decision, "Looking back"; under 200 lines; no personal data; delete the template example.
- [ ] Audit repo for personal data: `git grep -nE '/home/|@[a-z0-9.-]+\.(com|it)'` → nothing (besides the module path).
- [ ] Demo video: 3-minute storyboard (profile → gaps edit → path with skips → mark done/next → AI fault → fallback → debate → missed day).
