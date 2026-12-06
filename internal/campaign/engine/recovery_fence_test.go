package engine

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"

	"github.com/cmetech/oscar-corrtest/internal/domain"
	"github.com/cmetech/oscar-corrtest/internal/runtime"
)

// seedInterrupted leaves h's campaign as a crash would: one open notifier
// mutation, the given recovery records, status INTERRUPTED.
func seedInterrupted(t *testing.T, h *harness, records map[string]any) {
	t.Helper()
	ctx := context.Background()
	if _, err := h.db.RecordMutation(ctx, domain.CampaignMutation{CampaignID: h.id, Kind: kindNotifier, ObjectID: "n1",
		Prior: mustJSON(notifierPrior{"EMAIL", "enabled"}), RecordedAt: h.clock.Now()}); err != nil {
		t.Fatal(err)
	}
	h.oscar.notifiers["n1"].Status = "disabled"
	for typ, detail := range records {
		if err := h.db.AppendCampaignEvent(ctx, h.id, typ, "info", typ, mustJSON(detail), h.clock.Now()); err != nil {
			t.Fatal(err)
		}
	}
	if err := h.db.TransitionCampaign(ctx, h.id, domain.CampaignInterrupted, h.clock.Now(), "restart"); err != nil {
		t.Fatal(err)
	}
	h.deps.Metrics = &queueMetrics{depths: []float64{0}}
}

// assertHeld checks a recovery that must not tear down: unfinished, cleanup
// UNKNOWN, the open mutation untouched.
func assertHeld(t *testing.T, h *harness, err error) {
	t.Helper()
	if !errors.Is(err, runtime.ErrRecoveryUnconfirmed) {
		t.Fatalf("recover err = %v, want ErrRecoveryUnconfirmed", err)
	}
	c := h.campaign()
	if c.Status == domain.CampaignCompleted || c.Cleanup != domain.CleanupUnknown {
		t.Fatalf("status %s cleanup %s; want unfinished with UNKNOWN", c.Status, c.Cleanup)
	}
	open, oerr := h.db.OpenMutations(context.Background(), h.id)
	if oerr != nil || len(open) != 1 || h.oscar.notifiers["n1"].Status != "disabled" {
		t.Fatalf("teardown ran before shutdown was proved: open=%d err=%v notifier=%s", len(open), oerr, h.oscar.notifiers["n1"].Status)
	}
}

// TestRecoveryHoldsUntilWorkerFencesLane is AC-4, AC-4a, AC-4g and AC-5: the
// controller dies with the lane still running on the worker and the worker
// unreachable; recovery neither tears down nor reports CLEAN. Once the worker
// answers, the fence stops the lane, then teardown runs and nothing restarts.
func TestRecoveryHoldsUntilWorkerFencesLane(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		h := newHarness(t)
		ctx, kill := context.WithCancel(context.Background())
		done := make(chan error, 1)
		go func() { done <- h.run(ctx) }()
		waitFor(t, "lane firings", func() bool {
			h.oscar.mu.Lock()
			defer h.oscar.mu.Unlock()
			return len(h.oscar.laneFires) >= 3
		})
		h.worker.down.Store(true) // stop requests blocked: the halt on kill cannot reach the worker
		kill()
		<-done
		if st, err := h.worker.m.Status(context.Background(), h.id+"-baseline"); err != nil || st.State != "running" {
			t.Fatalf("lane should still run on the worker: %+v %v", st, err)
		}
		if err := h.db.TransitionCampaign(context.Background(), h.id, domain.CampaignInterrupted, h.clock.Now(), "restart"); err != nil {
			t.Fatal(err)
		}
		err := New(h.deps, h.clock).Recover(context.Background(), h.id)
		if !errors.Is(err, runtime.ErrRecoveryUnconfirmed) {
			t.Fatalf("recover with the worker down: %v", err)
		}
		if c := h.campaign(); c.Status == domain.CampaignCompleted || c.Cleanup != domain.CleanupUnknown {
			t.Fatalf("status %s cleanup %s", c.Status, c.Cleanup)
		}
		if open, _ := h.db.OpenMutations(context.Background(), h.id); len(open) == 0 {
			t.Fatal("teardown ran without worker-confirmed shutdown")
		}
		h.worker.down.Store(false) // target traffic restored, worker reachable again
		if err := New(h.deps, h.clock).Recover(context.Background(), h.id); err != nil {
			t.Fatal(err)
		}
		c := h.campaign()
		if c.Status != domain.CampaignCompleted || c.Cleanup != domain.CleanupClean {
			t.Fatalf("after confirmation: status %s cleanup %s", c.Status, c.Cleanup)
		}
		h.assertRestored()
		if st, _ := h.worker.m.Status(context.Background(), h.id+"-baseline"); st.State == "running" {
			t.Fatal("lane still running after recovery")
		}
		h.oscar.mu.Lock()
		fired := len(h.oscar.laneFires)
		h.oscar.mu.Unlock()
		time.Sleep(time.Minute) // fake time: an INTERRUPTED run is never resumed (AC-5)
		h.oscar.mu.Lock()
		defer h.oscar.mu.Unlock()
		if len(h.oscar.laneFires) != fired {
			t.Fatalf("%d lane firings after recovery", len(h.oscar.laneFires)-fired)
		}
	})
}

// TestRecoveryNeverConfirmsLegacyOrUnfencedWorker is the fifth R6 gate: a T0
// without a recorded boot (legacy record) or a worker without the fence route
// never yields a confirmation, so nothing is torn down.
func TestRecoveryNeverConfirmsLegacyOrUnfencedWorker(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		records map[string]any
		noFence bool
	}{
		"legacy record without boot": {records: map[string]any{"campaign.t0": map[string]time.Time{"T0": time.Unix(0, 0)}}},
		"worker without fencing": {records: map[string]any{"campaign.t0": map[string]time.Time{"T0": time.Unix(0, 0)},
			dispatchEvent: dispatchRecord{LaneID: "x", WorkerBootID: "boot-1"}}, noFence: true},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				h := newHarness(t)
				seedInterrupted(t, h, tc.records)
				h.worker.noFence.Store(tc.noFence)
				assertHeld(t, h, New(h.deps, h.clock).Recover(context.Background(), h.id))
				// A retry fails the same way and still releases nothing (AC-4a).
				assertHeld(t, h, New(h.deps, h.clock).Recover(context.Background(), h.id))
			})
		})
	}
}

// TestRecoveryDispatchRecordWithoutResponse is the fourth R6 gate: the process
// died after recording the dispatch and before T0 or any response. That is not
// proof of no dispatch: recovery holds until the worker fences the lane.
func TestRecoveryDispatchRecordWithoutResponse(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		h := newHarness(t)
		seedInterrupted(t, h, map[string]any{dispatchEvent: dispatchRecord{LaneID: h.id + "-baseline", WorkerBootID: h.worker.m.BootID()}})
		h.worker.down.Store(true)
		assertHeld(t, h, New(h.deps, h.clock).Recover(context.Background(), h.id))
		h.worker.down.Store(false)
		if err := New(h.deps, h.clock).Recover(context.Background(), h.id); err != nil {
			t.Fatal(err)
		}
		if c := h.campaign(); c.Status != domain.CampaignCompleted || c.Cleanup != domain.CleanupClean {
			t.Fatalf("status %s cleanup %s", c.Status, c.Cleanup)
		}
		h.assertRestored()
		if h.worker.fences.Load() != 2 {
			t.Fatalf("fence calls %d, want 2", h.worker.fences.Load())
		}
	})
}

// TestRecoveryRefusesAnotherTarget is AC-4b: a campaign recorded against one
// target is not torn down by a service now configured for another.
func TestRecoveryRefusesAnotherTarget(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		h := newHarness(t)
		seedInterrupted(t, h, map[string]any{bindingEvent: targetBinding{TargetID: "oscar01", IngestURL: "https://oscar01.home.arpa"}})
		assertHeld(t, h, New(h.deps, h.clock).Recover(context.Background(), h.id))
		if n := h.worker.fences.Load(); n != 0 {
			t.Fatalf("no dispatch record: %d fence calls", n)
		}
	})
}

// TestRecoveryUsesStoredTarget is OSC-494 AC-1: a campaign interrupted before
// its binding record keeps its stored target; a service whose default target
// changed since neither recovers nor cleans it up, and the reservation holds.
func TestRecoveryUsesStoredTarget(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		h := newHarness(t)
		seedInterrupted(t, h, nil)
		h.deps.TargetID = "t2"
		assertHeld(t, h, New(h.deps, h.clock).Recover(context.Background(), h.id))
	})
}

// TestRunRecordsBindingAndDispatchBeforeStart is AC-4b and AC-4h: the binding
// and the worker boot are durable before the Start, and the Start carries it.
func TestRunRecordsBindingAndDispatchBeforeStart(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		h := newHarness(t)
		ctx, kill := context.WithCancel(context.Background())
		done := make(chan error, 1)
		go func() { done <- h.run(ctx) }()
		waitFor(t, "lane firings", func() bool {
			h.oscar.mu.Lock()
			defer h.oscar.mu.Unlock()
			return len(h.oscar.laneFires) >= 1
		})
		kill()
		<-done
		r := &run{e: New(h.deps, h.clock), id: h.id}
		boot, ok, err := r.recordedDispatch(context.Background())
		if err != nil || !ok || boot != h.worker.m.BootID() {
			t.Fatalf("dispatch record boot=%q ok=%v err=%v", boot, ok, err)
		}
		if err := r.checkBinding(context.Background()); err != nil {
			t.Fatal(err)
		}
		if _, ok, _ := h.db.FirstCampaignEvent(context.Background(), h.id, bindingEvent); !ok {
			t.Fatal("no binding record")
		}
		if host, ok, _ := h.db.LaneTarget(context.Background(), h.id+"-baseline"); !ok || host == "" {
			t.Fatalf("worker lane record carries no target: %q", host)
		}
	})
}
