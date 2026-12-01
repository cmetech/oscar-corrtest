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
