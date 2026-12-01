package runtime

import (
	"context"
	"errors"
	"fmt"
	"github.com/cmetech/oscar-corrtest/internal/snmpload"
	"testing"
	"time"
)

func TestHotFixtureResumeIsBoundAndSingleUse(t *testing.T) {
	r := &Runtime{hotFixtures: map[string]*hotFixtureWait{}}
	m := snmpload.FixtureManifest{RunID: "run", TargetHost: "lab", Rows: []snmpload.FixtureRow{{HistoryID: "aged"}}}
	wait := &hotFixtureWait{manifest: m, ready: make(chan snmpload.FixtureEvidence, 1)}
	r.hotFixtures["run"] = wait
	good := snmpload.FixtureEvidence{RunID: "run", TargetHost: "lab", Rows: []snmpload.FixtureCount{{HistoryID: "aged", Receipts: 55000}}}
	good.ResolvedRows = []snmpload.FixtureCount{{HistoryID: snmpload.ResolvedFixtureID("run", "aged"), Receipts: 55000}}
	bad := good
	bad.RunID = "other"
	if r.ResumeTrapLoad(context.Background(), "run", bad) == nil {
		t.Fatal("wrong run resumed")
	}
	select {
	case <-wait.ready:
		t.Fatal("bad evidence released traffic")
	default:
	}
	if err := r.ResumeTrapLoad(context.Background(), "run", good); err != nil {
		t.Fatal(err)
	}
	if r.ResumeTrapLoad(context.Background(), "run", good) == nil {
		t.Fatal("second resume accepted")
	}
	if (<-wait.ready).Rows[0].HistoryID != "aged" {
		t.Fatal("lost evidence")
	}
}

func TestHotProgressRejectsStallAndCountRegression(t *testing.T) {
	now := time.Now()
	p := newHotProgress([]snmpload.Observation{{OccurrenceCount: 1}}, now)
	if err := p.check([]snmpload.Observation{{OccurrenceCount: 2}}, now.Add(time.Second), time.Minute); err != nil {
		t.Fatal(err)
	}
	if p.check([]snmpload.Observation{{OccurrenceCount: 2}}, now.Add(62*time.Second), time.Minute) == nil {
		t.Fatal("stalled key accepted")
	}
	if p.check([]snmpload.Observation{{OccurrenceCount: 1}}, now.Add(2*time.Second), time.Minute) == nil {
		t.Fatal("regressing occurrence count accepted")
	}
}

func TestFixtureBarrierPersistenceFailureRetainsNoResumeGate(t *testing.T) {
	r := &Runtime{}
	_, err := r.awaitHotFixture(context.Background(), snmpload.FixtureManifest{RunID: "run"}, func(string, any) error { return fmt.Errorf("storage unavailable") })
	var storageError *hotStorageError
	if !errors.As(err, &storageError) || r.TrapLoadAwaitingFixture("run") {
		t.Fatal("storage failure lost or gate retained")
	}
}
