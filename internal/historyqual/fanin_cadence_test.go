package historyqual_test

import (
	"context"
	"encoding/json"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/cmetech/oscar-corrtest/internal/historyqual"
)

type cadenceObserver struct {
	t             *testing.T
	now           *time.Time
	origin        time.Time
	cost          time.Duration
	terminalReady time.Duration
	badPolicy     bool
	starts        []time.Time
	first         map[string]historyqual.Receipt
}

func (o *cadenceObserver) Inspect(ctx context.Context) (historyqual.DatabaseInfo, error) {
	return (absentObserver{now: o.now, origin: o.origin}).Inspect(ctx)
}

func (o *cadenceObserver) Collect(ctx context.Context, p historyqual.Plan) (historyqual.Snapshot, error) {
	started := *o.now
	o.starts = append(o.starts, started)
	*o.now = o.now.Add(o.cost)
	s := fanInSnapshot(o.t, p, 0)
	s.CollectedAt = *o.now
	s.Database, _ = o.Inspect(ctx)
	s.SchemaClearSegments = s.Database.ClearSchema
	var receipts []historyqual.Receipt
	for _, r := range s.Receipts {
		ready := r.ObservedAt
		if r.NativeState == "resolved" {
			ready = p.Start.Add(o.terminalReady)
		}
		if ready.After(started) {
			continue
		}
		if o.badPolicy {
			var policy map[string]any
			if err := json.Unmarshal(r.Proof.FanIn.Decision, &policy); err != nil {
				o.t.Fatal(err)
			}
			policy["serving_mode"] = "shadow"
			r.Proof.FanIn.Decision, _ = json.Marshal(policy)
		}
		if prior, ok := o.first[r.ID]; ok {
			r = prior
		} else {
			// Model the collector's first-complete timestamp after the query,
			// never the earlier admittedAt retained in the source proof.
			r.ObservedAt = *o.now
			o.first[r.ID] = r
		}
		receipts = append(receipts, r)
	}
	s.Receipts = receipts
	if len(receipts) == 0 {
		s.Histories, s.Pairs = nil, nil
	}
	return s, nil
}

type cadenceInput struct {
	mu   sync.Mutex
	now  *time.Time
	sent map[string]time.Time
}

func (i *cadenceInput) Send(_ context.Context, _ historyqual.Plan, e historyqual.Event, _ historyqual.Recorder) error {
	i.mu.Lock()
	defer i.mu.Unlock()
	i.sent[e.ID] = *i.now
	return nil
}

func runCadence(t *testing.T, cost, terminalReady time.Duration, badPolicy bool) (historyqual.Plan, *cadenceObserver, *cadenceInput, error) {
	t.Helper()
	now := time.Now().UTC().Truncate(time.Second)
	p, err := historyqual.CompileFanIn("cadence", "lab", now, 1, 1)
	if err != nil {
		t.Fatal(err)
	}
	o := &cadenceObserver{t: t, now: &now, origin: now, cost: cost, terminalReady: terminalReady, badPolicy: badPolicy, first: map[string]historyqual.Receipt{}}
	input := &cadenceInput{now: &now, sent: map[string]time.Time{}}
	err = historyqual.RunQualification(context.Background(), historyqual.RunOptions{
		Plan: p, Directory: filepath.Join(t.TempDir(), "run"), ConfirmTarget: p.Target,
		ExternalCleanup: true, Input: input, Observer: o, Now: func() time.Time { return now },
		Wait: func(_ context.Context, d time.Duration) error { now = now.Add(d); return nil },
	})
	return p, o, input, err
}

func TestFanInCadenceAC1AC2CountsCollectionTimeWithoutCatchUp(t *testing.T) {
	for _, cost := range []time.Duration{time.Second, 3 * time.Second} {
		t.Run(cost.String(), func(t *testing.T) {
			p, observer, input, err := runCadence(t, cost, time.Minute, false)
			if err == nil || len(input.sent) != 1 {
				t.Fatalf("missing terminal allowed another burst: %v %v", err, input.sent)
			}
			gap := max(2*time.Second, cost)
			for n, start := range observer.starts {
				if want := p.Start.Add(time.Duration(n) * gap); !start.Equal(want) {
					t.Fatalf("observation %d started %s, want %s (collection %s)", n, start, want, cost)
				}
				if !start.Before(p.Start.Add(15 * time.Second)) {
					t.Fatal("started a query at/after the fixed proof boundary", start)
				}
			}
			if len(observer.starts) != int((15*time.Second+gap-1)/gap) {
				t.Fatalf("unbounded or missing observations: %v", observer.starts)
			}
		})
	}
}

func TestFanInCadenceAC4TimelyProofKeepsFixedOffers(t *testing.T) {
	p, observer, input, err := runCadence(t, 900*time.Millisecond, 11700*time.Millisecond, false)
	// Only prime proof is supplied: calibration may start, but measurement may not.
	if err == nil || len(input.sent) != 5 {
		t.Fatalf("timely prime proof did not release exactly calibration: %v %v", err, input.sent)
	}
	for _, e := range p.Events[:5] {
		if got := input.sent[e.ID]; !got.Equal(p.Start.Add(time.Duration(e.Send) * time.Second)) {
			t.Fatalf("offer %s moved from fixed schedule: %s", e.ID, got)
		}
	}
	for _, r := range observer.first {
		if r.NativeState == "resolved" && !r.ObservedAt.Equal(p.Start.Add(12900*time.Millisecond)) {
			t.Fatalf("receipt observation was substituted or backdated: %s", r.ObservedAt)
		}
	}
}

func TestFanInCadenceAC3LateMissingOrBadPolicyStopsNextBurst(t *testing.T) {
	for _, tc := range []struct {
		name  string
		ready time.Duration
		bad   bool
	}{{"observed-at-deadline", 13 * time.Second, false}, {"missing", time.Minute, false}, {"wrong-serving-mode", 11 * time.Second, true}} {
		t.Run(tc.name, func(t *testing.T) {
			p, observer, input, err := runCadence(t, time.Second, tc.ready, tc.bad)
			if err == nil || len(input.sent) != 1 || !input.sent[p.Events[0].ID].Equal(p.Start) {
				t.Fatalf("continued or moved offers without timely valid proof: %v %v", err, input.sent)
			}
			if tc.name == "observed-at-deadline" {
				found := false
				for _, r := range observer.first {
					if r.NativeState == "resolved" {
						found = true
						if !r.ObservedAt.Equal(p.Start.Add(15 * time.Second)) {
							t.Fatal("late observation timestamp changed", r.ObservedAt)
						}
					}
				}
				if !found {
					t.Fatal("test did not reach a complete terminal observed exactly at deadline")
				}
			}
		})
	}
}
