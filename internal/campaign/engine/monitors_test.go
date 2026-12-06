package engine

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/cmetech/oscar-corrtest/internal/campaign/monitor"
	"github.com/cmetech/oscar-corrtest/internal/campaign/targetops"
	"github.com/cmetech/oscar-corrtest/internal/domain"
)

// A sustained memory breach FAILs the run; raw samples land in the evidence
// file and the per-service summary and effective limits in the scorecard.
func TestMonitorMemoryBreachFailsRun(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		h := newHarness(t)
		h.deps.MonitorDefaults = &monitor.Spec{Limits: []monitor.Limit{{Metric: monitor.CPUPct, Max: 90}, {Metric: monitor.MemoryBytes, Max: 1e9}}}
		h.s.Monitors = &monitor.Spec{Interval: 10 * time.Second, Limits: []monitor.Limit{{Metric: monitor.MemoryBytes, Service: "taskmanager", Max: 5e8}}}
		base := h.deps.Probe
		h.deps.Probe = func(ctx context.Context) (targetops.ProbeResult, error) {
			r, err := base(ctx)
			r.ContainerStats = []targetops.ProbeStat{{Name: "oscar-taskmanager-1", CPUPct: 10, MemBytes: 6e8}}
			r.CeleryQueues = map[string]int64{"tm_notifier": 3}
			return r, err
		}
		if err := h.run(context.Background()); err != nil {
			t.Fatal(err)
		}
		c := h.campaign()
		var card struct {
			Reasons  []string
			Monitors monitor.Result
		}
		if err := json.Unmarshal(c.Scorecard, &card); err != nil {
			t.Fatal(err)
		}
		if c.Verdict != domain.VerdictFail || !hasReason(card.Reasons, "monitor: memory_bytes oscar-taskmanager-1") {
			t.Fatalf("verdict %s reasons %v", c.Verdict, card.Reasons)
		}
		m := card.Monitors
		if m.Verdict != monitor.VerdictFail || m.Limits.Interval != 10*time.Second || m.Limits.IntervalSource != monitor.SourceScenario {
			t.Fatalf("monitors %+v", m)
		}
		sources := map[string]string{}
		for _, l := range m.Limits.Limits {
			sources[l.Metric+"/"+l.Service] = l.Source
		}
		if sources["memory_bytes/taskmanager"] != monitor.SourceScenario || sources["cpu_pct/"] != monitor.SourceTarget {
			t.Fatalf("limit sources %v", sources)
		}
		if s := m.Summary[monitor.MemoryBytes]["oscar-taskmanager-1"]; s.Peak != 6e8 || s.Samples < 3 {
			t.Fatalf("summary %+v", s)
		}
		raw, err := os.ReadFile(filepath.Join(h.deps.ReportDir, h.id+".monitors.jsonl"))
		if err != nil || strings.Count(string(raw), "\n") != m.Samples {
			t.Fatalf("samples file (%v): %d lines, %d samples", err, strings.Count(string(raw), "\n"), m.Samples)
		}
	})
}
