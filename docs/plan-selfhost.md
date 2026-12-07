# StackBridge Self-Hosting Release Implementation Plan

> Executed task by task: one implementer subagent per task, then a reviewer. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Anyone can download StackBridge (binary, Docker image or source), plug in an
Anthropic or OpenAI API key, an OpenAI-compatible local model, or a logged-in `claude`/`codex`
CLI, and run it safely on their own machine or server.

**Architecture:** The existing layering stays. `internal/agent` gains two API providers (the
official Anthropic Go SDK, and a stdlib client for OpenAI-compatible chat completions) behind
the unchanged `Chain`, plus a provider registry. `internal/store` gains numbered migrations.
`internal/web` gains an optional single-user login, CSRF protection, security headers and a
settings page. The agent also writes curriculum topics for skills the embedded curriculum
doesn't cover, stored so paths stay stable.

**Tech Stack:** Go 1.26 stdlib, `modernc.org/sqlite`, `github.com/anthropics/anthropic-sdk-go/v2`
(v2.18.0), htmx 2.0.4, Docker (distroless), GitHub Actions.

**Spec:** this plan's "Decisions" section, plus `docs/design.md` for everything it doesn't change.

## Decisions (the spec for this release)

1. Single-user, self-hosted. No accounts and no multi-tenant support.
2. Providers, tried in chain order:

   | Name | Kind | Configured when | Model (default) |
   |---|---|---|---|
   | `anthropic` | Anthropic Messages API via the official Go SDK | `ANTHROPIC_API_KEY` or `ANTHROPIC_AUTH_TOKEN` is set | `STACKBRIDGE_ANTHROPIC_MODEL` (`claude-opus-5-5`), effort `STACKBRIDGE_ANTHROPIC_EFFORT` (`low`) |
   | `openai` | OpenAI-compatible `POST {base}/chat/completions` with `response_format` `json_schema` (strict), via stdlib | `OPENAI_API_KEY` or `STACKBRIDGE_OPENAI_BASE_URL` is set | `STACKBRIDGE_OPENAI_MODEL` (`gpt-5.4-mini`), base `STACKBRIDGE_OPENAI_BASE_URL` (`https://api.openai.com/v1`) |
   | `claude-cli` (alias `claude`) | existing headless CLI | binary on PATH | `STACKBRIDGE_MODEL_CLAUDE` (`haiku`) |
   | `codex-cli` (alias `codex`) | existing headless CLI | binary on PATH | `STACKBRIDGE_MODEL_CODEX` |

   - `STACKBRIDGE_PROVIDERS` accepts `auto` (the default; every configured provider, in the table's order), `none`, or a comma list of names.
   - A name listed explicitly but not configured is skipped with a startup warning.
3. AI limits:
   - `STACKBRIDGE_AI_ATTEMPT_TIMEOUT` defaults to 30s and `STACKBRIDGE_AI_DEADLINE` to 60s.
   - `STACKBRIDGE_AI_MAX_CONCURRENT` defaults to 2 calls in flight; calls beyond that wait, and the wait respects ctx.
   - The server's WriteTimeout becomes 120s.
4. Secrets:
   - API keys are read from the environment only.
   - Keys are never logged, rendered, stored or included in errors. The settings page shows only "configured".
5. Auth:
   - `STACKBRIDGE_PASSWORD` turns on a single-user login: an HMAC-signed session cookie, `HttpOnly`, `SameSite=Lax`, 30 days.
   - The API accepts the same cookie or HTTP Basic auth with any user name and that password.
   - The default listen address becomes `127.0.0.1:8080`.
   - Listening on a non-loopback address without a password refuses to start unless `STACKBRIDGE_ALLOW_NO_AUTH=1`.
6. Web hardening:
   - `http.NewCrossOriginProtection()` on every route.
   - Security headers, with CSP `default-src 'self'; script-src 'self'; style-src 'self'; img-src 'self' data:; frame-ancestors 'none'; base-uri 'self'; form-action 'self'`.
   - No inline scripts, inline styles or `hx-on` attributes.
7. Fault injection and the agent-log fault form are available only when `STACKBRIDGE_DEMO=1` or `STACKBRIDGE_FAULT_INJECTION=1`.
8. Database:
   - Numbered embedded migrations tracked by `PRAGMA user_version`; a v0.1 database upgrades in place.
   - `stackbridge backup FILE` uses `VACUUM INTO`.
9. Data portability: export and import one profile as JSON (`format_version` 1), and delete a profile.
10. AI-generated topics:
    - For a gap skill with no embedded curriculum topics, Regenerate with AI asks the agent for 2–8 topics.
    - The topics are validated and stored per skill, then reused.
    - On failure the path uses the existing generic level steps.
11. Packaging:
    - Docker image: distroless, non-root, `/data` volume, `stackbridge healthcheck`.
    - `compose.yaml` and `.env.example`.
    - Cross-compiled release binaries.
    - CI and release workflows.
    - MIT `LICENSE`, `SECURITY.md`, `CHANGELOG.md`.
    - `stackbridge version`.
12. Logging: `STACKBRIDGE_LOG_FORMAT` is `text` (default) or `json`, and `STACKBRIDGE_LOG_LEVEL` is `info` (default) or `debug`.

## Global Constraints

- Go 1.26; the only direct runtime dependencies are `modernc.org/sqlite` and `github.com/anthropics/anthropic-sdk-go/v2`.
- AGENTS.md conventions apply:
  - context first; errors wrapped with `%w`; sentinels checked with `errors.Is`/`As`
  - no package-level mutable state; doc comments on exported identifiers
  - table-driven tests with stdlib `testing`, `httptest` and `t.TempDir()`
- `make lint test race smoke` is clean after every task. `make run` (the demo flow) keeps working.
- Existing env names keep working: `STACKBRIDGE_PROVIDERS=claude,codex`, `STACKBRIDGE_MODEL_CLAUDE`, `STACKBRIDGE_MODEL_CODEX`, `STACKBRIDGE_LLM_FAULT`, `STACKBRIDGE_DEMO`, `STACKBRIDGE_ADDR`, `STACKBRIDGE_DB`.
- No test calls a real API. Live checks sit behind the `integration` build tag and skip without credentials.
- Never log or render secrets. Never commit `.env`, keys, databases or home paths.
- Commits use Conventional Commit subjects and end with a `Co-Authored-By` trailer naming the model. Never squash, rebase or force-push.
- All repository content is in English.

## Review Focus

1. **Wrong or expired API key.**
   - The provider reports a permanent error and the chain falls through to the next provider or the rules.
   - The UI says "AI provider rejected the credentials" and the key never appears anywhere (Task 3, Task 4 tests).
2. **Server exposed on a LAN without a password:** startup fails with an actionable message (Task 6 test).
3. **Upgrading a v0.1 database:** opening a file created with the v0.1 schema keeps all rows and reaches the latest `user_version` (Task 1 test).
4. **Hostile or garbage LLM topics.** `javascript:` or `http:` resources, 10 000-char titles, out-of-range levels and forward or cyclic `requires` are rejected or escaped, and only `https` resources become links (Task 7 tests).
5. **Malformed, oversized or forged import file:** a 4xx with a message, and no partial profile left behind (Task 8 tests).

---

### Task 1: Migrations, backup and subcommands

**Files:**
- Create: `internal/store/migrations/0001_init.sql` (today's `schema.sql` verbatim), `internal/store/migrate.go`, `internal/store/migrate_test.go`
- Delete: `internal/store/schema.sql`
- Modify: `internal/store/store.go`, `cmd/stackbridge/main.go`, `cmd/stackbridge/main_test.go`, `Makefile`

**Interfaces:**
- Produces:
  - `func (s *Store) SchemaVersion(ctx context.Context) (int, error)`
  - `func (s *Store) Backup(ctx context.Context, dst string) error` (fails with `ErrExists` if dst exists)
  - `var ErrExists = errors.New("store: file already exists")`
  - `func (s *Store) Ping(ctx context.Context) error`
  - Later tasks add migrations as `internal/store/migrations/000N_name.sql`, applied in file-name order.
- CLI:
  - `stackbridge [serve] [flags]` (the default)
  - `stackbridge backup [-db FILE] DEST`
  - `stackbridge version`
  - `stackbridge healthcheck [-addr ADDR]` (GET `/healthz`, exit 0 on 200)
  - `var version = "dev"`, set via `-ldflags "-X main.version=..."`; when still `dev`, fall back to `debug.ReadBuildInfo().Main.Version`.

- [ ] Step 1: Write `TestMigrateFresh`. It opens a new DB and asserts that `SchemaVersion` equals the number of migration files.
- [ ] Step 2: Write `TestMigrateV01Database`. It creates a DB with the old `schema.sql` text (embed a copy under `testdata/v01_schema.sql`) and inserts one profile with skills, a path and a completion. Then it calls `store.Open` and asserts that the rows are intact and the version is current.
- [ ] Step 3: Write `TestBackup`. Assert that the backup file opens and contains the profile. A second backup to the same path returns `ErrExists`.
- [ ] Step 4: Write CLI tests in `main_test.go`:
  - `version` prints a non-empty line
  - `backup` writes the file
  - `healthcheck` against an `httptest` server returning 200 gives nil, and 500 gives an error
- [ ] Step 5: Run them and see them fail.
- [ ] Step 6: Implement:
  - Migrations run, each in its own transaction, followed by `PRAGMA user_version = N`.
  - `0001` keeps `IF NOT EXISTS`, so v0.1 files (user_version 0) upgrade.
  - Subcommands use one `flag.FlagSet` each.
- [ ] Step 7: Run `make lint test race smoke`; it passes.
- [ ] Step 8: Commit `feat(store): numbered migrations, backup, version and healthcheck commands` (trailer `Decision: D12`).

### Task 2: Completion result with token usage, concurrency limit

**Files:**
- Modify: `internal/agent/agent.go`, `run.go`, `chain.go`, `claude.go`, `codex.go`, `fault.go`, every fake Completer in tests (`internal/agent`, `internal/advisor`, `internal/app`, `internal/web`)
- Create: `internal/store/migrations/0002_run_tokens.sql`
- Modify: `internal/store/runs.go`, `internal/web/templates/agent_log.html`, `internal/web/api.go` (runs DTO)

**Interfaces:**
- Produces:
  - `type Completion struct { Output json.RawMessage; Usage Usage }`
  - `type Usage struct { InputTokens, OutputTokens int }`
  - `Completer.Complete(ctx context.Context, req Request) (Completion, error)` (replaces the `json.RawMessage` return)
  - `Run.Usage Usage`
  - `Chain.MaxConcurrent int` (0 means 2)
  - `Result.Usage Usage`
- Claude CLI:
  - Parse `usage.input_tokens` and `usage.output_tokens` from the envelope when present.
  - Codex reports zero usage.
- Migration 0002: `ALTER TABLE agent_runs ADD COLUMN input_tokens INTEGER NOT NULL DEFAULT 0` and the same for `output_tokens`.
- UI: the agent log shows a "tokens" column with `in/out` text, or `—` when 0. The JSON runs DTO adds `input_tokens` and `output_tokens`.

- [ ] Step 1: Write `TestChainMaxConcurrent`. With `MaxConcurrent: 1` and a blocking fake provider, a second `Do` waits. When its ctx is cancelled while waiting, it returns an error wrapping `context.Canceled` and records no attempt.
- [ ] Step 2: Write `TestChainRecordsUsage`: the fake returns usage 10/20, and the recorded Run and the Result both carry it.
- [ ] Step 3: Write `TestClaudeCLIUsage`: an envelope with usage gets parsed.
- [ ] Step 4: Write `TestRunsTokensRoundTrip` in store.
- [ ] Step 5: Run them and see them fail.
- [ ] Step 6: Implement:
  - The semaphore is a `chan struct{}` created once via `sync.Once` on the Chain.
  - Acquire before the first attempt and release after `Do` returns.
- [ ] Step 7: Run `make lint test race smoke`; it passes.
- [ ] Step 8: Commit `feat(agent): token usage in the run log and a concurrency limit` (`Decision: D3`).

### Task 3: Anthropic API provider

**Files:**
- Create: `internal/agent/anthropic.go`, `internal/agent/anthropic_test.go`, `internal/agent/anthropic_live_test.go` (`//go:build integration`)
- Modify: `go.mod`, `go.sum`

**Interfaces:**
- Produces:
  - `type AnthropicAPI struct { Model string; Effort string; client anthropic.Client }`
  - `func NewAnthropicAPI(model, effort string, opts ...option.RequestOption) *AnthropicAPI`
    - It applies `option.WithMaxRetries(0)`, because the Chain owns retries.
    - Empty model means `claude-opus-5-5` and empty effort means `low`.
    - The zero-option client reads `ANTHROPIC_API_KEY`, `ANTHROPIC_AUTH_TOKEN` and `ANTHROPIC_BASE_URL` itself.
  - `Name()` returns `"anthropic"`.
- Request:
  - `System`: `req.System`
  - One user message: `req.Prompt`
  - `MaxTokens: 16000`
  - `OutputConfig{Effort: low, Format: JSONOutputFormatParam{Schema: req.Schema}}`
  - Thinking left unset
- Fallbacks:
  - For models `claude-opus-5-5`, `claude-opus-5`, `claude-sonnet-5-5`, `claude-fable-5-1` and `claude-fable-5-2`, send the request through `client.Beta.Messages.New` with beta `server-side-fallback-2026-07-01` and `fallbacks: "default"` (`anthropic.BetaFallbacksParamOfDefault()`).
  - Other models use `client.Messages.New`.
  - Let the compiler confirm the exact type names in v2.18.0.
- Output:
  - The text of the first text block, which must be valid JSON.
  - `Usage` comes from `resp.Usage`.
- Error mapping:
  - `stop_reason` `refusal` or `max_tokens`, or no text block: `ErrInvalidOutput`.
  - `*anthropic.Error` status 401, 403, 404 or 400: `ErrUnavailable` + `ErrPermanent`, message "AI provider rejected the credentials" (401/403) or "AI provider rejected the request" (400/404).
  - 429, 5xx or 529: `ErrUnavailable` (retryable), message "AI provider is busy" or "AI provider failed".
  - ctx deadline: `ErrTimeout`.
  - Messages never contain the key or the request body.

- [ ] Step 1: Write table test `TestAnthropicAPI` against an `httptest.Server`, passed via `option.WithBaseURL(srv.URL)` and `option.WithAPIKey("test-key")`. Cases:
  - ok: assert the request JSON has `model`, `output_config.format` with the schema, `output_config.effort == "low"` and `system`, and that output and usage are returned
  - fallbacks: `claude-opus-5-5` sends the beta header and `"fallbacks":"default"`, while `claude-haiku-5-5` doesn't
  - refusal → ErrInvalidOutput
  - max_tokens → ErrInvalidOutput
  - 401 → ErrPermanent, with an error string that doesn't contain "test-key"
  - 529 → ErrUnavailable without ErrPermanent
  - a server that sleeps past ctx → ErrTimeout
- [ ] Step 2: Run it and see it fail.
- [ ] Step 3: Implement the provider.
- [ ] Step 4: Write the live test `TestAnthropicLive`. It skips without `ANTHROPIC_API_KEY`; otherwise it makes one schema call and asserts valid JSON.
- [ ] Step 5: Run `make lint test race smoke`; it passes.
- [ ] Step 6: Commit `feat(agent): Anthropic API provider with structured outputs` (`Decision: D9`).

### Task 4: OpenAI-compatible provider

**Files:**
- Create: `internal/agent/openai.go`, `internal/agent/openai_test.go`, `internal/agent/openai_live_test.go` (`//go:build integration`)

**Interfaces:**
- Produces:
  - `type OpenAIAPI struct { BaseURL, Model, APIKey string; HTTP *http.Client }`
  - `func NewOpenAIAPI(baseURL, model, apiKey string) *OpenAIAPI` (defaults: `https://api.openai.com/v1` and `gpt-5.4-mini`)
  - `Name()` returns `"openai"`.
- Request:
  - `POST {BaseURL}/chat/completions` with `{"model", "messages":[{"role":"system",...},{"role":"user",...}], "response_format":{"type":"json_schema","json_schema":{"name":req.Feature,"strict":true,"schema":req.Schema}}}`.
  - `Authorization: Bearer` only when the key is non-empty, so Ollama and LM Studio need none.
  - The response body is read through `io.LimitReader(…, 1<<20)`.
- Output: `choices[0].message.content`, which must be valid JSON; `usage.prompt_tokens` and `usage.completion_tokens`.
- Error mapping:
  - `finish_reason` `length` or `content_filter`, or a non-empty `refusal` → ErrInvalidOutput.
  - Status mapping is the same as Task 3 (connection refused → ErrUnavailable retryable, message "AI provider unreachable").

- [ ] Step 1: Write table test `TestOpenAIAPI` with `httptest`. Cases:
  - ok: assert the body shape and the bearer header
  - with no key, no Authorization header is sent
  - refusal
  - length
  - 401 → permanent, and the error doesn't contain the key
  - 503 → retryable
  - a 2 MiB body → ErrInvalidOutput
  - unreachable URL → ErrUnavailable
  - ctx timeout → ErrTimeout
- [ ] Step 2: Run it and see it fail.
- [ ] Step 3: Implement the provider.
- [ ] Step 4: Write the live test `TestOpenAILive`. It skips without `OPENAI_API_KEY` or `STACKBRIDGE_OPENAI_BASE_URL`.
- [ ] Step 5: Run `make lint test race smoke`; it passes.
- [ ] Step 6: Commit `feat(agent): OpenAI-compatible provider (OpenAI, Ollama, LM Studio, OpenRouter)` (`Decision: D9`).

### Task 5: Provider registry, configuration, settings page, health

**Files:**
- Create: `internal/agent/registry.go`, `internal/agent/registry_test.go`, `cmd/stackbridge/config.go`, `cmd/stackbridge/config_test.go`, `internal/web/settings.go`, `internal/web/templates/settings.html`
- Modify: `internal/agent/detect.go` (remove `Detect`, keep `runCLI` and helpers), `internal/agent/chain.go`, `cmd/stackbridge/main.go`, `internal/web/server.go`, `internal/web/templates/layout.html`, `internal/web/templates/agent_log.html`

**Interfaces:**
- Produces:
  - `type ProviderConfig struct { Spec, AnthropicModel, AnthropicEffort, OpenAIBaseURL, OpenAIModel, OpenAIKey, ClaudeCLIModel, CodexCLIModel string; Getenv func(string) string; LookPath func(string) (string, error) }`
  - `func Providers(cfg ProviderConfig) (ps []Completer, warnings []string)`. The rules are Decisions §2. Aliases `claude` → `claude-cli` and `codex` → `codex-cli`. Duplicates are ignored.
  - `type ProviderInfo struct { Name, Kind, Model string }` (Kind is `"api"` or `"cli"`)
  - `func Describe(p Completer) ProviderInfo`
  - `func (c *Chain) Ping(ctx context.Context, provider string) (time.Duration, error)`:
    - Sends one request to the named provider only, with Feature `"ping"` and a schema `{ok: boolean}`.
    - It respects faults and records a Run.
    - Unknown name → `ErrNoProvider`.
  - `type config struct` with every env var from Decisions §2, §3, §5, §7 and §12, plus `func loadConfig(args []string, getenv getenvFunc) (config, error)`.
- Web:
  - `NewServer(svc *app.Service, opts web.Options) http.Handler`
  - `type Options struct { Faults *agent.FaultSwitch; FaultInjection, Demo bool; Log *slog.Logger; Providers []agent.ProviderInfo }`. Task 6 adds the `Auth *Auth` field.
  - `GET /settings` lists the providers in chain order, plus the AI timeouts and the DB schema version, with a **Test** button per provider.
  - `POST /settings/test?provider=NAME` (htmx) shows "OK in 1.2 s" or the error message.
  - `GET /api/v1/providers` returns `[{name,kind,model}]`.
  - `GET /healthz` returns 200 `ok` after `Store.Ping`, and 503 otherwise.
  - The fault form and `POST /agent/fault` exist only when `FaultInjection || Demo`; otherwise the route returns 404.
  - A "Settings" link goes in the nav.

- [ ] Step 1: Write table test `TestProviders`. Cases: auto with only `ANTHROPIC_API_KEY`; auto with OpenAI base URL only (Ollama); auto with nothing on PATH → none; `claude,codex` aliases; an explicit `openai` without config → a warning; `none`; ordering.
- [ ] Step 2: Write `TestChainPing`: ok, unknown provider, and a fault.
- [ ] Step 3: Write `TestLoadConfig`. Cover the defaults (`127.0.0.1:8080`, 30s, 60s, 2), env overrides, flags overriding env, and an invalid duration returning an error.
- [ ] Step 4: Write `TestSettingsPage`. The page lists providers and never contains a key value (set a fake `OPENAI_API_KEY` and assert it is absent). Also `TestHealthz`, `TestFaultRoutesGated`, and `TestProvidersAPI`.
- [ ] Step 5: Run them and see them fail.
- [ ] Step 6: Implement. `main.go` builds the Chain from `Providers`, logs the warnings, and passes `Describe` infos to the server.
- [ ] Step 7: Run `make lint test race smoke`; it passes. Then:
  - `make run` still shows `claude-cli` and `codex-cli` on the settings page.
  - Test (claude-cli) answers OK.
- [ ] Step 8: Commit `feat: provider registry, settings page and health endpoint` (`Decision: D9`).

### Task 6: Login, CSRF, security headers, listen policy

**Files:**
- Create: `internal/web/auth.go`, `internal/web/auth_test.go`, `internal/web/templates/login.html`, `internal/web/static/app.js` (only if the UI needs JS that used to be inline)
- Modify: `internal/web/server.go`, templates using `hx-on` or `style=`, `internal/web/static/app.css`, `internal/web/templates/layout.html`, `cmd/stackbridge/config.go`, `cmd/stackbridge/main.go`, `internal/store` (settings key `session_secret`)

**Interfaces:**
- Produces:
  - `type Auth struct { Password string; Secret []byte; Now func() time.Time }`
  - `func NewAuth(ctx context.Context, password string, secrets SecretStore) (*Auth, error)`
    - `type SecretStore interface { Setting(ctx, key string) (string, error); SetSetting(ctx, key, value string) error }`
    - It generates and persists a 32-byte hex secret on first start.
  - Routes `GET/POST /login` and `POST /logout`.
  - Middleware order: recover → log → security headers → `http.NewCrossOriginProtection().Handler` → auth → mux.
  - Public routes: `/healthz`, `/static/`, `/login`.
  - Login rate limit: 5 failures per minute per client IP, held in a struct field (no globals); over the limit → 429.
  - An unauthenticated HTML request redirects to `/login`. An unauthenticated `/api/` request gets 401 with `WWW-Authenticate: Basic realm="stackbridge"`.
- Config:
  - `func checkListen(addr string, password string, allowNoAuth bool) error`. It errors when the host is not loopback (`127.0.0.0/8`, `::1`, `localhost`) and the password is empty and `allowNoAuth` is false.
  - The error text is exactly: `refusing to listen on ADDR without STACKBRIDGE_PASSWORD; set a password or STACKBRIDGE_ALLOW_NO_AUTH=1`.
- htmx:
  - Add `<meta name="htmx-config" content='{"includeIndicatorStyles":false}'>` and move the indicator CSS to `app.css`.
  - Replace `hx-on:click` ("Keep mine") with an `hx-get` returning an empty fragment.
  - Remove every inline `style=` attribute.

- [ ] Step 1: Write table test `TestCheckListen` with `127.0.0.1:8080`, `localhost:1`, `[::1]:1`, `:8080`, and `0.0.0.0:8080` with and without password or allow.
- [ ] Step 2: Write `TestAuth`:
  - no cookie → redirect
  - wrong password → 401 page, with no cookie set
  - correct password → cookie, then the dashboard is 200
  - tampered cookie → redirect
  - expired cookie (via the `Now` field) → redirect
  - API with Basic auth → 200; API without → 401 with the header
  - 6 wrong logins → 429
  - `/healthz` is public
  - with no password set, everything is open as today
- [ ] Step 3: Write `TestSecurityHeaders`, asserting the exact CSP from Decisions §6, `nosniff`, `Referrer-Policy: same-origin`, and `X-Frame-Options: DENY`. Write `TestCrossOriginPostRejected`: a POST with `Sec-Fetch-Site: cross-site` gets 403.
- [ ] Step 4: Write `TestNoInlineScriptOrStyle`. Render the dashboard (with a path, a debate reply and the coach) and assert there is no `<script>` without `src`, no ` style=` and no `hx-on`.
- [ ] Step 5: Run them and see them fail.
- [ ] Step 6: Implement. The cookie is `base64(expiryUnix) + "." + hex(HMAC-SHA256(secret, expiryUnix))`, checked with `hmac.Equal`. The password is compared with `subtle.ConstantTimeCompare` on SHA-256 digests.
- [ ] Step 7: Run `make lint test race smoke`; it passes. Then:
  - Run the binary with `STACKBRIDGE_PASSWORD=x`, take a headless Chrome screenshot of `/login`, log in with curl, and screenshot the dashboard.
  - Check that htmx actions still work under the CSP: Done, the debate, "Keep mine".
- [ ] Step 8: Commit `feat(web): optional login, CSRF protection, security headers, safe listen default` (`Decision: D10`).

### Task 7: AI-generated topics for uncovered skills

**Files:**
- Create: `internal/advisor/topics.go`, `internal/advisor/topics_test.go`, `internal/store/migrations/0003_generated_topics.sql`, `internal/store/topics.go`, `internal/store/topics_test.go`
- Modify: `internal/path/path.go` (Build takes a `TopicSource`), `internal/app/service.go` (Regenerate), `internal/web/templates/path.html`, `internal/web/render.go`, `internal/web/api.go`, `internal/web/server.go`

**Interfaces:**
- Produces:
  - `type TopicSource interface { Topics(skillID int) []catalog.Topic }`
  - `func Build(gaps []gap.Gap, src TopicSource) []Step` (`*catalog.Catalog` already satisfies `TopicSource`)
  - `func (a *Advisor) GenerateTopics(ctx context.Context, skill skillgraph.Skill, from, to profile.Level) Result[[]catalog.Topic]`
    - The feature name is `"topics"`.
    - The schema is `{topics: [{title, level, minutes, resource, requires: [integer]}]}`, where `requires` holds indices of earlier topics.
    - Keys are assigned as `gen-<skillID>-<n>` (n from 1).
    - `StackSpecific` is false.
    - The fallback value is nil.
  - Store:
    - `func (s *Store) GeneratedTopics(ctx context.Context, skillID int) ([]catalog.Topic, error)`
    - `func (s *Store) SaveGeneratedTopics(ctx context.Context, skillID int, provider string, topics []catalog.Topic) error` (replaces the skill's topics in one transaction)
    - `func (s *Store) DeleteGeneratedTopics(ctx context.Context, skillID int) error`
  - API: `DELETE /api/v1/skills/{id}/topics`.
- Validation (any failure invalidates the whole answer):
  - 2 to 8 topics.
  - Each level is in (from, to] and levels are non-decreasing.
  - Minutes are 10 to 90.
  - Titles are 3 to 80 characters after trimming, with no control characters, and unique case-insensitively.
  - The resource is empty or a `https://` URL of at most 200 characters that parses with `url.Parse` and has a non-empty host.
  - `requires` indices are smaller than the topic's own index.
- Regenerate:
  - With `ai=true`, for each gap skill that has no catalog topics and no stored topics, call `GenerateTopics` (at most 3 skills per Regenerate, in gap order; skills run concurrently, still bounded by the Chain limit) and save the non-nil results.
  - Build with a source that returns catalog topics first, else stored topics.
  - Generated topics are reused by later rule-based Regenerates.
- UI: steps whose key starts with `gen-` show a `✨ AI topic` badge. Their resource link reads "Suggested resource ↗" and has `rel="noopener noreferrer nofollow"`.

- [ ] Step 1: Write table test `TestGenerateTopicsValidation`, one case per rule above, including `javascript:alert(1)`, `http://x`, a 10 000-char title, a self index in requires, and 9 topics.
- [ ] Step 2: Write `TestGenerateTopicsFallback`: with no chain, the value is nil and the Fallback reason is set.
- [ ] Step 3: Write `TestGeneratedTopicsStore`: round trip, replace and delete.
- [ ] Step 4: Write `TestRegenerateUsesGeneratedTopics`:
  - A gap skill with no curriculum, plus a fake AI returning 3 topics, gives a path with the `gen-` steps and generic steps only for uncovered levels.
  - A second Regenerate with `ai=false` reuses them.
  - A failing AI gives only generic steps.
- [ ] Step 5: Run them and see them fail.
- [ ] Step 6: Implement.
- [ ] Step 7: Run `make lint test race smoke`; it passes. Live check: a profile whose goal needs a skill without curriculum, for example "Rust" (find a graph skill with no topics), then Regenerate with AI on claude-cli shows `✨ AI topic` steps.
- [ ] Step 8: Commit `feat: agent-written topics for skills without a curriculum` (`Decision: D11`).

### Task 8: Export, import and delete a profile

**Files:**
- Create: `internal/app/export.go`, `internal/app/export_test.go`
- Modify: `internal/store/profiles.go` (`DeleteProfile`, plus an import transaction helper), `internal/web/api.go`, `internal/web/pages.go`, `internal/web/server.go`, templates (`profiles.html`, `dash.html`)

**Interfaces:**
- Produces:
  - `type Export struct { FormatVersion int; ExportedAt time.Time; Profile profile.Profile; Requirements []catalog.Requirement; Overrides gap.Overrides; Completions []path.Completion; Path *path.Path }`, with JSON tags in snake_case.
  - `func (s *Service) Export(ctx context.Context, profileID int64) (Export, error)`
  - `func (s *Service) Import(ctx context.Context, e Export) (int64, error)`:
    - Validates `format_version == 1`, the profile (`profile.Validate`), every skill ID against the graph, and the path steps.
    - Writes everything in ONE store transaction; the path becomes version 1. On any error nothing is written.
    - Errors wrap `profile.ErrInvalid`.
  - `func (s *Service) DeleteProfile(ctx context.Context, profileID int64) error`
- Routes:
  - `GET /api/v1/profiles/{id}/export` (with `Content-Disposition: attachment; filename="stackbridge-profile-<id>.json"`)
  - `POST /api/v1/profiles/import` (body ≤ 1 MiB)
  - `DELETE /api/v1/profiles/{id}`
  - HTML: an Export link and a Delete button (form, with an htmx `hx-confirm`) on the dashboard; an Import file form on the profiles page (multipart ≤ 1 MiB).

- [ ] Step 1: Write `TestExportImportRoundTrip`. Export the seeded profile with completions and a path, import it, and assert that the new profile has an equal dashboard (gaps, steps, done keys).
- [ ] Step 2: Write table test `TestImportRejects`: wrong version, unknown skill ID, invalid level, steps with an unknown requires key, and truncated JSON (at the API) → 4xx, with the profile count unchanged.
- [ ] Step 3: Write `TestImportTooLarge`: a 2 MiB body → 413 or 400.
- [ ] Step 4: Write `TestDeleteProfile`, covering the cascades and a 404 afterwards.
- [ ] Step 5: Run them and see them fail.
- [ ] Step 6: Implement.
- [ ] Step 7: Run `make lint test race smoke`; it passes.
- [ ] Step 8: Commit `feat: export, import and delete profiles` (`Decision: D12`).

### Task 9: Packaging, CI, docs

**Files:**
- Create: `Dockerfile`, `.dockerignore`, `compose.yaml`, `.env.example`, `.github/workflows/ci.yml`, `.github/workflows/release.yml`, `LICENSE` (MIT, "Copyright (c) 2026 The StackBridge authors"), `SECURITY.md`, `CHANGELOG.md`
- Modify: `Makefile` (targets `docker`, `release`), `README.md`, `.worklog/README.md` (D9–D12), `AGENTS.md` (dependency rule, new packages and commands)

**Interfaces:**
- Dockerfile:
  - Build stage `golang:1.26` with `CGO_ENABLED=0 go build -trimpath -ldflags "-s -w -X main.version=${VERSION}"`.
  - Runtime `gcr.io/distroless/static-debian12:nonroot`.
  - `ENV STACKBRIDGE_DB=/data/stackbridge.db STACKBRIDGE_ADDR=:8080`, `VOLUME /data`, `EXPOSE 8080`.
  - `HEALTHCHECK CMD ["/stackbridge","healthcheck"]`.
- compose.yaml:
  - `ports: ["127.0.0.1:8080:8080"]`, named volume, `env_file: .env`, `restart: unless-stopped`.
  - `STACKBRIDGE_ALLOW_NO_AUTH=1` with a comment explaining it is safe only because of the loopback port binding.
- `make release`:
  - Builds `dist/stackbridge_<os>_<arch>[.exe]` for linux, darwin and windows × amd64 and arm64.
  - Writes `dist/SHA256SUMS`.
- CI: on push and pull_request, `make lint test race smoke`.
- Release workflow:
  - On tag `v*`: `make release`, then `gh release create` with the `dist/` assets.
  - Builds and pushes a multi-arch Docker image to `ghcr.io/${{ github.repository }}`, tagged with the version and `latest`.
- README sections:
  - What it is
  - Quick start (Docker, binary, source)
  - Configure AI (the provider table from Decisions §2, `ant auth login   # or set ANTHROPIC_API_KEY`, Ollama example)
  - Security (password, network, `STACKBRIDGE_ALLOW_NO_AUTH`)
  - Backups and upgrades
  - JSON API
  - Architecture
  - How the AI fails gracefully
  - Development
  - Keep the screenshots.

- [ ] Step 1: Run `docker build -t stackbridge:test .`. If docker is unavailable, say so in the report and run `hadolint` if present. Check that the image size is under 40 MB.
- [ ] Step 2: Run the container with `-e STACKBRIDGE_ALLOW_NO_AUTH=1 -p 127.0.0.1:18090:8080`. Check that `curl /healthz` gives `ok` and that docker inspect reports health `healthy` within 30 s.
- [ ] Step 3: Run `make release` and check that `dist/` has 6 binaries plus SHA256SUMS. Then `./dist/stackbridge_linux_amd64 version` prints the version.
- [ ] Step 4: Validate the workflow YAML: `python3 -c "import yaml,sys;[yaml.safe_load(open(f)) for f in sys.argv[1:]]" .github/workflows/*.yml`, or `actionlint` if present.
- [ ] Step 5: Write the docs. The worklog stays under 200 lines and has no personal data.
- [ ] Step 6: Run `make lint test race smoke`; it passes.
- [ ] Step 7: Commit `build: Docker image, release binaries, CI and self-hosting docs` (`Decision: D9`).
