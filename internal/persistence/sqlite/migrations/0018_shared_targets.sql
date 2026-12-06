-- OSC-494: an operator marks a target disposable; CorrTest may change its
-- global settings only there. Absent means false.
ALTER TABLE targets ADD COLUMN disposable INTEGER NOT NULL DEFAULT 0;

-- Step-only campaigns hold a shared reservation (OSC-494). SQLite cannot
-- alter a CHECK, so rebuild the table.
CREATE TABLE target_reservations_new (
    target_id TEXT NOT NULL,
    owner_id TEXT NOT NULL CHECK (length(owner_id) > 0),
    kind TEXT NOT NULL CHECK (kind IN ('campaign', 'run', 'shared')),
    created_at TEXT NOT NULL,
    PRIMARY KEY (target_id, owner_id)
) STRICT;
INSERT INTO target_reservations_new SELECT target_id, owner_id, kind, created_at FROM target_reservations;
DROP TABLE target_reservations;
ALTER TABLE target_reservations_new RENAME TO target_reservations;

-- AC-1: campaigns.target_id (added by 0017, OSC-497) stores the target a
-- campaign was admitted on, so cleanup and recovery address it even if the
-- service's default target changes.
