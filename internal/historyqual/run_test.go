package historyqual_test

import (
	"context"
	"github.com/cmetech/oscar-corrtest/internal/historyqual"
	"path/filepath"
	"testing"
	"time"
)

type absentObserver struct {
	p      historyqual.Plan
	now    *time.Time
	origin time.Time
}

func (o absentObserver) Inspect(context.Context) (historyqual.DatabaseInfo, error) {
	return historyqual.DatabaseInfo{Host: "lab-db", ServerID: "uuid", ClearSchema: true, ServerTime: *o.now, Uptime: 100 + uint64(o.now.Sub(o.origin)/time.Second)}, nil
}
func (o absentObserver) Collect(ctx context.Context, p historyqual.Plan) (historyqual.Snapshot, error) {
	info, _ := o.Inspect(ctx)
	return historyqual.Snapshot{RunID: p.RunID, Target: p.Target, Database: info, CollectedAt: *o.now, SchemaClearSegments: true}, nil
}

type recordingInput struct{ sent []string }

func (i *recordingInput) Send(ctx context.Context, p historyqual.Plan, e historyqual.Event, record historyqual.Recorder) error {
	req := e.Request(p)
	if err := record(historyqual.Entry{Kind: "offer", EventID: e.ID, Request: &req}); err != nil {
		return err
	}
	i.sent = append(i.sent, e.ID)
	return record(historyqual.Entry{Kind: "offer-result", EventID: e.ID, Outcome: "accepted", StatusCode: 200})
}

func TestRunnerStopsAfterInitialSmokeCannotProveNativeDelivery(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	origin := now
	p, _ := historyqual.Compile("run419", "lab", now.Add(time.Second), 2, 15, 10)
	input := &recordingInput{}
	observer := absentObserver{p: p, now: &now, origin: origin}
	options := historyqual.RunOptions{Plan: p, Directory: filepath.Join(t.TempDir(), "run"), ConfirmTarget: "lab", ExternalCleanup: true, Input: input, Observer: observer, Now: func() time.Time { return now }, Wait: func(ctx context.Context, d time.Duration) error { now = now.Add(d); return nil }, Settle: time.Second}
	if err := historyqual.RunQualification(context.Background(), options); err == nil {
		t.Fatal("missing real native smoke accepted")
	}
	if len(input.sent) != 1 {
		t.Fatal("broad traffic continued without smoke", input.sent)
	}
	_, entries, err := historyqual.ReadLedger(options.Directory)
	if err != nil {
		t.Fatal(err)
	}
	if entries[len(entries)-1].Kind != "run-finished" || entries[len(entries)-1].Outcome != "inconclusive" {
		t.Fatal(entries[len(entries)-1])
	}
}

func TestRunnerRequiresCleanupAcknowledgmentBeforeCreatingTraffic(t *testing.T) {
	p, _ := historyqual.Compile("run419", "lab", time.Now().UTC().Add(time.Second), 2, 15, 10)
	input := &recordingInput{}
	if err := historyqual.RunQualification(context.Background(), historyqual.RunOptions{Plan: p, ConfirmTarget: "lab", Input: input}); err == nil || len(input.sent) != 0 {
		t.Fatal("missing cleanup responsibility accepted")
	}
}

type slowPreOfferObserver struct {
	absentObserver
	atBoundary int
}

func (o *slowPreOfferObserver) Collect(ctx context.Context, p historyqual.Plan) (historyqual.Snapshot, error) {
	if o.now.Equal(p.Start.Add(15 * time.Second)) {
		o.atBoundary++
		if o.atBoundary == 2 {
			*o.now = o.now.Add(3 * time.Second)
		}
	}
	s, _ := o.absentObserver.Collect(ctx, p)
	if o.now.After(p.Start.Add(2 * time.Second)) {
		ref := historyqual.EpisodeRef{Authority: "a", Episode: "e", Generation: 1, Variant: 1}
		source := p.Events[0].Request(p).Labels["oscar_test_event_id"]
		first := historyqual.Receipt{ID: "f", CallbackID: "cf", Source: source, NativeFingerprint: "fp", NativeStart: p.Start, NativeState: "firing", State: "complete", Disposition: "created", HistoryID: "h", ObservedAt: p.Start.Add(time.Second), LifecycleSeq: 1, EpisodeRef: ref}
		terminal := first
		terminal.ID = "r"
		terminal.CallbackID = "cr"
		terminal.NativeState = "resolved"
		terminal.LifecycleSeq = 2
		terminal.ObservedAt = p.Start.Add(2 * time.Second)
		s.Receipts = []historyqual.Receipt{first, terminal}
	}
	return s, nil
}
func TestRunnerRechecksPacingAfterFinalPreOfferCollection(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	origin := now
	p, _ := historyqual.Compile("run419", "lab", now.Add(time.Second), 2, 15, 10)
	input := &recordingInput{}
	observer := &slowPreOfferObserver{absentObserver: absentObserver{p: p, now: &now, origin: origin}}
	err := historyqual.RunQualification(context.Background(), historyqual.RunOptions{Plan: p, Directory: filepath.Join(t.TempDir(), "run"), ConfirmTarget: "lab", ExternalCleanup: true, Input: input, Observer: observer, Now: func() time.Time { return now }, Wait: func(ctx context.Context, d time.Duration) error { now = now.Add(d); return nil }, Settle: time.Second})
	if err == nil || len(input.sent) != 1 {
		t.Fatal("late observation was followed by an out-of-window offer", input.sent, err)
	}
}

type changingCounterObserver struct {
	absentObserver
	calls int
}

func (o *changingCounterObserver) Inspect(ctx context.Context) (historyqual.DatabaseInfo, error) {
	info, err := o.absentObserver.Inspect(ctx)
	n := uint64(8)
	info.Counters = historyqual.DatabaseCounters{Deadlocks: &n, RowLockWaits: &n, RowLockTimeMS: &n}
	return info, err
}
func (o *changingCounterObserver) Collect(ctx context.Context, p historyqual.Plan) (historyqual.Snapshot, error) {
	snapshot, err := o.absentObserver.Collect(ctx, p)
	values := []uint64{8, 1, 10}
	n := values[min(o.calls, len(values)-1)]
	o.calls++
	snapshot.Database.Counters = historyqual.DatabaseCounters{Deadlocks: &n, RowLockWaits: &n, RowLockTimeMS: &n}
	return snapshot, err
}
func TestRunnerRetainsCounterOnlyResetWhenReceiptFactsDoNotChange(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	origin := now
	p, _ := historyqual.Compile("counter419", "lab", now.Add(time.Second), 2, 15, 10)
	observer := &changingCounterObserver{absentObserver: absentObserver{p: p, now: &now, origin: origin}}
	directory := filepath.Join(t.TempDir(), "run")
	_ = historyqual.RunQualification(context.Background(), historyqual.RunOptions{Plan: p, Directory: directory, ConfirmTarget: "lab", ExternalCleanup: true, Input: &recordingInput{}, Observer: observer, Now: func() time.Time { return now }, Wait: func(_ context.Context, d time.Duration) error { now = now.Add(d); return nil }})
	_, entries, err := historyqual.ReadLedger(directory)
	if err != nil {
		t.Fatal(err)
	}
	var baseline historyqual.DatabaseInfo
	var observations []historyqual.DatabaseInfo
	for _, entry := range entries {
		if entry.Database != nil {
			baseline = *entry.Database
		}
		if entry.Snapshot != nil {
			observations = append(observations, entry.Snapshot.Database)
		}
	}
	if result := historyqual.MeasureDatabase(baseline, observations); result.Status != "RESET" {
		t.Fatal("observed counter reset lost from retained evidence", result)
	}
}
