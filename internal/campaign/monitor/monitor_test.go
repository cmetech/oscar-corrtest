package monitor

import (
	"errors"
	"testing"
	"time"

	"github.com/cmetech/oscar-corrtest/internal/campaign/targetops"
)

var t0 = time.Date(2026, 12, 6, 0, 0, 0, 0, time.UTC)

func probeAt(memTM, cpuTM float64, queue int64) targetops.ProbeResult {
	return targetops.ProbeResult{
		ContainerStats: []targetops.ProbeStat{{Name: "oscar-taskmanager-1", CPUPct: cpuTM, MemBytes: memTM}},
		CeleryQueues:   map[string]int64{"tm_notifier": queue},
	}
}

func samples(pr ...func(i int) (targetops.ProbeResult, error)) []Sample {
	var out []Sample
	for i, f := range pr {
		r, err := f(i)
		out = append(out, FromProbe(t0.Add(time.Duration(i)*30*time.Second), r, err))
	}
	return out
}

func ok(mem, cpu float64, q int64) func(int) (targetops.ProbeResult, error) {
	return func(int) (targetops.ProbeResult, error) { return probeAt(mem, cpu, q), nil }
}

func gap(int) (targetops.ProbeResult, error) {
	return targetops.ProbeResult{}, errors.New("ssh: timeout")
}

func memLimit(max float64) Limit { return Limit{Metric: MemoryBytes, Max: max} }

func TestFailNeedsSustainedWindow(t *testing.T) {
	lim := Effective(nil, &Spec{Limits: []Limit{memLimit(100)}})
	// two over, one under, then three over: only the second streak breaches
	res := Evaluate(samples(ok(150, 0, 0), ok(150, 0, 0), ok(50, 0, 0), ok(120, 0, 0), ok(180, 0, 0), ok(130, 0, 0)), lim)
	if res.Verdict != VerdictFail {
		t.Fatalf("verdict %s, want FAIL", res.Verdict)
	}
	if len(res.Breaches) != 1 {
		t.Fatalf("breaches %+v", res.Breaches)
	}
	b := res.Breaches[0]
	if b.Metric != MemoryBytes || b.Service != "oscar-taskmanager-1" || !b.Start.Equal(t0.Add(90*time.Second)) || b.Over != 80 || b.Severity != SeverityFail {
		t.Fatalf("breach %+v", b)
	}
}

func TestWarnDoesNotFail(t *testing.T) {
	lim := Effective(nil, &Spec{Limits: []Limit{{Metric: CPUPct, Max: 80}}}) // CPU defaults to warn
	res := Evaluate(samples(ok(0, 90, 0), ok(0, 95, 0), ok(0, 99, 0)), lim)
	if res.Verdict != VerdictPass || len(res.Breaches) != 1 || res.Breaches[0].Severity != SeverityWarn {
		t.Fatalf("%+v", res)
	}
}

func TestGapBreaksStreakAndIsRecorded(t *testing.T) {
	lim := Effective(nil, &Spec{Limits: []Limit{memLimit(100)}})
	res := Evaluate(samples(ok(150, 0, 0), ok(150, 0, 0), gap, ok(150, 0, 0), ok(150, 0, 0), ok(50, 0, 0), ok(50, 0, 0), ok(50, 0, 0), ok(50, 0, 0), ok(50, 0, 0)), lim)
	if res.Verdict != VerdictPass || res.Gaps != 1 || len(res.Breaches) != 0 {
		t.Fatalf("%+v", res)
	}
}

func TestMoreThanTwentyPercentMissingIsInconclusive(t *testing.T) {
	lim := Effective(nil, nil)
	res := Evaluate(samples(ok(1, 1, 1), ok(1, 1, 1), ok(1, 1, 1), gap, gap), lim) // 40%
	if res.Verdict != VerdictInconclusive {
		t.Fatalf("%+v", res)
	}
	res = Evaluate(samples(ok(1, 1, 1), ok(1, 1, 1), ok(1, 1, 1), ok(1, 1, 1), gap), lim) // exactly 20%
	if res.Verdict != VerdictPass {
		t.Fatalf("%+v", res)
	}
}

func TestSectionErrorIsAGap(t *testing.T) {
	s := FromProbe(t0, targetops.ProbeResult{Errors: map[string]string{"celery_queues": "boom"},
		ContainerStats: []targetops.ProbeStat{{Name: "a"}}}, nil)
	if s.Gap == "" {
		t.Fatal("section error must be a gap")
	}
}

func TestProbeWithoutSectionsIsNotAvailable(t *testing.T) {
	old := func(int) (targetops.ProbeResult, error) {
		return targetops.ProbeResult{Schema: "oscar-target-probe/v1"}, nil
	}
	res := Evaluate(samples(old, old, old), Effective(nil, &Spec{Limits: []Limit{memLimit(1)}}))
	if res.Verdict != VerdictNotAvailable {
		t.Fatalf("%+v", res)
	}
	// a probe that fails every read is a broken monitor, not an older target (AC-5)
	if res := Evaluate(samples(gap, gap), Effective(nil, nil)); res.Verdict != VerdictInconclusive {
		t.Fatalf("unreachable probe: %+v", res)
	}
}

func TestEffectiveLimitsRecordSource(t *testing.T) {
	target := &Spec{Interval: time.Minute, Limits: []Limit{memLimit(100), {Metric: CPUPct, Max: 80}}}
	sc := &Spec{Interval: 10 * time.Second, Limits: []Limit{{Metric: MemoryBytes, Max: 50, Window: 5}}}
	e := Effective(target, sc)
	if e.Interval != 10*time.Second || e.IntervalSource != SourceScenario {
		t.Fatalf("interval %+v", e)
	}
	if len(e.Limits) != 2 {
		t.Fatalf("limits %+v", e.Limits)
	}
	for _, l := range e.Limits {
		switch l.Metric {
		case MemoryBytes:
			if l.Max != 50 || l.Window != 5 || l.Severity != SeverityFail || l.Source != SourceScenario {
				t.Fatalf("memory %+v", l)
			}
		case CPUPct:
			if l.Severity != SeverityWarn || l.Window != 3 || l.Source != SourceTarget {
				t.Fatalf("cpu %+v", l)
			}
		}
	}
	if d := Effective(nil, nil); d.Interval != 30*time.Second || d.IntervalSource != SourceDefault {
		t.Fatalf("default %+v", d)
	}
	if Effective(target, sc).Key() == Effective(target, nil).Key() {
		t.Fatal("different effective limits must not share a key")
	}
}

func TestSummaryPerService(t *testing.T) {
	res := Evaluate(samples(ok(10, 1, 4), ok(20, 2, 6), ok(30, 3, 8)), Effective(nil, nil))
	m := res.Summary[MemoryBytes]["oscar-taskmanager-1"]
	if m.Peak != 30 || m.Mean != 20 || m.P95 != 30 || m.Samples != 3 {
		t.Fatalf("%+v", m)
	}
	if q := res.Summary[QueueDepth]["tm_notifier"]; q.Peak != 8 {
		t.Fatalf("%+v", q)
	}
}

func TestValidate(t *testing.T) {
	for _, s := range []Spec{{Limits: []Limit{{Metric: "disk", Max: 1}}}, {Limits: []Limit{{Metric: CPUPct, Max: 1, Severity: "page"}}},
		{Interval: -time.Second}, {Limits: []Limit{{Metric: CPUPct, Max: 1, Window: -1}}}} {
		if s.Validate() == nil {
			t.Fatalf("%+v accepted", s)
		}
	}
	if err := (&Spec{Limits: []Limit{{Metric: QueueDepth, Service: "tm_notifier", Max: 1000, Severity: SeverityFail}}}).Validate(); err != nil {
		t.Fatal(err)
	}
}
