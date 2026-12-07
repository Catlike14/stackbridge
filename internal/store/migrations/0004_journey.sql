ALTER TABLE profiles ADD COLUMN study_time TEXT NOT NULL DEFAULT '08:30';
ALTER TABLE profiles ADD COLUMN calendar_token TEXT;
CREATE UNIQUE INDEX profiles_calendar_token ON profiles (calendar_token) WHERE calendar_token IS NOT NULL;

CREATE TABLE step_progress (
    profile_id INTEGER NOT NULL REFERENCES profiles(id) ON DELETE CASCADE,
    step_key   TEXT    NOT NULL,
    minutes    INTEGER NOT NULL,
    parts      INTEGER NOT NULL,
    updated_at TEXT    NOT NULL,
    PRIMARY KEY (profile_id, step_key)
);

CREATE TABLE study_log (
    id         INTEGER PRIMARY KEY AUTOINCREMENT,
    profile_id INTEGER NOT NULL REFERENCES profiles(id) ON DELETE CASCADE,
    step_key   TEXT    NOT NULL,
    kind       TEXT    NOT NULL,
    minutes    INTEGER NOT NULL,
    at         TEXT    NOT NULL
);
CREATE INDEX study_log_profile_at ON study_log (profile_id, at);
