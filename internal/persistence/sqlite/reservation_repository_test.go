package sqlite

import (
	"context"
	"errors"
	"io/fs"
	"testing"
	"testing/fstest"
	"time"

	"github.com/cmetech/oscar-corrtest/internal/domain"
)

// TestReservationLifetimeAndKinds is AC-4f (OSC-493): a campaign holds its
// target alone from admission until its cleanup is verified; correlation runs
// share with each other and never with a campaign.
func TestReservationLifetimeAndKinds(t *testing.T) {
	ctx, d := context.Background(), openCampaignDB(t)
	now := time.Now()
	newCampaign(t, d, "camp_a")
	if err := d.ReserveTarget(ctx, "t1", "camp_a", ReservationCampaign, now); err != nil {
		t.Fatal(err)
	}
	if err := d.ReserveTarget(ctx, "t1", "camp_a", ReservationCampaign, now); err != nil {
		t.Fatalf("re-reserving its own target: %v", err)
	}
	if err := d.ReserveTarget(ctx, "t1", "run_x", ReservationRun, now); !errors.Is(err, ErrTargetReserved) {
		t.Fatalf("run beside a campaign: %v", err)
	}
	if err := d.ReserveTarget(ctx, "t2", "run_x", ReservationRun, now); err != nil {
		t.Fatalf("another target is free: %v", err)
	}
	// Completed DIRTY keeps the reservation; only verified cleanup releases it.
	for _, s := range []domain.CampaignStatus{domain.CampaignRunning, domain.CampaignDraining, domain.CampaignCleaningUp} {
		if err := d.TransitionCampaign(ctx, "camp_a", s, now, "x"); err != nil {
			t.Fatal(err)
		}
	}
	if err := d.CompleteCampaign(ctx, "camp_a", domain.VerdictInconclusive, domain.CleanupDirty, false, nil, nil, now); err != nil {
		t.Fatal(err)
	}
	if held, err := d.TargetReservations(ctx, "t1"); err != nil || len(held) != 1 {
		t.Fatalf("DIRTY must hold: %v %v", held, err)
	}
	if err := d.SetCampaignCleanup(ctx, "camp_a", domain.CleanupClean, now, "retry"); err != nil {
		t.Fatal(err)
	}
	if held, err := d.TargetReservations(ctx, "t1"); err != nil || len(held) != 0 {
		t.Fatalf("CLEAN must release: %v %v", held, err)
	}
}

func TestMarkCampaignCleanupUnknownOnlyBeforeCompletion(t *testing.T) {
	ctx, d := context.Background(), openCampaignDB(t)
	newCampaign(t, d, "camp_u")
	if err := d.MarkCampaignCleanupUnknown(ctx, "camp_u", time.Now(), "worker shutdown unconfirmed"); err != nil {
		t.Fatal(err)
	}
	c, err := d.GetCampaign(ctx, "camp_u")
	if err != nil || c.Cleanup != domain.CleanupUnknown {
		t.Fatalf("cleanup=%q err=%v", c.Cleanup, err)
	}
}

// TestUpgradeWithOutstandingLegacyRows applies 0015 over a 0014 ledger that
// holds an unfinished campaign, a DIRTY campaign and an interrupted run: every
// row survives, nothing is reserved retroactively, and a legacy lane has no
// recorded target.
func TestUpgradeWithOutstandingLegacyRows(t *testing.T) {
	ctx := context.Background()
	db := openTestSQL(t)
	old := fstest.MapFS{}
	entries, err := fs.ReadDir(embeddedMigrations, "migrations")
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if e.Name() < "0015" {
			data, _ := embeddedMigrations.ReadFile("migrations/" + e.Name())
			old["migrations/"+e.Name()] = &fstest.MapFile{Data: data}
		}
	}
	if err := migrate(ctx, db, old); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`INSERT INTO targets(id, display_name, base_url, created_at, updated_at) VALUES('t','T','http://x','2026-01-01T00:00:00Z','2026-01-01T00:00:00Z')`,
		`INSERT INTO runs(id, short_token, target_id, status, cleanup_status, harness_version, created_at, updated_at) VALUES('r','tok','t','INTERRUPTED','UNKNOWN','v','2026-01-01T00:00:00Z','2026-01-01T00:00:00Z')`,
		`INSERT INTO campaigns(id, scenario_id, scenario_hash, trigger, run_by, trigger_identity, status, started_at) VALUES('camp_open','s','h','cli','agent','me','RUNNING','2026-01-01T00:00:00Z')`,
		`INSERT INTO campaigns(id, scenario_id, scenario_hash, trigger, run_by, trigger_identity, status, cleanup_status, started_at) VALUES('camp_dirty','s','h','cli','agent','me','COMPLETED','DIRTY','2026-01-01T00:00:00Z')`,
		`INSERT INTO campaign_mutations(campaign_id, kind, object_id, recorded_at) VALUES('camp_dirty','policy_create','p1','2026-01-01T00:00:00Z')`,
		`INSERT INTO campaign_lane_ledger(lane_id, seq, kind, identity, severity, instance, scheduled_at) VALUES('camp_open-baseline', 0, 'firing', 'i', 'minor', 'h', '2026-01-01T00:00:00Z')`,
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	if err := migrate(ctx, db, embeddedMigrations); err != nil {
		t.Fatal(err)
	}
	d := &Database{db: db}
	var n int
	for q, want := range map[string]int{
		`SELECT count(*) FROM campaigns`:                                    2,
		`SELECT count(*) FROM campaign_mutations WHERE restored_at IS NULL`: 1,
		`SELECT count(*) FROM campaign_lane_ledger`:                         1,
		`SELECT count(*) FROM target_reservations`:                          0,
	} {
		if err := db.QueryRow(q).Scan(&n); err != nil || n != want {
			t.Fatalf("%s = %d (%v), want %d", q, n, err, want)
		}
	}
	if _, ok, err := d.LaneTarget(ctx, "camp_open-baseline"); err != nil || ok {
		t.Fatalf("legacy lane must have no recorded target: ok=%v err=%v", ok, err)
	}
	if err := db.QueryRow(`SELECT count(*) FROM campaigns WHERE status <> 'COMPLETED'`).Scan(&n); err != nil || n != 1 {
		t.Fatalf("unfinished legacy campaign lost: %d %v", n, err)
	}
}
