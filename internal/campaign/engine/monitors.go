package engine

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"

	"github.com/cmetech/oscar-corrtest/internal/campaign/monitor"
	"github.com/cmetech/oscar-corrtest/internal/campaign/score"
)

func (r *run) monitorLimits() monitor.Limits {
	return monitor.Effective(r.e.d.MonitorDefaults, r.s.Monitors)
}

// monitors samples the target probe every interval until ctx ends (OSC-484).
// The probe is read-only; a failed read is a gap and is never retried.
func (r *run) monitors(ctx context.Context) {
	lim := r.monitorLimits()
	r.event(context.WithoutCancel(ctx), "campaign.monitors", "info", "monitor limits recorded", lim)
	if r.e.d.Probe == nil {
		return
	}
	for next := r.now(); r.e.clock.SleepUntil(ctx, next); next = next.Add(lim.Interval) {
		res, err := r.e.d.Probe(ctx)
		if ctx.Err() != nil {
			return // the run ended mid-read: not a gap
		}
		s := monitor.FromProbe(r.now(), res, err)
		r.mu.Lock()
		r.mon = append(r.mon, s)
		r.mu.Unlock()
	}
}

// monitorScore stores raw samples as evidence and the verdict and per-service
// summary in the scorecard. Only a fail breach changes the run verdict.
func (r *run) monitorScore(card *score.Scorecard, report map[string]any) {
	r.mu.Lock()
	samples := slices.Clone(r.mon)
	r.mu.Unlock()
	res := monitor.Evaluate(samples, r.monitorLimits())
	if err := r.writeMonitorSamples(samples); err != nil {
		r.noteMissing("monitor samples: " + err.Error())
	}
	card.Monitors, report["monitors"] = &res, res
	var fails []string
	for _, b := range res.Breaches {
		if b.Severity == monitor.SeverityFail {
			fails = append(fails, fmt.Sprintf("monitor: %s %s over %g by %g from %s", b.Metric, b.Service, b.Max, b.Over, b.Start.Format("15:04:05Z")))
		}
	}
	judge(card, fails, nil)
}

func (r *run) writeMonitorSamples(samples []monitor.Sample) error {
	dir := r.e.d.ReportDir
	if dir == "" {
		dir = os.TempDir()
	}
	var b []byte
	for _, s := range samples {
		line, err := json.Marshal(s)
		if err != nil {
			return err
		}
		b = append(append(b, line...), '\n')
	}
	return os.WriteFile(filepath.Join(dir, r.id+".monitors.jsonl"), b, 0o600)
}
