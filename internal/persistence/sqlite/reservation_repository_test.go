package sqlite

import (
	"context"
	"errors"
	"io/fs"
	"strings"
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
	// A recovery retry loop repeats the mark; only the transition is recorded.
	if err := d.MarkCampaignCleanupUnknown(ctx, "camp_u", time.Now(), "worker shutdown unconfirmed"); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := d.db.QueryRow(`SELECT count(*) FROM campaign_events WHERE campaign_id='camp_u' AND type='campaign.recovery'`).Scan(&n); err != nil || n != 1 {
		t.Fatalf("recovery events %d, want 1: %v", n, err)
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

// TestPruneReservationsProbesOwnerKeys guards the 4 GB production ledger:
// pruning runs on every reservation and must look owners up by primary key,
// never scan runs or campaigns.
func TestPruneReservationsProbesOwnerKeys(t *testing.T) {
	d := openCampaignDB(t)
	rows, err := d.db.Query(`EXPLAIN QUERY PLAN ` + pruneReservations)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var id, parent, unused int
		var detail string
		if err := rows.Scan(&id, &parent, &unused, &detail); err != nil {
			t.Fatal(err)
		}
		if strings.HasPrefix(detail, "SCAN") && !strings.Contains(detail, "target_reservations") {
			t.Fatalf("prune scans an owner table: %q", detail)
		}
	}
}

// TestCreateRunReservedIsAtomic: a refused reservation leaves no run row, and
// abandoning a queued run ends it NOT_REQUIRED and frees its reservation.
func TestCreateRunReservedIsAtomic(t *testing.T) {
	ctx, d := context.Background(), openCampaignDB(t)
	now := time.Now().UTC()
	newCampaign(t, d, "camp_r")
	if err := d.ReserveTarget(ctx, "t1", "camp_r", ReservationCampaign, now); err != nil {
		t.Fatal(err)
	}
	run := domain.Run{ID: "run_0000000000000000000000000a", ShortToken: "0000000a", TargetID: "t1", Status: domain.RunQueued,
		CleanupStatus: domain.CleanupNotRequired, HarnessVersion: "test", CreatedAt: now, UpdatedAt: now}
	if err := d.CreateRunReserved(ctx, run); !errors.Is(err, ErrTargetReserved) {
		t.Fatalf("run beside a campaign: %v", err)
	}
	if _, err := d.GetRun(ctx, run.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("refused run left a row: %v", err)
	}
	run.TargetID = "t2"
	if err := d.CreateTarget(ctx, domain.Target{ID: "t2", DisplayName: "Lab", BaseURL: "https://oscar.example", APIProfile: "public-v1",
		Credential: domain.CredentialRef{Kind: domain.CredentialEnvironment, Reference: "K"}, CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatal(err)
	}
	if err := d.CreateRunReserved(ctx, run); err != nil {
		t.Fatal(err)
	}
	if held, _ := d.TargetReservations(ctx, "t2"); len(held) != 1 {
		t.Fatalf("reservation not held: %v", held)
	}
	if err := d.AbandonQueuedRun(ctx, run.ID, now, "compile failed"); err != nil {
		t.Fatal(err)
	}
	got, err := d.GetRun(ctx, run.ID)
	if err != nil || got.Status != domain.RunInterrupted || got.CleanupStatus != domain.CleanupNotRequired {
		t.Fatalf("abandoned run: %+v %v", got, err)
	}
	if held, _ := d.TargetReservations(ctx, "t2"); len(held) != 0 {
		t.Fatalf("abandoned run kept its reservation: %v", held)
	}
}

// TestCompletionReleasesReservationEagerly is OSC-507: a precheck completing
// CLEAN (camp_a08b237f54b43c2a) left its row in target_reservations until the
// next admission pruned it. Completion with verified cleanup must delete the
// row itself; DIRTY or UNKNOWN must keep it.
func TestCompletionReleasesReservationEagerly(t *testing.T) {
	ctx, d := context.Background(), openCampaignDB(t)
	now := time.Now()
	rows := func() int {
		var n int
		if err := d.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM target_reservations`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	complete := func(id string, cleanup domain.CleanupStatus) {
		newCampaign(t, d, id)
		if err := d.ReserveTarget(ctx, "t_"+id, id, ReservationCampaign, now); err != nil {
			t.Fatal(err)
		}
		for _, s := range []domain.CampaignStatus{domain.CampaignRunning, domain.CampaignDraining, domain.CampaignCleaningUp} {
			if err := d.TransitionCampaign(ctx, id, s, now, "x"); err != nil {
				t.Fatal(err)
			}
		}
		if err := d.CompleteCampaign(ctx, id, domain.VerdictPass, cleanup, true, nil, nil, now); err != nil {
			t.Fatal(err)
		}
	}
	complete("camp_dirty", domain.CleanupDirty)
	complete("camp_unknown", domain.CleanupUnknown)
	if n := rows(); n != 2 {
		t.Fatalf("DIRTY and UNKNOWN must hold: %d rows", n)
	}
	complete("camp_clean", domain.CleanupClean)
	if n := rows(); n != 2 {
		t.Fatalf("CLEAN completion left its row: %d rows", n)
	}
	if err := d.SetCampaignCleanup(ctx, "camp_dirty", domain.CleanupClean, now, "retry"); err != nil {
		t.Fatal(err)
	}
	if n := rows(); n != 1 {
		t.Fatalf("cleanup retry to CLEAN left its row: %d rows", n)
	}
	if err := d.ReserveTarget(ctx, "t_camp_clean", "camp_next", ReservationCampaign, now); err != nil {
		t.Fatalf("second admission on the released target: %v", err)
	}
}

// TestTargetDisposableRoundTrips is OSC-494: the operator's disposable flag
// persists; an existing target reads as not disposable.
func TestTargetDisposableRoundTrips(t *testing.T) {
	ctx, d := context.Background(), openCampaignDB(t)
	now := time.Now().UTC()
	for id, disposable := range map[string]bool{"t_lab": true, "t_prod": false} {
		if err := d.CreateTarget(ctx, domain.Target{ID: id, DisplayName: id, BaseURL: "https://oscar.example", APIProfile: "public-v1",
			Credential: domain.CredentialRef{Kind: domain.CredentialEnvironment, Reference: "K"}, Disposable: disposable, CreatedAt: now, UpdatedAt: now}); err != nil {
			t.Fatal(err)
		}
		got, err := d.GetTarget(ctx, id)
		if err != nil || got.Disposable != disposable {
			t.Fatalf("%s disposable=%v err=%v", id, got.Disposable, err)
		}
	}
}

// TestSharedReservations is OSC-494 AC-2/AC-3: step-only campaigns share a
// target through one atomic ledger reservation each; a lane campaign takes it
// alone and refuses (and is refused by) any other holder, naming it.
func TestSharedReservations(t *testing.T) {
	ctx, d := context.Background(), openCampaignDB(t)
	now := time.Now()
	c := func(id string) domain.Campaign {
		return domain.Campaign{ID: id, ScenarioID: "s", ScenarioHash: "h", Trigger: "cli", RunBy: "agent", TriggerIdentity: "me",
			Status: domain.CampaignPrecheck, StartedAt: now}
	}
	if err := d.CreateCampaignReservedShared(ctx, c("camp_s1"), "t1"); err != nil {
		t.Fatal(err)
	}
	if err := d.CreateCampaignReservedShared(ctx, c("camp_s2"), "t1"); err != nil {
		t.Fatalf("second step-only run must share: %v", err)
	}
	err := d.CreateCampaignReserved(ctx, c("camp_lanes"), "t1")
	if !errors.Is(err, ErrTargetReserved) || !strings.Contains(err.Error(), "camp_s1") {
		t.Fatalf("lane run beside step-only runs: %v", err)
	}
	if _, err := d.GetCampaign(ctx, "camp_lanes"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("refused campaign left a row: %v", err)
	}
	if err := d.CreateCampaignReserved(ctx, c("camp_lanes"), "t2"); err != nil {
		t.Fatal(err)
	}
	if err := d.CreateCampaignReservedShared(ctx, c("camp_s3"), "t2"); !errors.Is(err, ErrTargetReserved) {
		t.Fatalf("step-only run beside a lane run: %v", err)
	}
	// A shared owner completing CLEAN releases only its own row.
	for _, s := range []domain.CampaignStatus{domain.CampaignRunning, domain.CampaignDraining, domain.CampaignCleaningUp} {
		if err := d.TransitionCampaign(ctx, "camp_s1", s, now, "x"); err != nil {
			t.Fatal(err)
		}
	}
	if err := d.CompleteCampaign(ctx, "camp_s1", domain.VerdictPass, domain.CleanupClean, false, nil, nil, now); err != nil {
		t.Fatal(err)
	}
	if held, _ := d.TargetReservations(ctx, "t1"); len(held) != 1 || held[0].OwnerID != "camp_s2" || held[0].Kind != ReservationShared {
		t.Fatalf("after camp_s1 completed: %+v", held)
	}
}
