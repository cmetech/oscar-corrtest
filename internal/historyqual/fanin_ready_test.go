package historyqual_test

import (
	"context"
	"encoding/json"
	"path/filepath"
	"testing"
	"time"

	"github.com/cmetech/oscar-corrtest/internal/historyqual"
)

// A redundant collection at +14s used to delay the +15s calibration burst to
// +15.5s, despite complete predecessor proof already observed at +13.5s.
func TestFanInReadyAC1SkipsRedundantPollAndKeepsAll64OffersOnSchedule(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	p, err := historyqual.CompileFanIn("ready", "lab", now, 16, 1)
	if err != nil {
		t.Fatal(err)
	}
	o := &cadenceObserver{t: t, now: &now, origin: now, cost: 1500 * time.Millisecond,
		terminalReady: 11700 * time.Millisecond, first: map[string]historyqual.Receipt{}}
	input := &cadenceInput{now: &now, sent: map[string]time.Time{}}
	err = historyqual.RunQualification(context.Background(), historyqual.RunOptions{
		Plan: p, Directory: filepath.Join(t.TempDir(), "run"), ConfirmTarget: p.Target,
		ExternalCleanup: true, Input: input, Observer: o, Now: func() time.Time { return now },
		Wait: func(_ context.Context, d time.Duration) error { now = now.Add(d); return nil },
	})
	// Only prime proof is supplied. Exactly 16 primes and 64 calibration offers
	// may run, and missing calibration proof must still stop measurement.
	if err == nil || len(input.sent) != 80 {
		t.Fatalf("expected 80 offers then missing-calibration stop: %v, offers=%d", err, len(input.sent))
	}
	for _, e := range p.Events[:80] {
		want := p.Start.Add(time.Duration(e.Send) * time.Second)
		if got := input.sent[e.ID]; !got.Equal(want) {
			t.Fatalf("offer %s at %s, want fixed schedule %s", e.ID, got, want)
		}
	}
	for _, started := range o.starts {
		if started.After(p.Start.Add(12*time.Second)) && started.Before(p.Start.Add(15*time.Second)) {
			t.Fatalf("redundant poll after ready proof: %s", started)
		}
	}
	for _, r := range o.first {
		if r.NativeState == "resolved" && !r.ObservedAt.Equal(p.Start.Add(13500*time.Millisecond)) {
			t.Fatal("actual first-complete observation changed", r.ObservedAt)
		}
	}
}

// Model a slow collection whose receipt query completes late in the collection,
// so the first post-burst snapshot already proves the corresponding round.
type readySnapshotObserver struct {
	t      *testing.T
	now    *time.Time
	origin time.Time
	starts []time.Time
	first  map[string]historyqual.Receipt
	drift  string
}

func (o *readySnapshotObserver) Inspect(ctx context.Context) (historyqual.DatabaseInfo, error) {
	return (absentObserver{now: o.now, origin: o.origin}).Inspect(ctx)
}

func driftReadySnapshot(t *testing.T, s *historyqual.Snapshot, drift string) {
	t.Helper()
	switch drift {
	case "closed-history":
		s.Histories[0].Status = "resolved"
	case "changed-history":
		s.Histories[0].Fingerprint = "different-fingerprint"
	case "split-history":
		h := s.Histories[0]
		h.ID = "unexpected-second-history"
		s.Histories = append(s.Histories, h)
	case "unexpected-source":
		s.Receipts[len(s.Receipts)-1].Source = "unexpected-source"
	case "policy-mismatch":
		r := &s.Receipts[len(s.Receipts)-1]
		var policy map[string]any
		if err := json.Unmarshal(r.Proof.FanIn.Decision, &policy); err != nil {
			t.Fatal(err)
		}
		policy["serving_mode"] = "shadow"
		r.Proof.FanIn.Decision, _ = json.Marshal(policy)
	}
}

func (o *readySnapshotObserver) Collect(ctx context.Context, p historyqual.Plan) (historyqual.Snapshot, error) {
	o.starts = append(o.starts, *o.now)
	round := min(int(o.now.Sub(p.Start)/(15*time.Second)), p.Repeats+1)
	*o.now = o.now.Add(12 * time.Second)
	s := fanInSnapshot(o.t, p, round)
	s.CollectedAt = *o.now
	s.Database, _ = o.Inspect(ctx)
	s.SchemaClearSegments = s.Database.ClearSchema
	for i, r := range s.Receipts {
		if prior, ok := o.first[r.ID]; ok {
			s.Receipts[i] = prior
		} else {
			r.ObservedAt = *o.now
			o.first[r.ID], s.Receipts[i] = r, r
		}
	}
	if round > 0 {
		driftReadySnapshot(o.t, &s, o.drift)
	}
	return s, nil
}

func TestFanInReadyAC2AC3LatestProofAndPostBurstDrift(t *testing.T) {
	for _, drift := range []string{"", "closed-history", "changed-history", "split-history", "unexpected-source", "policy-mismatch"} {
		t.Run("drift-"+drift, func(t *testing.T) {
			now := time.Now().UTC().Truncate(time.Second)
			p, err := historyqual.CompileFanIn("ready-drift", "lab", now, 1, 1)
			if err != nil {
				t.Fatal(err)
			}
			o := &readySnapshotObserver{t: t, now: &now, origin: now, first: map[string]historyqual.Receipt{}, drift: drift}
			input := &cadenceInput{now: &now, sent: map[string]time.Time{}}
			err = historyqual.RunQualification(context.Background(), historyqual.RunOptions{
				Plan: p, Directory: filepath.Join(t.TempDir(), "run"), ConfirmTarget: p.Target,
				ExternalCleanup: true, Input: input, Observer: o, Now: func() time.Time { return now },
				Wait: func(_ context.Context, d time.Duration) error { now = now.Add(d); return nil },
			})
			want := 9
			if drift != "" {
				want = 5
			}
			if (err != nil) != (drift != "") || len(input.sent) != want {
				t.Fatalf("drift=%q: err=%v, offers=%d want=%d", drift, err, len(input.sent), want)
			}
			for _, e := range p.Events[:want] {
				if got := input.sent[e.ID]; !got.Equal(p.Start.Add(time.Duration(e.Send) * time.Second)) {
					t.Fatalf("offer %s moved: %s", e.ID, got)
				}
			}
			if len(o.starts) < 2 || !o.starts[1].Equal(p.Start.Add(15*time.Second)) {
				t.Fatal("polled again despite already-latest valid predecessor proof", o.starts)
			}
		})
	}
}

func TestFanInReadyAC3CancellationAfterProofPreventsBurst(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	p, _ := historyqual.CompileFanIn("ready-cancel", "lab", now, 1, 1)
	o := &readySnapshotObserver{t: t, now: &now, origin: now, first: map[string]historyqual.Receipt{}}
	input := &cadenceInput{now: &now, sent: map[string]time.Time{}}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	err := historyqual.RunQualification(ctx, historyqual.RunOptions{
		Plan: p, Directory: filepath.Join(t.TempDir(), "run"), ConfirmTarget: p.Target,
		ExternalCleanup: true, Input: input, Observer: o, Now: func() time.Time { return now },
		Wait: func(_ context.Context, d time.Duration) error { cancel(); return ctx.Err() },
	})
	if err == nil || len(input.sent) != 1 || len(o.starts) != 1 {
		t.Fatalf("canceled readiness emitted another offer or collected: %v %v %v", err, input.sent, o.starts)
	}
}

func TestFanInReadyAC4OfflineReplayRejectsPostReadinessDrift(t *testing.T) {
	p, _ := historyqual.CompileFanIn("ready-report", "lab", time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC), 1, 1)
	for _, drift := range []string{"", "closed-history", "changed-history", "split-history", "unexpected-source", "policy-mismatch"} {
		t.Run("drift-"+drift, func(t *testing.T) {
			entries := fanInLedger(t, p)
			for i := range entries {
				e := &entries[i]
				if e.Snapshot != nil && e.At.Equal(p.Start.Add(29*time.Second)) {
					driftReadySnapshot(t, e.Snapshot, drift)
					break
				}
			}
			r := historyqual.EvaluateLedger(p, entries, nil)
			if (r.Verdict == "PASS") != (drift == "") {
				t.Fatalf("replay accepted drift=%q: verdict=%s", drift, r.Verdict)
			}
		})
	}
}
