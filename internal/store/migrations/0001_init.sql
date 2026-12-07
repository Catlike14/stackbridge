CREATE TABLE IF NOT EXISTS profiles (
    id               INTEGER PRIMARY KEY AUTOINCREMENT,
    name             TEXT    NOT NULL,
    years_experience INTEGER NOT NULL,
    home_skill_id    INTEGER NOT NULL,
    goal_kind        TEXT    NOT NULL,
    goal_text        TEXT    NOT NULL,
    daily_minutes    INTEGER NOT NULL,
    created_at       TEXT    NOT NULL
);

CREATE TABLE IF NOT EXISTS profile_skills (
    profile_id INTEGER NOT NULL REFERENCES profiles(id) ON DELETE CASCADE,
    skill_id   INTEGER NOT NULL,
    level      INTEGER NOT NULL,
    PRIMARY KEY (profile_id, skill_id)
);

CREATE TABLE IF NOT EXISTS requirements (
    profile_id INTEGER NOT NULL REFERENCES profiles(id) ON DELETE CASCADE,
    position   INTEGER NOT NULL,
    skill_id   INTEGER NOT NULL,
    level      INTEGER NOT NULL,
    PRIMARY KEY (profile_id, position)
);

CREATE TABLE IF NOT EXISTS gap_overrides (
    profile_id INTEGER NOT NULL REFERENCES profiles(id) ON DELETE CASCADE,
    kind       TEXT    NOT NULL CHECK (kind IN ('add', 'remove')),
    skill_id   INTEGER NOT NULL,
    level      INTEGER NOT NULL DEFAULT 0,
    PRIMARY KEY (profile_id, kind, skill_id)
);

CREATE TABLE IF NOT EXISTS paths (
    id               INTEGER PRIMARY KEY AUTOINCREMENT,
    profile_id       INTEGER NOT NULL REFERENCES profiles(id) ON DELETE CASCADE,
    version          INTEGER NOT NULL,
    source           TEXT    NOT NULL,
    provider         TEXT    NOT NULL,
    planned_finish   TEXT,
    created_at       TEXT    NOT NULL,
    UNIQUE (profile_id, version)
);

CREATE TABLE IF NOT EXISTS steps (
    path_id            INTEGER NOT NULL REFERENCES paths(id) ON DELETE CASCADE,
    position           INTEGER NOT NULL,
    step_key           TEXT    NOT NULL,
    skill_id           INTEGER NOT NULL,
    title              TEXT    NOT NULL,
    level              INTEGER NOT NULL,
    base_minutes       INTEGER NOT NULL,
    minutes            INTEGER NOT NULL,
    mode               TEXT    NOT NULL,
    reason             TEXT    NOT NULL,
    evidence_skill_id  INTEGER NOT NULL,
    resource           TEXT    NOT NULL,
    requires           TEXT    NOT NULL,
    stack_specific     INTEGER NOT NULL,
    PRIMARY KEY (path_id, position)
);

CREATE TABLE IF NOT EXISTS completions (
    profile_id INTEGER NOT NULL REFERENCES profiles(id) ON DELETE CASCADE,
    step_key   TEXT    NOT NULL,
    status     TEXT    NOT NULL,
    at         TEXT    NOT NULL,
    PRIMARY KEY (profile_id, step_key)
);

CREATE TABLE IF NOT EXISTS agent_runs (
    id          INTEGER PRIMARY KEY AUTOINCREMENT,
    feature     TEXT    NOT NULL,
    provider    TEXT    NOT NULL,
    outcome     TEXT    NOT NULL,
    error_class TEXT    NOT NULL,
    detail      TEXT    NOT NULL,
    latency_ms  INTEGER NOT NULL,
    at          TEXT    NOT NULL
);

CREATE TABLE IF NOT EXISTS settings (
    key   TEXT PRIMARY KEY,
    value TEXT NOT NULL
);
