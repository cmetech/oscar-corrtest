package worker

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/cmetech/oscar-corrtest/internal/campaign/lane"
	"github.com/cmetech/oscar-corrtest/internal/campaign/workerapi"
	"github.com/cmetech/oscar-corrtest/internal/domain"
)

const fenceURL = "https://oscar.home.arpa:8443"

// restart is a new worker process on the same ledger: a new boot identity and
// no in-memory lanes or fences.
func restart(st *memStore, clk *fakeClock, baseURL string) (*Manager, *fakeSender) {
	snd := &fakeSender{}
	m := NewManager(st, domain.Target{BaseURL: baseURL}, clk, 30*time.Second)
	m.newSender = func() (lane.Sender, error) { return snd, nil }
	m.tick = 2 * time.Millisecond
	return m, snd
}

// TestFenceBeforeAdmissionRefusesPausedStart is AC-4i and the first R6 gate: a
// Start paused after validation but before the admission lock, then a recovery
// fence, then the Start resumes: it is refused, never registers and never sends.
func TestFenceBeforeAdmissionRefusesPausedStart(t *testing.T) {
	m, clk, _, snd := newMgr(t)
	paused, resume := make(chan struct{}), make(chan struct{})
	m.beforeAdmit = func() { close(paused); <-resume }
	errc := make(chan error, 1)
	go func() {
		_, err := m.Start(context.Background(), bootSpec(m, "r1-baseline", fenceURL, time.Hour))
		errc <- err
	}()
	<-paused
	res, err := m.Fence(context.Background(), "r1-baseline")
	if err != nil || !res.Fenced || res.BootID != m.BootID() || res.State != "absent" {
		t.Fatalf("fence %+v %v", res, err)
	}
	close(resume)
	if err := <-errc; !errors.Is(err, workerapi.ErrLaneFenced) {
		t.Fatalf("resumed Start after the fence: %v", err)
	}
	clk.run(3*time.Second, nil)
	if _, err := m.Status(context.Background(), "r1-baseline"); !errors.Is(err, workerapi.ErrLaneNotFound) {
		t.Fatalf("fenced Start registered a lane: %v", err)
	}
	if n := snd.count(lane.Firing); n != 0 {
		t.Fatalf("fenced Start sent %d firings", n)
	}
}

// TestFenceAfterAdmissionWaitsForLaneToEnd is the second R6 gate, admission
// side: once a lane was admitted the fence acknowledges only after the lane's
// goroutine has finished, and nothing is sent afterwards.
func TestFenceAfterAdmissionWaitsForLaneToEnd(t *testing.T) {
	m, clk, _, snd := newMgr(t)
	ctx := context.Background()
	if _, err := m.Start(ctx, bootSpec(m, "r1-baseline", fenceURL, time.Hour)); err != nil {
		t.Fatal(err)
	}
	fireN(t, clk, snd, 2)
	res, err := m.Fence(ctx, "r1-baseline")
	if err != nil || !res.Fenced || res.State != "stopped" {
		t.Fatalf("fence %+v %v", res, err)
	}
	m.mu.Lock()
	done := m.lanes["r1-baseline"].done
	m.mu.Unlock()
	select {
	case <-done:
	default:
		t.Fatal("fence acknowledged while the lane goroutine was still running")
	}
	before := snd.count(lane.Firing)
	clk.run(5*time.Second, nil)
	if after := snd.count(lane.Firing); after != before {
		t.Fatalf("lane sent %d firings after the fence", after-before)
	}
	if _, err := m.Start(ctx, bootSpec(m, "r1-baseline", fenceURL, time.Hour)); err == nil {
		t.Fatal("a fenced lane id was admitted again")
	}
}

// TestFenceAndAdmissionSerialize is the second R6 gate under contention: for
// every interleaving either the Start is refused and nothing is sent, or it was
// admitted and the fence returns only after the lane ended.
func TestFenceAndAdmissionSerialize(t *testing.T) {
	for i := 0; i < 50; i++ {
		m, clk, _, snd := newMgr(t)
		errc := make(chan error, 1)
		go func() {
			_, err := m.Start(context.Background(), bootSpec(m, "r1-baseline", fenceURL, time.Hour))
			errc <- err
		}()
		if _, err := m.Fence(context.Background(), "r1-baseline"); err != nil {
			t.Fatal(err)
		}
		err := <-errc
		m.mu.Lock()
		ls := m.lanes["r1-baseline"]
		m.mu.Unlock()
		switch {
		case errors.Is(err, workerapi.ErrLaneFenced):
			if ls != nil {
				t.Fatal("refused Start registered a lane")
			}
		case err == nil:
			// Admission won; the fence ran after it, so the lane must have ended
			// once Fence returned. A second fence observes the same.
			if _, err := m.Fence(context.Background(), "r1-baseline"); err != nil {
				t.Fatal(err)
			}
			<-ls.done
		default:
			t.Fatalf("unexpected Start error: %v", err)
		}
		before := snd.count(lane.Firing)
		clk.run(2*time.Second, nil)
		if after := snd.count(lane.Firing); after != before {
			t.Fatalf("iteration %d: %d firings after the fence", i, after-before)
		}
	}
}

// TestStaleStartAcrossRestartIsRejected is AC-4h, AC-4j and the third R6 gate:
// a Start addressed to an earlier boot is refused after a restart, including a
// restart after a fence, and produces no lane traffic.
func TestStaleStartAcrossRestartIsRejected(t *testing.T) {
	m1, clk, st, _ := newMgr(t)
	ctx := context.Background()
	stale := bootSpec(m1, "r1-baseline", fenceURL, time.Hour)

	m2, snd2 := restart(st, clk, fenceURL)
	if _, err := m2.Start(ctx, stale); !errors.Is(err, workerapi.ErrBootMismatch) {
		t.Fatalf("Start from before the restart: %v", err)
	}
	if _, err := m2.Fence(ctx, "r1-baseline"); err != nil {
		t.Fatal(err)
	}
	// A Start addressed to the fenced boot is refused by the fence ...
	if _, err := m2.Start(ctx, bootSpec(m2, "r1-baseline", fenceURL, time.Hour)); !errors.Is(err, workerapi.ErrLaneFenced) {
		t.Fatalf("Start after the fence: %v", err)
	}
	// ... and after the next restart the fence is gone but the boot check holds.
	m3, snd3 := restart(st, clk, fenceURL)
	for _, s := range []workerapi.LaneSpec{stale, bootSpec(m2, "r1-baseline", fenceURL, time.Hour), spec("r1-baseline", fenceURL, time.Hour)} {
		if _, err := m3.Start(ctx, s); !errors.Is(err, workerapi.ErrBootMismatch) {
			t.Fatalf("Start for boot %q after restart: %v", s.ExpectedBootID, err)
		}
	}
	clk.run(3*time.Second, nil)
	if n := snd2.count(lane.Firing) + snd3.count(lane.Firing); n != 0 {
		t.Fatalf("stale Starts sent %d firings", n)
	}
	if m1.BootID() == m2.BootID() || m2.BootID() == m3.BootID() {
		t.Fatal("a restart must change the boot identity")
	}
}

// TestLaneRecordsTargetAndRecoveryRefusesAnother is AC-4b and AC-4c: a lane
// records the target host it was admitted on, and a worker configured for a
// different target refuses resolve-all for it without sending anything.
func TestLaneRecordsTargetAndRecoveryRefusesAnother(t *testing.T) {
	m, clk, st, snd := newMgr(t)
	ctx := context.Background()
	if _, err := m.Start(ctx, bootSpec(m, "r1-baseline", fenceURL, 3*time.Second)); err != nil {
		t.Fatal(err)
	}
	fireN(t, clk, snd, 2)
	if _, err := m.Fence(ctx, "r1-baseline"); err != nil {
		t.Fatal(err)
	}
	if h, ok, _ := st.LaneTarget(ctx, "r1-baseline"); !ok || h != "oscar.home.arpa:8443" {
		t.Fatalf("recorded target %q %v", h, ok)
	}
	other, snd2 := restart(st, clk, "https://oscar01.home.arpa:8443")
	if _, err := other.ResolveAll(ctx, "r1-baseline"); !errors.Is(err, workerapi.ErrTargetMismatch) {
		t.Fatalf("resolve-all against another target: %v", err)
	}
	if n := len(snd2.sends); n != 0 {
		t.Fatalf("refused resolve-all sent %d requests", n)
	}
	same, snd3 := restart(st, clk, fenceURL)
	if res, err := same.ResolveAll(ctx, "r1-baseline"); err != nil || res.Resolved != 2 || len(snd3.sends) != 2 {
		t.Fatalf("resolve-all on the recorded target: %+v %v", res, err)
	}
}

// TestLaneTargetBindingIsNotRebound is AC-4c: a lane id already bound to one
// target (for example after a crash before its first send) is never admitted
// against another target in a later boot.
func TestLaneTargetBindingIsNotRebound(t *testing.T) {
	_, clk, st, _ := newMgr(t)
	ctx := context.Background()
	if err := st.RecordLaneTarget(ctx, "r9-baseline", "oscar.home.arpa:8443", "old-boot", clk.Now()); err != nil {
		t.Fatal(err)
	}
	other, snd := restart(st, clk, "https://oscar01.home.arpa:8443")
	if _, err := other.Start(ctx, bootSpec(other, "r9-baseline", "https://oscar01.home.arpa:8443", time.Hour)); !errors.Is(err, workerapi.ErrTargetMismatch) {
		t.Fatalf("rebinding Start: %v", err)
	}
	if h, _, _ := st.LaneTarget(ctx, "r9-baseline"); h != "oscar.home.arpa:8443" || len(snd.sends) != 0 {
		t.Fatalf("binding changed to %q or traffic sent", h)
	}
}
