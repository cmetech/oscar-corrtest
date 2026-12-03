package historyqual

import (
	"context"
	"crypto/sha256"
	"fmt"
	"reflect"
	"sync"
	"time"
)

type fanInObservations struct {
	receipts map[string]Receipt
	pairs    map[Pair]bool
}

func newFanInObservations() *fanInObservations {
	return &fanInObservations{map[string]Receipt{}, map[Pair]bool{}}
}
func (s *fanInObservations) delta(full Snapshot) (Snapshot, error) {
	delta := full
	delta.Receipts = nil
	delta.Pairs = nil
	current := map[string]Receipt{}
	for _, r := range full.Receipts {
		current[r.ID] = r
		old, ok := s.receipts[r.ID]
		if ok && old.State == "complete" && !reflect.DeepEqual(old, r) {
			return Snapshot{}, fmt.Errorf("completed fan-in receipt changed")
		}
		if !ok || !reflect.DeepEqual(old, r) {
			delta.Receipts = append(delta.Receipts, r)
		}
	}
	for id := range s.receipts {
		if _, ok := current[id]; !ok {
			return Snapshot{}, fmt.Errorf("fan-in receipt disappeared")
		}
	}
	pairs := map[Pair]bool{}
	for _, p := range full.Pairs {
		pairs[p] = true
		if !s.pairs[p] {
			delta.Pairs = append(delta.Pairs, p)
		}
	}
	for p := range s.pairs {
		if !pairs[p] {
			return Snapshot{}, fmt.Errorf("fan-in pair disappeared")
		}
	}
	s.receipts = current
	s.pairs = pairs
	return delta, nil
}
func (s *fanInObservations) expand(delta Snapshot, full bool) (Snapshot, error) {
	if full {
		if _, err := s.delta(delta); err != nil {
			return Snapshot{}, err
		}
		return delta, nil
	}
	for _, r := range delta.Receipts {
		if old, ok := s.receipts[r.ID]; ok && old.State == "complete" && !reflect.DeepEqual(old, r) {
			return Snapshot{}, fmt.Errorf("completed delta receipt changed")
		}
		s.receipts[r.ID] = r
	}
	for _, p := range delta.Pairs {
		s.pairs[p] = true
	}
	out := delta
	out.Receipts = nil
	out.Pairs = nil
	for _, r := range s.receipts {
		out.Receipts = append(out.Receipts, r)
	}
	for p := range s.pairs {
		out.Pairs = append(out.Pairs, p)
	}
	return out, nil
}

func runFanIn(ctx context.Context, o RunOptions) (runErr error) {
	p := o.Plan
	if (p.FixtureHoldSeconds == 900) != (o.FixtureCompletionPath != "") {
		return fmt.Errorf("aged mode requires a private completion path; fresh mode forbids it")
	}
	if p.Validate() != nil || p.Format != FanInFormat || o.ConfirmTarget != p.Target || !o.ExternalCleanup || o.Input == nil || o.Observer == nil {
		return fmt.Errorf("validated fan-in target and cleanup acknowledgement required")
	}
	now := o.Now
	if now == nil {
		now = time.Now
	}
	wait := o.Wait
	if wait == nil {
		wait = waitContext
	}
	if p.Start.Before(now().Add(-time.Second)) || p.Start.After(now().Add(5*time.Minute)) {
		return fmt.Errorf("fan-in start outside safe window")
	}
	settle := o.Settle
	if settle == 0 {
		settle = 30 * time.Second
	}
	if settle < time.Second || settle > 10*time.Minute {
		return fmt.Errorf("invalid settle bound")
	}
	ledger, err := NewLedger(o.Directory, p)
	if err != nil {
		return err
	}
	defer func() {
		outcome := "complete"
		if runErr != nil {
			outcome = "inconclusive"
		}
		if err := ledger.Append(Entry{Kind: "run-finished", Outcome: outcome}); err != nil && runErr == nil {
			runErr = err
		}
		if err := ledger.Close(); err != nil && runErr == nil {
			runErr = err
		}
	}()
	if err := ledger.Append(Entry{Kind: "cleanup-responsibility", Outcome: "external"}); err != nil {
		return err
	}
	baseline, err := o.Observer.Inspect(ctx)
	if err != nil {
		return err
	}
	if err := ledger.Append(Entry{Kind: "database-preflight", Database: &baseline}); err != nil {
		return err
	}
	state := newFanInObservations()
	var latest Snapshot
	var observationStarted time.Time
	observe := func() error {
		observationStarted = now()
		s, err := o.Observer.Collect(ctx, p)
		if err != nil {
			return err
		}
		if err := validateSnapshot(p, s); err != nil {
			return err
		}
		if !SameDatabaseBoot(baseline, s.Database) || s.CollectedAt.After(now()) || (!latest.CollectedAt.IsZero() && s.CollectedAt.Before(latest.CollectedAt)) {
			return fmt.Errorf("fan-in observation boot or time changed")
		}
		delta, err := state.delta(s)
		if err != nil {
			return err
		}
		latest = s
		return ledger.Append(Entry{Kind: "observation", FanInDelta: true, Snapshot: &delta})
	}
	waitUntil := func(at time.Time, collect bool, ready func() bool) error {
		for now().Before(at) {
			if ready != nil && ready() {
				// The exact predecessor proof is already available. Further
				// serial collection can overrun the fixed offer window; retain
				// this snapshot until the scheduled burst, then observe again.
				collect, ready = false, nil
			}
			next := now().Add(2 * time.Second)
			if collect {
				// Collection work counts toward the interval; never replay missed ticks.
				next = observationStarted.Add(2 * time.Second)
			}
			if next.After(at) {
				next = at
			}
			if d := next.Sub(now()); d > 0 {
				if err := wait(ctx, d); err != nil {
					return err
				}
			}
			if collect && now().Before(at) {
				if err := observe(); err != nil {
					return err
				}
			}
		}
		return nil
	}
	for round := 0; round < p.Repeats+2; round++ {
		deadline := p.Start.Add(time.Duration(fanInRoundOffset(p, round)) * time.Second)
		predecessorProved := false
		if round == 2 && p.FixtureHoldSeconds == 900 {
			if err := waitUntil(p.Start.Add(30*time.Second), true, nil); err != nil {
				return err
			}
			manifest, err := BuildFanInFixtureManifest(p, latest)
			if err != nil {
				return err
			}
			if !now().Before(manifest.CompletionDeadline) {
				return fmt.Errorf("calibration missed fixture hold")
			}
			if err := writeFixtureManifest(o.Directory, manifest); err != nil {
				return err
			}
			if err := ledger.Append(Entry{Kind: "fixture-hold", FixtureManifest: &manifest}); err != nil {
				return err
			}
			if err := waitUntil(manifest.CompletionDeadline, true, nil); err != nil {
				return err
			}
			completion, document, modified, err := readFixtureCompletion(o.FixtureCompletionPath)
			if err != nil {
				return err
			}
			if modified.After(manifest.CompletionDeadline) || modified.Before(completion.CapturedAt.Add(-2*time.Second)) {
				return fmt.Errorf("fixture completion file missed deadline")
			}
			if err := observe(); err != nil {
				return err
			}
			if err := ValidateFanInFixtureCompletion(p, manifest, completion, latest, now()); err != nil {
				return err
			}
			if err := consumeFixtureCompletion(o.FixtureCompletionPath, document); err != nil {
				return err
			}
			if !now().Before(manifest.MeasuredStart) {
				return fmt.Errorf("fixture validation missed measured start")
			}
			digest := sha256.Sum256([]byte(document))
			if err := ledger.Append(Entry{Kind: "fixture-ready", FixtureCompletion: &completion, FixtureCompletionDocument: document, FixtureCompletionModifiedAt: &modified, FixtureConsumedDigest: fmt.Sprintf("%x", digest)}); err != nil {
				return err
			}
			if err := waitUntil(deadline, false, nil); err != nil {
				return err
			}
		} else {
			var ready func() bool
			if round > 0 {
				ready = func() bool {
					predecessorProved = ProveFanInRound(p, latest, round-1) == nil
					return predecessorProved
				}
			}
			if err := waitUntil(deadline, round > 0, ready); err != nil {
				return err
			}
		}
		if round > 0 && !predecessorProved {
			if err := ProveFanInRound(p, latest, round-1); err != nil {
				return err
			}
		}
		if now().After(deadline.Add(2 * time.Second)) {
			return fmt.Errorf("fan-in burst missed fixed schedule")
		}
		burst, cancel := context.WithCancel(ctx)
		slots := make(chan struct{}, 8)
		var wg sync.WaitGroup
		var once sync.Once
		var first error
		for _, e := range p.Events {
			if fanInEventRound(p, e) != round {
				continue
			}
			if burst.Err() != nil {
				break
			}
			select {
			case slots <- struct{}{}:
			case <-burst.Done():
				break
			}
			if burst.Err() != nil {
				break
			}
			// Acquiring a slot can outlive the fixed burst. Never enqueue a
			// later source merely because an earlier request finally finished.
			if now().After(deadline.Add(2 * time.Second)) {
				<-slots
				once.Do(func() { first = fmt.Errorf("fan-in slot wait exceeded fixed burst"); cancel() })
				break
			}
			wg.Add(1)
			go func(event Event) {
				defer wg.Done()
				defer func() { <-slots }()
				if err := o.Input.Send(burst, p, event, ledger.Append); err != nil {
					once.Do(func() { first = err; cancel() })
				}
			}(e)
		}
		wg.Wait()
		cancel()
		if first != nil {
			return first
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := observe(); err != nil {
			return err
		}
	}
	end := p.Start.Add(time.Duration(fanInRoundOffset(p, p.Repeats+2)) * time.Second)
	if err := waitUntil(end, true, nil); err != nil {
		return err
	}
	if err := ProveFanInRound(p, latest, p.Repeats+1); err != nil {
		return err
	}
	if err := waitUntil(end.Add(settle), true, nil); err != nil {
		return err
	}
	return nil
}
