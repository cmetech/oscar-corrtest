-- OSC-491: saved campaign scenarios are immutable versions. Each version keeps
-- the exact file bytes and the correlation documents its references resolved
-- to when saved; a campaign records the name, version and version hash it ran.
CREATE TABLE campaign_scenario_versions (
    name TEXT NOT NULL CHECK (length(name) > 0),
    version INTEGER NOT NULL CHECK (version > 0),
    sha256 TEXT NOT NULL CHECK (length(sha256) = 64),
    source BLOB NOT NULL,
    documents_json TEXT NOT NULL CHECK (json_valid(documents_json)),
    created_at TEXT NOT NULL,
    PRIMARY KEY (name, version),
    UNIQUE (name, sha256)
) STRICT;

CREATE TRIGGER campaign_scenario_versions_no_update BEFORE UPDATE ON campaign_scenario_versions
BEGIN SELECT RAISE(ABORT, 'campaign scenario versions are immutable'); END;

CREATE TRIGGER campaign_scenario_versions_no_delete BEFORE DELETE ON campaign_scenario_versions
BEGIN SELECT RAISE(ABORT, 'campaign scenario versions are immutable'); END;

ALTER TABLE campaigns ADD COLUMN scenario_version TEXT NOT NULL DEFAULT '';
ALTER TABLE campaigns ADD COLUMN scenario_version_hash TEXT NOT NULL DEFAULT '';
