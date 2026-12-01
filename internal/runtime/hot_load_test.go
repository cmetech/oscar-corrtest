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

func TestFixtureBarrierPersistenceFailureRetainsNoResumeGate(t *testing.T) {
	r := &Runtime{}
	_, err := r.awaitHotFixture(context.Background(), snmpload.FixtureManifest{RunID: "run"}, func(string, any) error { return fmt.Errorf("storage unavailable") })
	var storageError *hotStorageError
	if !errors.As(err, &storageError) || r.TrapLoadAwaitingFixture("run") {
		t.Fatal("storage failure lost or gate retained")
	}
}

func TestReceiptFeedRejectsForeignAndPersistsBeforeAccepting(t *testing.T) {
	now := time.Now().UTC()
	r := &Runtime{}
	m := snmpload.FixtureManifest{RunID: "run", TargetHost: "lab", Rows: []snmpload.FixtureRow{{HistoryID: "hot"}}, Controls: []snmpload.FixtureRow{{HistoryID: "control"}}}
	saved := 0
	r.prepareReceiptFeed(m, func(string, any) error { saved++; return nil })
	sample := snmpload.ReceiptSample{RunID: "run", TargetHost: "lab", DatabaseHost: "db", DatabaseUptime: 1000, Sequence: 1, CapturedAt: now, Since: now, Rows: []snmpload.ReceiptCount{{HistoryID: "hot"}, {HistoryID: "control"}}}
	bad := sample
	bad.RunID = "other"
	if r.SubmitReceiptSample(context.Background(), "run", bad) == nil || saved != 0 {
		t.Fatal("foreign evidence persisted")
	}
	if err := r.SubmitReceiptSample(context.Background(), "run", sample); err != nil || saved != 1 {
		t.Fatalf("sample not retained: %v", err)
	}
	if err := r.startReceiptFeed("run", now); err != nil {
		t.Fatal(err)
	}
	r.receiptFeeds["run"].event = func(string, any) error { return errors.New("disk failed") }
	sample.Sequence++
	sample.CapturedAt = now.Add(time.Second)
	if r.SubmitReceiptSample(context.Background(), "run", sample) == nil {
		t.Fatal("storage failure accepted")
	}
	var storageError *hotStorageError
	if !errors.As(r.checkReceiptFeed("run", now), &storageError) {
		t.Fatal("storage failure not fatal")
	}
}
