-- OSC-497: favorites, saved suites, release labels and baselines. Additive only.
ALTER TABLE campaigns ADD COLUMN release_label TEXT NOT NULL DEFAULT '';
ALTER TABLE campaigns ADD COLUMN target_id TEXT NOT NULL DEFAULT '';
ALTER TABLE campaigns ADD COLUMN baseline_json TEXT CHECK (baseline_json IS NULL OR json_valid(baseline_json));

CREATE TABLE campaign_favorites (
    scenario TEXT PRIMARY KEY CHECK (length(scenario) > 0),
    created_at TEXT NOT NULL
) STRICT;

CREATE TABLE campaign_suites (
    name TEXT PRIMARY KEY CHECK (length(name) > 0),
    members_json TEXT NOT NULL CHECK (json_valid(members_json)),
    updated_at TEXT NOT NULL
) STRICT;

-- members_json is frozen at start; only outcomes are filled in afterwards.
CREATE TABLE campaign_suite_runs (
    id TEXT PRIMARY KEY CHECK (length(id) > 0),
    suite TEXT NOT NULL,
    release_label TEXT NOT NULL,
    target_id TEXT NOT NULL,
    status TEXT NOT NULL CHECK (status IN ('RUNNING', 'COMPLETED', 'INTERRUPTED')),
    verdict TEXT,
    members_json TEXT NOT NULL CHECK (json_valid(members_json)),
    comparison_json TEXT CHECK (comparison_json IS NULL OR json_valid(comparison_json)),
    started_at TEXT NOT NULL,
    ended_at TEXT
) STRICT;
