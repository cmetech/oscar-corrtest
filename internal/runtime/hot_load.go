package runtime

import (
	"context"
	"fmt"
	"github.com/cmetech/oscar-corrtest/internal/oscar"
	"github.com/cmetech/oscar-corrtest/internal/snmpload"
	"time"
)

type hotStorageError struct{ error }

type hotFixtureWait struct {
	cancelled <-chan struct{}
	manifest  snmpload.FixtureManifest
	ready     chan snmpload.FixtureEvidence
}

func (r *Runtime) TrapLoadAwaitingFixture(id string) bool {
	r.activeMu.Lock()
	defer r.activeMu.Unlock()
	return r.hotFixtures[id] != nil
}
func (r *Runtime) ResumeTrapLoad(ctx context.Context, id string, e snmpload.FixtureEvidence) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	r.activeMu.Lock()
	defer r.activeMu.Unlock()
	w := r.hotFixtures[id]
	if w == nil {
		return fmt.Errorf("run is not awaiting a receipt fixture")
	}
	select {
	case <-w.cancelled:
		return fmt.Errorf("run was cancelled")
	default:
	}
	if err := w.manifest.ValidateEvidence(e); err != nil {
		return err
	}
	w.ready <- e
	delete(r.hotFixtures, id)
	return nil
}
func (r *Runtime) awaitHotFixture(ctx context.Context, m snmpload.FixtureManifest, event func(string, any) error) (snmpload.FixtureEvidence, error) {
	w := &hotFixtureWait{manifest: m, ready: make(chan snmpload.FixtureEvidence, 1), cancelled: ctx.Done()}
	r.activeMu.Lock()
	if r.hotFixtures == nil {
		r.hotFixtures = map[string]*hotFixtureWait{}
	}
	r.hotFixtures[m.RunID] = w
	r.activeMu.Unlock()
	defer func() { r.activeMu.Lock(); delete(r.hotFixtures, m.RunID); r.activeMu.Unlock() }()
	if err := event("trap.fixture-ready", m); err != nil {
		return snmpload.FixtureEvidence{}, &hotStorageError{err}
	}
	timer := time.NewTimer(time.Hour)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return snmpload.FixtureEvidence{}, ctx.Err()
	case <-timer.C:
		return snmpload.FixtureEvidence{}, fmt.Errorf("receipt fixture preparation exceeded one hour")
	case e := <-w.ready:
		return e, nil
	}
}

type hotSample struct {
	At           time.Time              `json:"at"`
	ReadMillis   int64                  `json:"readMillis"`
	Observations []snmpload.Observation `json:"observations"`
}
type hotMonitorResult struct {
	samples []hotSample
	err     error
	fatal   bool
}

// Observation runs separately so API latency does not silently throttle the offered load.
func monitorHot(ctx context.Context, client *oscar.Client, episodes []snmpload.Episode, start time.Time, pinned []snmpload.Observation, stallBudget time.Duration, event func(string, any) error, stop context.CancelFunc) <-chan hotMonitorResult {
	done := make(chan hotMonitorResult, 1)
	go func() {
		result := hotMonitorResult{}
		progress := newHotProgress(pinned, time.Now())
		defer func() { done <- result }()
		for waitTrapUntil(ctx, time.Now().Add(10*time.Second)) {
			at := time.Now().UTC()
			report := trapLoadReport{}
			ok := waitLoadState(ctx, client, episodes, start, "firing", 10, &report)
			if ctx.Err() != nil {
				return
			}
			sample := hotSample{At: at, ReadMillis: time.Since(at).Milliseconds(), Observations: report.Observations}
			result.samples = append(result.samples, sample)
			if err := event("trap.hot-progress", sample); err != nil {
				result.err = err
				result.fatal = true
				stop()
				return
			}
			if !ok {
				result.err = fmt.Errorf("hot/control History observation failed during load")
				stop()
				return
			}
			if err := progress.check(report.Observations, time.Now(), stallBudget); err != nil {
				result.err = err
				stop()
				return
			}
			if err := snmpload.PinHistory(pinned, report.Observations, "firing"); err != nil {
				result.err = err
				stop()
				return
			}
		}
	}()
	return done
}

type hotProgress struct {
	counts []int
	at     []time.Time
}

func newHotProgress(rows []snmpload.Observation, now time.Time) *hotProgress {
	p := &hotProgress{}
	for _, r := range rows {
		p.counts = append(p.counts, r.OccurrenceCount)
		p.at = append(p.at, now)
	}
	return p
}
func (p *hotProgress) check(rows []snmpload.Observation, now time.Time, budget time.Duration) error {
	if len(rows) != len(p.counts) {
		return fmt.Errorf("progress population changed")
	}
	for i, r := range rows {
		if r.OccurrenceCount < p.counts[i] {
			return fmt.Errorf("occurrence count regressed at fixture %d", i)
		}
		if r.OccurrenceCount > p.counts[i] {
			p.counts[i] = r.OccurrenceCount
			p.at[i] = now
		}
		if now.Sub(p.at[i]) > budget {
			return fmt.Errorf("no occurrence progress within %s at fixture %d", budget, i)
		}
	}
	return nil
}
