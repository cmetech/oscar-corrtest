-- OSC-493: the service owns runs. A target reservation lives from admission
-- until its owner (a campaign or a correlation run) has verified cleanup; a
-- worker lane records the target host and worker boot it was admitted on, so
-- recovery traffic is refused against any other target. Additive only.
CREATE TABLE target_reservations (
    target_id TEXT NOT NULL,
    owner_id TEXT NOT NULL CHECK (length(owner_id) > 0),
    kind TEXT NOT NULL CHECK (kind IN ('campaign', 'run')),
    created_at TEXT NOT NULL,
    PRIMARY KEY (target_id, owner_id)
) STRICT;

CREATE TABLE campaign_lane_targets (
    lane_id TEXT PRIMARY KEY CHECK (length(lane_id) > 0),
    target_host TEXT NOT NULL,
    boot_id TEXT NOT NULL,
    recorded_at TEXT NOT NULL
) STRICT;
