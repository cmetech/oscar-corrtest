package historyqual

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"time"
)

type GuardInput interface {
	SendGuard(context.Context, Plan, Event, GuardOffer, Recorder) error
}
type Input interface {
	Send(context.Context, Plan, Event, Recorder) error
}
type Observer interface {
	Inspect(context.Context) (DatabaseInfo, error)
	Collect(context.Context, Plan) (Snapshot, error)
}
type RunOptions struct {
	Plan                     Plan
	Directory, ConfirmTarget string
	FixtureCompletionPath    string
	ExternalCleanup          bool
	Input                    Input
	Observer                 Observer
	Settle                   time.Duration
	Now                      func() time.Time
	Wait                     func(context.Context, time.Duration) error
}

func waitContext(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func RunQualification(ctx context.Context, options RunOptions) (runErr error) {
	if options.Plan.Format == FanInFormat {
		return runFanIn(ctx, options)
	}
	p := options.Plan
	var guardInput GuardInput
	if p.Format == GuardFormat {
		var ok bool
		guardInput, ok = options.Input.(GuardInput)
		if !ok {
			return fmt.Errorf("guard plan requires phase-aware ordinary transport")
		}
	}
	if options.FixtureCompletionPath != "" {
		return fmt.Errorf("fixture completion requires aged fan-in plan")
	}
	if p.Validate() != nil || options.ConfirmTarget != p.Target || !options.ExternalCleanup || options.Input == nil || options.Observer == nil {
		return fmt.Errorf("validated isolated target and external cleanup acknowledgement required")
	}
	now := options.Now
	if now == nil {
		now = time.Now
	}
	wait := options.Wait
	if wait == nil {
		wait = waitContext
	}
	if p.Start.Before(now().Add(-time.Second)) || p.Start.After(now().Add(5*time.Minute)) {
		return fmt.Errorf("plan must start within five minutes and cannot be replayed")
	}
	settle := options.Settle
	if settle == 0 {
		settle = 30 * time.Second
	}
	if settle < time.Second || settle > 10*time.Minute {
		return fmt.Errorf("invalid bounded settle interval")
	}
	ledger, err := NewLedger(options.Directory, p)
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
	baseline, err := options.Observer.Inspect(ctx)
	if err != nil {
		return err
	}
	if err := ledger.Append(Entry{Kind: "database-preflight", Database: &baseline}); err != nil {
		return err
	}
	var guardPending *Event
	var guardCheckpoint Snapshot
	var latest Snapshot
	var lastHash [32]byte
	haveSnapshot := false
	sent := 0
	observe := func(force bool) error {
		snapshot, err := options.Observer.Collect(ctx, p)
		if err != nil {
			return err
		}
		if snapshot.RunID != p.RunID || snapshot.Target != p.Target || snapshot.Truncated || !SameDatabaseBoot(baseline, snapshot.Database) {
			return fmt.Errorf("observation target, completeness or boot changed")
		}
		latest = snapshot
		facts := snapshot
		facts.Database = DatabaseInfo{Counters: snapshot.Database.Counters}
		facts.CollectedAt = time.Time{}
		facts.Receipts = append([]Receipt{}, snapshot.Receipts...)
		for i := range facts.Receipts {
			if facts.Receipts[i].State != "complete" {
				facts.Receipts[i].ObservedAt = time.Time{}
			}
		}
		raw, _ := json.Marshal(facts)
		digest := sha256.Sum256(raw)
		if force || !haveSnapshot || digest != lastHash {
			if err := ledger.Append(Entry{Kind: "observation", Snapshot: &snapshot}); err != nil {
				return err
			}
			lastHash = digest
			haveSnapshot = true
		}
		if guardPending != nil && (!guardCheckpointUnchanged(p, *guardPending, guardCheckpoint, snapshot) || AssessGuardCheckpoint(p, guardPending.ID, snapshot).Verdict != "PASS") {
			return fmt.Errorf("guard checkpoint changed before source offer")
		}
		return nil
	}
	waitUntil := func(deadline time.Time) error {
		for now().Before(deadline) {
			remaining := deadline.Sub(now())
			if remaining > 2*time.Second {
				remaining = 2 * time.Second
			}
			if err := wait(ctx, remaining); err != nil {
				return err
			}
			if sent > 0 {
				if err := observe(false); err != nil {
					return err
				}
			}
		}
		return nil
	}
	for i, event := range p.Events {
		deadline := p.Start.Add(time.Duration(event.Send) * time.Second)
		if err := waitUntil(deadline); err != nil {
			return err
		}

		if p.Format == GuardFormat {
			for {
				if err := observe(true); err != nil {
					return err
				}
				if AssessGuardCheckpoint(p, event.ID, latest).Verdict == "PASS" {
					break
				}
				if !now().Before(deadline.Add(138 * time.Second)) {
					return fmt.Errorf("guard prerequisite deadline exceeded")
				}
				if err := wait(ctx, 2*time.Second); err != nil {
					return err
				}
			}
			phase, err := PrepareGuardOffer(p, event, latest.CollectedAt)
			if err != nil {
				return err
			}
			guardPending = &event
			guardCheckpoint = latest
			if err := ledger.Append(Entry{Kind: "guard-ready", EventID: event.ID, GuardOffer: &phase}); err != nil {
				return err
			}
			if err := waitUntil(phase.OfferAt); err != nil {
				return err
			}
			if err := observe(true); err != nil {
				return err
			}
			if AssessGuardCheckpoint(p, event.ID, latest).Verdict != "PASS" {
				return fmt.Errorf("guard prerequisite changed before offer")
			}
			if err := ctx.Err(); err != nil {
				return err
			}
			if now().After(phase.OfferAt.Add(2*time.Second)) || !now().Before(phase.ExpiresAt) {
				return fmt.Errorf("guard final observation missed source pacing")
			}
			if err := guardInput.SendGuard(ctx, p, event, phase, ledger.Append); err != nil {
				return err
			}
			guardPending = nil
			sent++
			if err := observe(true); err != nil {
				return err
			}
			continue
		}
		if now().After(deadline.Add(2 * time.Second)) {
			return fmt.Errorf("observation could not maintain planned source pacing")
		}
		if i == 1 {
			if err := ProvePredecessor(p, latest.Receipts); err != nil {
				return err
			}
		}
		if i == 2 {
			if err := ProveSmoke(p, latest.Receipts); err != nil {
				return err
			}
		}
		if sent > 0 {
			if err := observe(true); err != nil {
				return err
			}
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if now().After(deadline.Add(2*time.Second)) || !now().Before(event.Request(p).EndsAt) {
			return fmt.Errorf("final observation missed source pacing or validity window")
		}
		if err := options.Input.Send(ctx, p, event, ledger.Append); err != nil {
			return err
		}
		sent++
		if err := observe(true); err != nil {
			return err
		}
	}
	if err := waitUntil(now().Add(settle)); err != nil {
		return err
	}
	return observe(true)
}
