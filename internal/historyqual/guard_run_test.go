package historyqual_test

import (
	"context"
	"github.com/cmetech/oscar-corrtest/internal/historyqual"
	"path/filepath"
	"testing"
	"time"
)

type guardRecordingInput struct{ recordingInput }

func (i *guardRecordingInput) SendGuard(ctx context.Context, p historyqual.Plan, e historyqual.Event, phase historyqual.GuardOffer, record historyqual.Recorder) error {
	q, err := historyqual.GuardRequest(p, e, phase)
	if err != nil {
		return err
	}
	if err := record(historyqual.Entry{Kind: "offer", EventID: e.ID, Request: &q}); err != nil {
		return err
	}
	i.sent = append(i.sent, e.ID)
	return record(historyqual.Entry{Kind: "offer-result", EventID: e.ID, Outcome: "accepted", StatusCode: 200})
}
func TestGuardRunnerWaitsForActualPredecessorAndRecordsPhaseBeforeOffer(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	origin := now
	p, _ := historyqual.CompileGuards("guard_runner", "lab", now.Add(time.Second))
	input := &guardRecordingInput{}
	options := historyqual.RunOptions{Plan: p, Directory: filepath.Join(t.TempDir(), "run"), ConfirmTarget: "lab", ExternalCleanup: true, Input: input, Observer: absentObserver{p: p, now: &now, origin: origin}, Now: func() time.Time { return now }, Wait: func(ctx context.Context, d time.Duration) error { now = now.Add(d); return nil }}
	if err := historyqual.RunQualification(context.Background(), options); err == nil {
		t.Fatal("missing predecessor accepted")
	}
	if len(input.sent) != 1 {
		t.Fatal("continued without actual predecessor", input.sent)
	}
	_, entries, err := historyqual.ReadLedger(options.Directory)
	if err != nil {
		t.Fatal(err)
	}
	phaseSeen := false
	for _, e := range entries {
		if e.Kind == "guard-ready" {
			phaseSeen = true
		}
		if e.Kind == "offer" && !phaseSeen {
			t.Fatal("source offered before durable phase proof")
		}
	}
	if !phaseSeen {
		t.Fatal("phase proof absent")
	}
}

type guardSlowObserver struct{ absentObserver }

func (o guardSlowObserver) Collect(ctx context.Context, p historyqual.Plan) (historyqual.Snapshot, error) {
	if !o.now.Before(p.Start.Add(2 * time.Second)) {
		*o.now = o.now.Add(3 * time.Second)
	}
	return o.absentObserver.Collect(ctx, p)
}
func TestGuardRunnerRechecksFinalObservationDeadline(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	origin := now
	p, _ := historyqual.CompileGuards("guard_slow", "lab", now.Add(time.Second))
	input := &guardRecordingInput{}
	err := historyqual.RunQualification(context.Background(), historyqual.RunOptions{Plan: p, Directory: filepath.Join(t.TempDir(), "run"), ConfirmTarget: "lab", ExternalCleanup: true, Input: input, Observer: guardSlowObserver{absentObserver{p: p, now: &now, origin: origin}}, Now: func() time.Time { return now }, Wait: func(ctx context.Context, d time.Duration) error { now = now.Add(d); return nil }})
	if err == nil || len(input.sent) != 0 {
		t.Fatal("late source emitted", err, input.sent)
	}
}
func TestGuardRunnerCancellationKeepsAcceptedResponsibility(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	origin := now
	p, _ := historyqual.CompileGuards("guard_cancel", "lab", now.Add(time.Second))
	input := &guardRecordingInput{}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	dir := filepath.Join(t.TempDir(), "run")
	err := historyqual.RunQualification(ctx, historyqual.RunOptions{Plan: p, Directory: dir, ConfirmTarget: "lab", ExternalCleanup: true, Input: input, Observer: absentObserver{p: p, now: &now, origin: origin}, Now: func() time.Time { return now }, Wait: func(ctx context.Context, d time.Duration) error {
		if len(input.sent) > 0 {
			cancel()
			return ctx.Err()
		}
		now = now.Add(d)
		return nil
	}})
	if err == nil || len(input.sent) != 1 {
		t.Fatal("cancellation did not stop dependent source", err, input.sent)
	}
	_, entries, readErr := historyqual.ReadLedger(dir)
	if readErr != nil {
		t.Fatal(readErr)
	}
	if entries[len(entries)-1].Kind != "run-finished" || entries[len(entries)-1].Outcome != "inconclusive" {
		t.Fatal("cancellation evidence absent")
	}
}

type guardMutatingObserver struct {
	absentObserver
	t *testing.T
}

func (o guardMutatingObserver) Collect(ctx context.Context, p historyqual.Plan) (historyqual.Snapshot, error) {
	if o.now.Before(p.Start.Add(14 * time.Second)) {
		return o.absentObserver.Collect(ctx, p)
	}
	s := guardFirstSnapshot(o.t, p)
	s.CollectedAt = *o.now
	s.Database.ServerTime = *o.now
	s.Database.Uptime = 100 + uint64(o.now.Sub(o.origin)/time.Second)
	s.Database.Host = "lab-db"
	s.Receipts = []historyqual.Receipt{guardReceipt(o.t, p, p.Events[0], p.Start.Add(3*time.Second), false), guardReceipt(o.t, p, p.Events[0], p.Start.Add(13*time.Second), true)}
	if !o.now.Before(p.Start.Add(16 * time.Second)) {
		s.Histories[0].GuardState.OccurrenceCount++
	}
	return s, nil
}
func TestGuardRunnerStopsOnChangedRetainedCheckpoint(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	origin := now
	p, _ := historyqual.CompileGuards("guard_changed", "lab", now.Add(time.Second))
	input := &guardRecordingInput{}
	dir := filepath.Join(t.TempDir(), "run")
	err := historyqual.RunQualification(context.Background(), historyqual.RunOptions{Plan: p, Directory: dir, ConfirmTarget: "lab", ExternalCleanup: true, Input: input, Observer: guardMutatingObserver{absentObserver{p: p, now: &now, origin: origin}, t}, Now: func() time.Time { return now }, Wait: func(ctx context.Context, d time.Duration) error { now = now.Add(d); return nil }})
	if err == nil || len(input.sent) != 1 {
		t.Fatal("changed prerequisite emitted dependent source", err, input.sent)
	}
	_, entries, readErr := historyqual.ReadLedger(dir)
	if readErr != nil {
		t.Fatal(readErr)
	}
	found := false
	for _, e := range entries {
		if e.Snapshot != nil && len(e.Snapshot.Histories) > 0 && e.Snapshot.Histories[0].GuardState.OccurrenceCount == 2 {
			found = true
		}
	}
	if !found {
		t.Fatal("changed checkpoint lost from evidence")
	}
}
