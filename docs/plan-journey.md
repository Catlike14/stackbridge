# StackBridge Journey Release Implementation Plan

> Executed task by task: one implementer subagent per task, then a reviewer. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Make the daily plan something people keep coming back to. Progress counts inside a
step split across days, sessions go into the user's calendar, Regenerate with AI no longer
blocks the page, and a journey page shows the path as stages with a streak, milestones and
history.

**Architecture:** The existing layering stays. `internal/store` gains migration 0004
(per-step progress, a study log, the study time and a calendar token on profiles).
`internal/path` learns partial progress. Two new pure packages are added:
- `internal/calendar` renders RFC 5545;
- `internal/journey` turns a path, the study log and the path versions into stages, a streak,
  milestones and a history.

`internal/app` gains a per-profile background job for Regenerate with AI. `internal/web` gains
the journey page, the calendar routes and the job polling.

**Tech Stack:** Go 1.26 stdlib, `modernc.org/sqlite`, htmx 2.0.4. No new dependencies.

**Spec:** this plan's "Decisions" section, plus `docs/plan-selfhost.md` and `docs/design.md` for
everything it doesn't change.

## Decisions (the spec for this release)

1. **Progress inside a step.**
   - Every item in the Today card gets a **Done** button that records that item's minutes
     for its step: `POST /profiles/{id}/steps/{key}/progress` with field `minutes`.
   - Progress is stored per (profile, step key), so it survives new path versions the same way
     completions do.
   - When progress reaches the step's minutes, the step becomes done.
   - `Schedule` plans only the remaining minutes (`max(0, Minutes − DoneMinutes)`).
   - Part numbers continue across days: with one of three parts done, the next part shows as
     "part 2/3".
   - Undoing a done step (status todo) clears its progress.
   - JSON API: `POST /api/v1/profiles/{id}/steps/{key}/progress` `{"minutes":20}` returns the
     updated step.
2. **Study log.**
   - Every part, done and skip action appends an entry (profile, step key, kind
     `part|done|skip`, minutes, time).
   - `done` records the minutes the step still had left; `skip` records 0.
   - Undo deletes that key's `done` entries; `part` entries stay, because that time was really
     studied.
   - The log feeds the streak, the minutes studied and the history.
3. **Calendar.**
   - The profile gets a study time `HH:MM`, default `08:30` (before standup), editable in the
     profile form.
   - `GET /profiles/{id}/calendar.ics` downloads the plan:
     - one event per planned session, at the study time and lasting the session's minutes;
     - at most 60 sessions;
     - floating local time, so the calendar app's own zone applies.
   - `GET /calendar/{token}.ics` serves the same feed without login so calendar apps can
     subscribe. The token has 128 random bits, is shown only to the logged-in user and is
     rotated with `POST /profiles/{id}/calendar/rotate`.
   - An unknown token returns 404.
   - The UI says the subscription works only for calendar apps that can reach this server.
4. **Regenerate with AI in the background.**
   - From the HTML page (htmx request with `ai=1`), Regenerate starts a job and returns at once.
     A "The AI is working…" panel polls `GET /profiles/{id}/jobs/{job}` every 2 s. When the job
     ends, the panel swaps in the whole dashboard with the same notice and badge the
     synchronous call showed.
   - One job per profile: a second start while one runs returns the running job.
   - Jobs survive the browser closing. They run with a context detached from the request,
     bounded by topics budget + AI deadline + 30 s.
   - Finished jobs are kept 10 minutes.
   - Server shutdown cancels running jobs and waits for them.
   - Unchanged: rules-only Regenerate, the no-JS form post and the JSON API stay synchronous.
5. **Journey.**
   - Page `GET /profiles/{id}/journey`, linked from the path card. The dashboard path card shows
     a compact strip: streak, minutes studied, stages cleared, and the stage chips.
   - Stages:
     - A stage is one skill of the latest path, in order of first appearance, titled
       "<Skill> → <target level>".
     - A stage is cleared when all its steps are done or skipped (skip-mode steps count as
       cleared). `ClearedAt` is the latest `DoneAt` among its steps.
     - The first stage not cleared is current; the rest are ahead.
   - Streak: consecutive calendar days, in the demo-aware clock's zone, with at least one `part`
     or `done` entry. It ends today, or yesterday when nothing has happened yet today. Best
     streak is the longest run ever.
   - Minutes studied: the sum of `part` and `done` minutes.
   - Milestones, all shown with the locked ones greyed:
     - `first-step` "First step": any part or done;
     - `streak-3` "3-day streak" and `streak-7` "7-day streak", from the best streak;
     - `first-stage` "First stage cleared";
     - `halfway` "Halfway": done minutes at least half the path's non-skip minutes;
     - `finish` "Finish line": every stage cleared.
   - History, newest first, at most 50 entries:
     - path versions (version, source and provider, +added −removed against the previous
       version, minutes saved);
     - steps done, stages cleared and milestones reached.
   - Celebration: when a step or part action clears a stage or reaches a milestone, the notice
     says so ("🎉 Stage cleared: Docker", "🏅 Milestone: 3-day streak"). CSS only; the animation
     respects `prefers-reduced-motion`.
6. **Export** (`format_version` stays 1; new fields are optional on import, so older files still
   import):
   - `profile.study_time`;
   - `progress` (`[{key, minutes, parts}]`, at most 1000);
   - `study_log` (`[{key, kind, minutes, at}]`, at most 5000).
   - The calendar token is never exported.
7. The demo flow must keep working as written. Its timings may change
   because Regenerate is now in the background.

## Global Constraints

- Go 1.26, stdlib first. No new dependencies. Tests use stdlib `testing` and `httptest` only.
- CSP is unchanged:
  - no inline scripts, inline styles or `hx-on`;
  - polling uses `hx-trigger="every 2s"`;
  - animations live in `internal/web/static/app.css`.
- All times come from `Service.now(ctx)`, which honours the demo clock offset. Calendar days are
  taken in that time's location.
- Every new table is in `internal/store/migrations/0004_journey.sql` and cascades on profile
  delete.
- Handlers stay thin: parse → `app.Service` → render. Doc comments on every exported
  identifier.
- All repository content is in English. Never commit secrets, `.env`, `*.db` or personal data.
- `make lint test race smoke` is clean before every commit. Conventional Commit subjects, with
  trailers:

  ```
  Decision: D13
  Co-Authored-By: <model> <noreply@anthropic.com>
  ```

  Decision numbers: D13 for progress and journey, D14 for calendar, D15 for background
  Regenerate.
- Never use `pkill -f`. Stop servers with `fuser -k PORT/tcp`. Use ports 18200–18299 for
  live checks.

## Review Focus

1. **Path changes under progress.** After a regenerate shortens a step below its recorded
   progress, the remaining minutes clamp at 0 and nothing goes negative. `CompletePart` rejects
   minutes above the remaining minutes with `profile.ErrInvalid`. Owned by Task 2.
2. **Day boundaries and the demo clock.** The streak and the calendar dates use
   `Service.now(ctx)` and its location. Activity at 23:59 and 00:01 counts as two days, and
   advancing the demo clock moves the streak. Owned by Tasks 4 and 5.
3. **The public calendar route.**
   - A rotated token, an unknown well-formed token or a deleted profile returns 404 with the same body; a malformed path is treated like any protected path (login redirect when a password is set).
   - Only the exact pattern `/calendar/{token}.ics` skips auth.
   - Owned by Task 3.
4. **Job lifecycle.**
   - Double clicks share one job.
   - A stale base version surfaces as the job's error notice.
   - A job outlives its request and is cancelled on shutdown.
   - Owned by Task 4.
5. **ICS correctness.**
   - Titles with `, ; \` and newlines are escaped.
   - Lines fold at 75 octets without splitting a UTF-8 rune.
   - Lines end in CRLF.
   - Owned by Task 3.

---

### Task 1: Storage for progress, study log, study time and calendar token

**Files:**
- Create: `internal/store/migrations/0004_journey.sql`, `internal/store/journey.go`,
  `internal/store/journey_test.go`
- Modify:
  - `internal/profile/profile.go` (`StudyTime`, validation);
  - `internal/store/profiles.go` (read and write `study_time`);
  - `internal/path/path.go` (types below);
  - `internal/app/export.go` and its test (new optional fields).

**Interfaces:**
- Produces (package `path`):
  - `type Progress struct { Key string; Minutes, Parts int; At time.Time }`
  - `type StudyKind string` with constants `StudyPart = "part"`, `StudyDone = "done"`,
    `StudySkip = "skip"`
  - `type StudyEntry struct { Key string; Kind StudyKind; Minutes int; At time.Time }`
  - the new field `Step.DoneMinutes int` (not stored in `steps`; filled from `Progress`)
- Produces (package `profile`):
  - `Profile.StudyTime string` in `"HH:MM"`, 24 h; empty means `DefaultStudyTime`.
  - `const DefaultStudyTime = "08:30"`.
  - `Validate` rejects anything that is not `^([01]\d|2[0-3]):[0-5]\d$`.
- Produces (package `store`):
  - `AddProgress(ctx, profileID int64, key string, minutes int, at time.Time) (path.Progress, error)`:
    upsert that adds minutes and increments parts.
  - `ClearProgress(ctx, profileID int64, key string) error`
  - `Progress(ctx, profileID int64) (map[string]path.Progress, error)`
  - `LogStudy(ctx, profileID int64, e path.StudyEntry) error`
  - `DeleteStudyDone(ctx, profileID int64, key string) error`
  - `StudyLog(ctx, profileID int64) ([]path.StudyEntry, error)`: ordered by time ascending.
  - `PathVersions(ctx, profileID int64, limit int) ([]path.Path, error)`: newest first, with
    steps.
  - `CalendarToken(ctx, profileID int64) (string, error)`: creates a 32-hex-char token on first
    use.
  - `RotateCalendarToken(ctx, profileID int64) (string, error)`
  - `ProfileByCalendarToken(ctx, token string) (int64, error)`: returns `ErrNotFound` when
    unknown.
  - `ImportProfile` also writes progress and the study log.
- Produces (package `app`): `Export.Progress []ExportProgress`,
  `Export.StudyLog []ExportStudyEntry`, `ExportProfile.StudyTime string`. All are optional on
  import, with caps of 1000 and 5000 entries.

- [ ] **Step 1: Write the migration.**
  - `ALTER TABLE profiles ADD COLUMN study_time TEXT NOT NULL DEFAULT '08:30'`
  - `ALTER TABLE profiles ADD COLUMN calendar_token TEXT`, plus a unique index on it where it
    is not null.
  - `step_progress(profile_id, step_key, minutes, parts, updated_at)` with
    PK (profile_id, step_key) and `ON DELETE CASCADE`.
  - `study_log(id, profile_id, step_key, kind, minutes, at)` with an index on
    (profile_id, at) and `ON DELETE CASCADE`.
- [ ] **Step 2: Write failing tests.**
  - `TestProgressAccumulates`: 20 then 25 gives minutes 45, parts 2; `ClearProgress` removes
    it.
  - `TestStudyLogOrderAndDeleteDone`: entries come back in time order; `DeleteStudyDone`
    removes only `done` entries for that key.
  - `TestPathVersionsNewestFirst`: three saves, limit 2, gives versions [3, 2] with steps.
  - `TestCalendarToken`: stable across calls, 32 lowercase hex; rotate changes it; the old
    token gives `ErrNotFound`; deleting the profile makes the new token `ErrNotFound`.
  - `TestMigration4FromV3`: a v3 database with a profile upgrades, and the profile reads
    `StudyTime == "08:30"`.
  - Profile validation rows: `"7:30"`, `"24:00"` and `"08:60"` are rejected.
  - Export round trip with progress and log.
  - An import without the new fields still succeeds.
  - Import rejects a progress list over 1000, an unknown kind, negative minutes, and a bad
    `study_time`.
- [ ] **Step 3: Implement until the tests pass.** Run `go test ./internal/store/ ./internal/profile/ ./internal/app/`.
- [ ] **Step 4: Gate and commit.** Run `make lint test race smoke`, then commit
  `feat(store): progress, study log, study time and calendar token` (`Decision: D13`).

### Task 2: Progress inside a split step

**Files:**
- Modify:
  - `internal/path/schedule.go` and its test;
  - `internal/app/service.go` (`CompletePart`, `SetStepStatus` logging, `Dashboard` filling
    `DoneMinutes`);
  - `internal/web/pages.go`, `internal/web/api.go`, `internal/web/server.go` (routes);
  - `internal/web/templates/today.html`, `internal/web/static/app.css`;
  - their tests.

**Interfaces:**
- Consumes: the Task 1 store methods and `Step.DoneMinutes`.
- Produces:
  - `path.Schedule` plans `max(0, s.Minutes − s.DoneMinutes)` and numbers parts from
    `PartsDone`.
  - `SessionItem.Part` and `Parts` include the parts already done.
  - `Step.PartsDone int` is a new field, filled from `Progress.Parts`.
  - `func (s *Service) CompletePart(ctx context.Context, id int64, key string, minutes int) (path.Step, error)`:
    - fails with `profile.ErrInvalid` when the step is not todo, minutes ≤ 0, or minutes are
      above the remaining minutes;
    - records progress and a `part` entry;
    - when the remaining minutes reach 0, sets the status to done (which logs `done` with 0
      minutes).
  - `SetStepStatus`:
    - done logs `done` with the remaining minutes;
    - skipped logs `skip` with 0;
    - todo clears progress and deletes `done` entries.
- Routes: `POST /profiles/{id}/steps/{key}/progress` (field `minutes`, htmx dashboard swap
  through `mutate`) and `POST /api/v1/profiles/{id}/steps/{key}/progress`
  (`{"minutes":n}` → 200 with the step DTO, which gains `done_minutes`).

- [ ] **Step 1: Write failing tests.**
  - `TestScheduleUsesProgress`: a 45-min step with 20 done and a budget of 20 gives today
    "part 2/3" with 20 min, and tomorrow "part 3/3" with 5.
  - `TestScheduleClampsProgress`: `DoneMinutes` 60 on a 45-min step schedules nothing for it.
  - `TestCompletePart`: two parts of 20 and 25 on a 45-min step make the step done; the study
    log has part, part, done.
  - `TestCompletePartRejects`: minutes 0, minutes over the remaining minutes, a done step and
    an unknown key.
  - `TestUndoClearsProgress`.
  - Web: the Today item renders a Done button posting `minutes=<item minutes>`.
  - API: progress returns 200 with `done_minutes`; a bad body returns 400; too many minutes
    returns 422.
- [ ] **Step 2: Implement.** In the Today card, each item gets
  `<form hx-post=".../progress"><input type="hidden" name="minutes" value="{{.Minutes}}"><button>Done</button></form>`.
  A step with progress shows "20 of 45 min" in the path list.
- [ ] **Step 3: Check.** Run `go test ./...`, then a live check on port 18201: mark a part done
  in the browser or with curl, and see the next part number.
- [ ] **Step 4: Gate and commit.** Commit `feat: progress inside a step split across days`
  (`Decision: D13`).

### Task 3: Calendar feed

**Files:**
- Create: `internal/calendar/ics.go`, `internal/calendar/ics_test.go`,
  `internal/web/calendar.go`, `internal/web/calendar_test.go`
- Modify:
  - `internal/web/server.go` (routes);
  - `internal/web/auth.go` (exempt exactly `GET /calendar/{token}.ics`);
  - `internal/app/service.go` (`CalendarPlan`);
  - `internal/web/templates/today.html`, `internal/web/templates/dash.html` (study time
    input);
  - `internal/web/pages.go` (profile form parses `study_time`).

**Interfaces:**
- Produces:
  - `func calendar.ICS(name string, profileID int64, sessions []path.Session, studyTime string, stamp time.Time) []byte`
  - `func (s *Service) CalendarPlan(ctx context.Context, id int64) (profile.Profile, path.Plan, error)`
  - `func (s *Service) CalendarToken(ctx context.Context, id int64) (string, error)`
  - `func (s *Service) RotateCalendarToken(ctx context.Context, id int64) (string, error)`
  - `func (s *Service) ProfileByCalendarToken(ctx context.Context, token string) (int64, error)`
- ICS format:
  - `BEGIN:VCALENDAR`, `VERSION:2.0`, `PRODID:-//StackBridge//Journey//EN`,
    `CALSCALE:GREGORIAN`, `X-WR-CALNAME:StackBridge · <name>`.
  - Per session (Today plus Upcoming, at most 60):
    - `UID:<yyyymmdd>-p<profileID>@stackbridge`
    - `DTSTAMP:<stamp UTC yyyymmddThhmmssZ>`
    - `DTSTART:<yyyymmdd>T<hhmm>00` (floating)
    - `DURATION:PT<minutes>M`
    - `SUMMARY:Study: <first item title>` with ` (+N more)` when there are more items
    - `DESCRIPTION:` one line per item, `<title> · part p/n · m min`, joined with `\n`
  - Text is escaped per RFC 5545 §3.3.11, lines fold at 75 octets on rune boundaries, and
    lines end with CRLF.
- Routes:
  - `GET /profiles/{id}/calendar.ics`: auth; `Content-Type: text/calendar; charset=utf-8`;
    `Content-Disposition: attachment; filename="stackbridge.ics"`.
  - `GET /calendar/{token}.ics`: public; the token must match `^[0-9a-f]{32}$`, otherwise 404.
  - `POST /profiles/{id}/calendar/rotate`.

- [ ] **Step 1: Write failing tests.**
  - `TestICSGolden`: two sessions, exact output, with CRLF.
  - `TestICSEscapesAndFolds`: a title `a,b;c\d` plus a newline plus 100 `é` gives escaped
    text, no line over 75 octets, and every line valid UTF-8.
  - `TestICSEmptyPlan`: a calendar with no events.
  - Web:
    - the download needs auth when a password is set;
    - the token feed works without a cookie;
    - a bad, rotated or deleted-profile token gives 404 with the same body;
    - `/calendar/x.ics/../profiles` does not bypass auth;
    - the profile form saves `study_time`.
- [ ] **Step 2: Implement.** In the Today card, add an "Add to calendar ↓" link and a
  `<details>` "Subscribe" holding the feed URL, built from `r.Host` and the scheme
  (`https` when `r.TLS != nil` or cookies are marked Secure), plus a "New link" rotate button
  and the reachability note.
- [ ] **Step 3: Check.** Run `go test ./...`. Validate the downloaded file with
  `python3 -c "import sys; d=open(sys.argv[1],'rb').read(); assert b'\r\n' in d"` and by
  reading it.
- [ ] **Step 4: Gate and commit.** Commit `feat: study sessions as a calendar feed`
  (`Decision: D14`).

### Task 4: Regenerate with AI in the background

**Files:**
- Create: `internal/app/jobs.go`, `internal/app/jobs_test.go`,
  `internal/web/templates/job.html`
- Modify:
  - `internal/app/service.go` (job registry field);
  - `internal/web/pages.go` (`regeneratePage`, `jobPage`);
  - `internal/web/server.go`;
  - `internal/web/templates/path.html`;
  - `cmd/stackbridge/main.go` (`svc.Shutdown` after `srv.Shutdown`);
  - tests.

**Interfaces:**
- Produces:
  - `type JobState string` with `JobRunning = "running"`, `JobDone = "done"`,
    `JobFailed = "failed"`.
  - `type Job struct { ID string; ProfileID int64; State JobState; Result Regenerated; Err error; Started, Finished time.Time }`
  - `func (s *Service) StartRegenerate(ctx context.Context, id int64, base int) (Job, error)`:
    - always uses AI;
    - returns the running job for the profile if there is one;
    - the job ID is 16 random hex chars;
    - the job context is `context.WithoutCancel(ctx)` with timeout
      `topicsBudget + AIDeadline + 30s`. Use `TopicsBudget`, falling back to `topicsTimeout`;
      the AI deadline is a new `Service.AIDeadline time.Duration` set in cmd from
      `cfg.Deadline`, defaulting to 60s.
  - `func (s *Service) Job(id int64, jobID string) (Job, bool)`: returns false for an unknown
    job or another profile's job. Finished jobs older than 10 minutes are purged on access.
  - `func (s *Service) Shutdown(ctx context.Context) error`: cancels running jobs and waits
    until they finish or ctx ends.
  - The registry is a struct field, created lazily under a mutex. No package-level state.
- Web:
  - `regeneratePage`: with `isHX(r)` and `ai=1`, call `StartRegenerate` and render
    `job.html`:

    ```html
    <div id="regen-job" class="job" hx-get="/profiles/{id}/jobs/{job}" hx-trigger="every 2s" hx-swap="outerHTML">
    ```

    with a spinner and "The AI is working… you can keep using the page." Otherwise the
    behaviour is unchanged.
  - `GET /profiles/{id}/jobs/{job}`:
    - while running, re-render `job.html` with the elapsed seconds;
    - when done, respond with `HX-Retarget: #dash` and `HX-Reswap: outerHTML` and the dash,
      carrying the same `notice`/`fallback` the synchronous path sets;
    - when failed, the same, with the error notice from `s.fail`'s message mapping, so a stale
      base shows "Path changed meanwhile — reload";
    - for an unknown job, 404 with a small "This job has expired — reload" fragment.
  - The job panel is placed above the path actions, replacing the old spinner for AI.

- [ ] **Step 1: Write failing tests.** Use a fake slow completer controlled by channels.
  - `TestStartRegenerateReturnsRunningJob`: two starts return the same ID.
  - `TestJobCompletesAfterRequestContextCancelled`
  - `TestJobStaleBaseFails`
  - `TestShutdownCancelsJobs`
  - `TestJobOtherProfileNotFound`
  - Web: an htmx POST with ai=1 returns the job fragment within 100 ms. Polling during the run
    returns the fragment; after the run it returns `HX-Retarget` and the dash with the
    fallback notice under the garbage fault.
- [ ] **Step 2: Implement.**
- [ ] **Step 3: Check.** Run `go test -race ./internal/app/ ./internal/web/`, then a live run on
  port 18204 with `claude-cli` and the garbage fault, following demo script steps 1:05 and
  2:20.
- [ ] **Step 4: Gate and commit.** Commit `feat: Regenerate with AI runs in the background`
  (`Decision: D15`).

### Task 5: Journey domain

**Files:**
- Create: `internal/journey/journey.go`, `internal/journey/journey_test.go`

**Interfaces:**
- Consumes: `path.Step`, `path.StudyEntry`, `path.Path`, `profile.Level`.
- Produces:
  - `type StageState string`: `Cleared = "cleared"`, `Current = "current"`, `Ahead = "ahead"`
  - `type Stage struct { SkillID int; Target profile.Level; State StageState; Steps, Finished int; Minutes, MinutesDone int; ClearedAt time.Time }`
  - `type Milestone struct { ID, Title string; Achieved bool; At time.Time }`, with the IDs
    and titles from Decision 5, in that order.
  - `type Event struct { At time.Time; Kind string; Text string; Version int }`, where `Kind`
    is one of `version`, `done`, `stage`, `milestone`.
    - `Text` is plain English and holds no skill names; the web layer formats skill names from
      `SkillID`. For version events `Text` is like `+2 −1 · saved 45 min · AI (claude-cli)`.
    - A new field `SkillID int` names the skill for done and stage events.
  - `type Journey struct { Stages []Stage; Streak, BestStreak int; MinutesStudied int; Milestones []Milestone; History []Event }`
  - `func Build(latest path.Path, versions []path.Path, log []path.StudyEntry, now time.Time) Journey`
    - `versions` is newest first, as `store.PathVersions` returns it.
    - Days are taken in `now.Location()`.
    - History is capped at 50, newest first.

- [ ] **Step 1: Write failing table tests.**
  - Stage grouping and order follow first appearance; skip-mode steps count as finished.
  - `Current` is the first stage not cleared, and none when all are cleared.
  - Streak rows:
    - no log gives 0;
    - entries today and yesterday give 2;
    - entries yesterday and the day before, none today, give 2 (still alive);
    - entries two days ago only give 0, while best streak stays 1;
    - entries at 23:59 and 00:01 are two days;
    - a gap resets the streak and best keeps the max.
  - Milestones are achieved with the right `At`.
  - Halfway counts only non-skip minutes.
  - History merges the kinds, comes newest first, and is capped at 50.
  - Version events carry +/− counts from `path.Compare`.
- [ ] **Step 2: Implement.** Use `path.Compare` for version diffs.
- [ ] **Step 3: Check and commit.** Run `go test ./internal/journey/`, the gate, and commit
  `feat(journey): stages, streak, milestones and history` (`Decision: D13`).

### Task 6: Journey page, dashboard strip and celebrations

**Files:**
- Create: `internal/web/templates/journey.html`, `internal/web/journey_test.go`
- Modify:
  - `internal/app/service.go` (`Journey`, and a `Celebrate` helper);
  - `internal/web/pages.go`, `internal/web/server.go`;
  - `internal/web/templates/path.html` (strip and link);
  - `internal/web/static/app.css`;
  - `internal/web/render.go` (funcs if needed).

**Interfaces:**
- Consumes: `journey.Build` and the Task 1 store methods.
- Produces:
  - `func (s *Service) Journey(ctx context.Context, id int64) (journey.Journey, error)`: loads
    the latest path with `DoneMinutes`, up to 20 versions, and the study log, then calls
    `journey.Build` with `s.now(ctx)`. A profile without a path returns an empty Journey and no
    error.
  - `func Celebrations(before, after journey.Journey) []string`, in package `app`, which
    returns notice lines:
    - `🎉 Stage cleared: %s` for each stage newly cleared, using the skill name from the graph;
    - `🏅 Milestone: %s` for each milestone newly achieved.
  - `stepPage` and `progressPage` compute the journey before and after the action and join the
    celebrations into the notice.
- Page layout, top to bottom:
  - the header strip: 🔥 streak (best), minutes studied, stages cleared;
  - the trail: an `<ol class="trail">` of stage nodes (cleared ✓, current with a pulsing
    "You are here" ring and n/m steps, ahead dimmed), ending in a 🏁 node;
  - the milestones grid, with locked ones greyed;
  - the history list grouped by day.
- Dashboard strip: the same header line plus the chips, linking to the journey page.

- [ ] **Step 1: Write failing tests.**
  - The journey page renders the stages in order, with the right classes, the streak number
    and locked and achieved milestones.
  - A profile without a path shows "No journey yet. Generate a path to start."
  - The dashboard contains the strip and the link.
  - Marking the last step of a stage gives a notice containing "🎉 Stage cleared:".
  - No inline style or script appears in the rendered HTML (reuse the existing CSP template
    test pattern).
- [ ] **Step 2: Implement.** The CSS uses the existing palette variables, and a
  `@keyframes pulse` on `.stage.current` is disabled under
  `@media (prefers-reduced-motion: reduce)`.
- [ ] **Step 3: Check.** Run the gate. Live check on port 18206: complete a few parts and
  steps, advance the demo clock, and see the streak and celebrations. Take headless Chrome
  screenshots of the journey page and the dashboard strip into a temporary folder.
- [ ] **Step 4: Commit.** Commit `feat(web): journey page with stages, streak and milestones`
  (`Decision: D13`).

### Task 7: Docs

**Files:**
- Modify:
  - `README.md`: capabilities list, journey, calendar, progress, background Regenerate, new
    routes in the JSON API section;
  - `CHANGELOG.md` (0.3.0);
  - `.worklog/README.md`: D13–D15, keeping the whole file under 200 lines;
  - Demo video: optional 10 s journey beat replacing nothing; timings for the
    background Regenerate;
  - `docs/img/` (new `journey.png`, refreshed `dashboard.png`);
  - `AGENTS.md` (package map: `internal/calendar`, `internal/journey`).

- [ ] **Step 1: Write the docs** against the code. Grep the routes in `internal/web/server.go`.
- [ ] **Step 2: Take screenshots** with headless Chrome from a seeded demo on port 18207 after
  a few progress actions.
- [ ] **Step 3: Gate and commit.** Commit `docs: journey, calendar and background regenerate`.
