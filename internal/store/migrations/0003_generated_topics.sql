CREATE TABLE IF NOT EXISTS generated_topics (
    skill_id      INTEGER NOT NULL,
    position      INTEGER NOT NULL,
    topic_key     TEXT    NOT NULL,
    title         TEXT    NOT NULL,
    level         INTEGER NOT NULL,
    minutes       INTEGER NOT NULL,
    resource      TEXT    NOT NULL,
    requires      TEXT    NOT NULL,
    provider      TEXT    NOT NULL,
    created_at    TEXT    NOT NULL,
    PRIMARY KEY (skill_id, position)
);
