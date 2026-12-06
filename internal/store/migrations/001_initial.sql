-- 001_initial.sql: initial schema

PRAGMA journal_mode=WAL;
PRAGMA busy_timeout=5000;
PRAGMA auto_vacuum=INCREMENTAL;
PRAGMA foreign_keys=ON;

-- owners
CREATE TABLE IF NOT EXISTS owners (
    id         INTEGER PRIMARY KEY,
    slug       TEXT NOT NULL UNIQUE,
    name       TEXT NOT NULL,
    kind       TEXT NOT NULL CHECK(kind IN ('internal','customer')),
    meta       TEXT NOT NULL DEFAULT '{}',
    created_at INTEGER NOT NULL DEFAULT (unixepoch()),
    updated_at INTEGER NOT NULL DEFAULT (unixepoch())
);

INSERT OR IGNORE INTO owners (slug, name, kind) VALUES ('internal','Ares Studio (internal)','internal');

-- targets
CREATE TABLE IF NOT EXISTS targets (
    id                INTEGER PRIMARY KEY,
    slug              TEXT NOT NULL UNIQUE,
    name              TEXT NOT NULL,
    owner_id          INTEGER NOT NULL REFERENCES owners(id),
    type              TEXT NOT NULL,
    parent_id         INTEGER REFERENCES targets(id),
    tags              TEXT NOT NULL DEFAULT '[]',
    interval_s        INTEGER NOT NULL DEFAULT 60,
    timeout_s         INTEGER NOT NULL DEFAULT 10,
    fail_threshold    INTEGER NOT NULL DEFAULT 2,
    recover_threshold INTEGER NOT NULL DEFAULT 1,
    enabled           INTEGER NOT NULL DEFAULT 1,
    config            TEXT NOT NULL DEFAULT '{}',
    state             TEXT NOT NULL DEFAULT 'unknown' CHECK(state IN ('unknown','up','degraded','down','paused')),
    state_since       INTEGER,
    last_check_at     INTEGER,
    last_result       TEXT,
    info              TEXT NOT NULL DEFAULT '{}',
    created_at        INTEGER NOT NULL DEFAULT (unixepoch()),
    updated_at        INTEGER NOT NULL DEFAULT (unixepoch())
);

CREATE INDEX IF NOT EXISTS idx_targets_owner ON targets(owner_id);
CREATE INDEX IF NOT EXISTS idx_targets_parent ON targets(parent_id);
CREATE INDEX IF NOT EXISTS idx_targets_state ON targets(state);

-- samples (raw)
CREATE TABLE IF NOT EXISTS samples (
    id         INTEGER PRIMARY KEY,
    target_id  INTEGER NOT NULL REFERENCES targets(id) ON DELETE CASCADE,
    ts         INTEGER NOT NULL,
    status     INTEGER NOT NULL CHECK(status IN (0,1,2)),  -- 0=down,1=up,2=degraded
    latency_ms REAL,
    error      TEXT
);

CREATE INDEX IF NOT EXISTS idx_samples_target_ts ON samples(target_id, ts);

-- metric_names dictionary
CREATE TABLE IF NOT EXISTS metric_names (
    id   INTEGER PRIMARY KEY,
    name TEXT NOT NULL UNIQUE
);

-- metrics (raw)
CREATE TABLE IF NOT EXISTS metrics (
    id        INTEGER PRIMARY KEY,
    target_id INTEGER NOT NULL REFERENCES targets(id) ON DELETE CASCADE,
    ts        INTEGER NOT NULL,
    name_id   INTEGER NOT NULL REFERENCES metric_names(id),
    value     REAL NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_metrics_target_ts ON metrics(target_id, ts);

-- rollups 5m
CREATE TABLE IF NOT EXISTS rollups_5m (
    id          INTEGER PRIMARY KEY,
    target_id   INTEGER NOT NULL REFERENCES targets(id) ON DELETE CASCADE,
    bucket_ts   INTEGER NOT NULL,
    name_id     INTEGER NOT NULL REFERENCES metric_names(id),
    min         REAL,
    max         REAL,
    avg         REAL,
    count       INTEGER,
    up_count    INTEGER NOT NULL DEFAULT 0,
    total_count INTEGER NOT NULL DEFAULT 0,
    UNIQUE(target_id, bucket_ts, name_id)
);

CREATE INDEX IF NOT EXISTS idx_rollups_5m_target_bucket ON rollups_5m(target_id, bucket_ts);

-- rollups 1h
CREATE TABLE IF NOT EXISTS rollups_1h (
    id          INTEGER PRIMARY KEY,
    target_id   INTEGER NOT NULL REFERENCES targets(id) ON DELETE CASCADE,
    bucket_ts   INTEGER NOT NULL,
    name_id     INTEGER NOT NULL REFERENCES metric_names(id),
    min         REAL,
    max         REAL,
    avg         REAL,
    count       INTEGER,
    up_count    INTEGER NOT NULL DEFAULT 0,
    total_count INTEGER NOT NULL DEFAULT 0,
    UNIQUE(target_id, bucket_ts, name_id)
);

CREATE INDEX IF NOT EXISTS idx_rollups_1h_target_bucket ON rollups_1h(target_id, bucket_ts);

-- rules
CREATE TABLE IF NOT EXISTS rules (
    id       INTEGER PRIMARY KEY,
    name     TEXT NOT NULL,
    selector TEXT NOT NULL DEFAULT '{}',
    metric   TEXT,
    op       TEXT CHECK(op IN ('<','<=','>','>=','==','!=','absent')),
    value    REAL,
    for_dur  TEXT,
    samples  INTEGER,
    severity TEXT NOT NULL DEFAULT 'warning' CHECK(severity IN ('warning','critical')),
    notify   INTEGER,  -- NULL=follow target, 1=force, 0=suppress
    enabled  INTEGER NOT NULL DEFAULT 1,
    created_at INTEGER NOT NULL DEFAULT (unixepoch()),
    updated_at INTEGER NOT NULL DEFAULT (unixepoch())
);

-- incidents
CREATE TABLE IF NOT EXISTS incidents (
    id                     INTEGER PRIMARY KEY,
    target_id              INTEGER NOT NULL REFERENCES targets(id),
    rule_id                INTEGER REFERENCES rules(id),
    kind                   TEXT NOT NULL CHECK(kind IN ('down','threshold','heartbeat_missed','cert')),
    severity               TEXT NOT NULL CHECK(severity IN ('warning','critical')),
    opened_at              INTEGER NOT NULL DEFAULT (unixepoch()),
    closed_at              INTEGER,
    ack_at                 INTEGER,
    ack_by                 TEXT,
    message                TEXT,
    notified               INTEGER NOT NULL DEFAULT 0,
    suppressed_by_target_id INTEGER REFERENCES targets(id),
    last_notified_at       INTEGER,
    ack_token              TEXT UNIQUE
);

CREATE INDEX IF NOT EXISTS idx_incidents_target ON incidents(target_id);
CREATE INDEX IF NOT EXISTS idx_incidents_open ON incidents(closed_at) WHERE closed_at IS NULL;

-- maintenance windows
CREATE TABLE IF NOT EXISTS maintenance (
    id         INTEGER PRIMARY KEY,
    selector   TEXT NOT NULL DEFAULT '{}',
    starts_at  INTEGER NOT NULL,
    ends_at    INTEGER NOT NULL,
    reason     TEXT,
    created_at INTEGER NOT NULL DEFAULT (unixepoch())
);

-- api_keys
CREATE TABLE IF NOT EXISTS api_keys (
    id          INTEGER PRIMARY KEY,
    name        TEXT NOT NULL,
    hash        TEXT NOT NULL UNIQUE,
    scope       TEXT NOT NULL CHECK(scope IN ('admin','read','ingest')),
    target_id   INTEGER REFERENCES targets(id),
    created_at  INTEGER NOT NULL DEFAULT (unixepoch()),
    last_used_at INTEGER
);

-- events (audit / SSE feed)
CREATE TABLE IF NOT EXISTS events (
    id         INTEGER PRIMARY KEY,
    ts         INTEGER NOT NULL DEFAULT (unixepoch()),
    kind       TEXT NOT NULL,
    target_id  INTEGER REFERENCES targets(id),
    payload    TEXT NOT NULL DEFAULT '{}'
);

CREATE INDEX IF NOT EXISTS idx_events_ts ON events(ts);
CREATE INDEX IF NOT EXISTS idx_events_target ON events(target_id);

-- schema version
CREATE TABLE IF NOT EXISTS schema_version (
    version INTEGER PRIMARY KEY
);

INSERT OR IGNORE INTO schema_version VALUES (1);
