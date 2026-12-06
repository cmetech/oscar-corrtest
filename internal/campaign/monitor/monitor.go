// Package monitor samples target CPU, memory and Celery queue depth through
// the read-only target probe during a campaign run and judges the samples
// against limits with a severity and a sustained window (OSC-484).
package monitor

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/cmetech/oscar-corrtest/internal/campaign/targetops"
)

// Metrics a limit may name.
const (
	CPUPct      = "cpu_pct"      // per container, docker stats CPU %
	MemoryBytes = "memory_bytes" // per container, docker stats memory usage
	QueueDepth  = "queue_depth"  // per Celery queue, Redis LLEN
)

const (
	SeverityFail = "fail"
	SeverityWarn = "warn"

	SourceDefault  = "default"
	SourceTarget   = "target"
	SourceScenario = "scenario"

	VerdictPass         = "PASS"
	VerdictFail         = "FAIL"
	VerdictInconclusive = "INCONCLUSIVE"
	VerdictNotAvailable = "NOT_AVAILABLE" // the target has no probe sections: never a failure

	DefaultInterval = 30 * time.Second
	DefaultWindow   = 3
	maxMissingPct   = 20
)

// Limit is a threshold a run must stay inside. Service empty means every
// container (or queue) of the metric; otherwise an exact name or a
// dash-delimited token of a compose name ("taskmanager" matches oscar-taskmanager-1).
type Limit struct {
	Metric   string  `json:"metric" required:"true" enum:"cpu_pct,memory_bytes,queue_depth"`
	Service  string  `json:"service,omitempty"`
	Max      float64 `json:"max" required:"true"`
	Severity string  `json:"severity,omitempty" enum:"fail,warn"` // default: memory fail, others warn
	Window   int     `json:"window,omitempty"`                    // consecutive samples; default 3
}

// Spec is the monitor configuration a target holds as defaults and a scenario may override.
type Spec struct {
	Interval time.Duration `json:"interval,omitempty"`
	Limits   []Limit       `json:"limits,omitempty"`
}

// Validate rejects an unknown metric or severity and negative sizes.
func (s Spec) Validate() error {
	if s.Interval < 0 {
		return fmt.Errorf("monitors: interval must not be negative")
	}
	for i, l := range s.Limits {
		switch {
		case !slices.Contains([]string{CPUPct, MemoryBytes, QueueDepth}, l.Metric):
			return fmt.Errorf("monitors.limits[%d]: unknown metric %q", i, l.Metric)
		case l.Severity != "" && l.Severity != SeverityFail && l.Severity != SeverityWarn:
			return fmt.Errorf("monitors.limits[%d]: severity must be fail or warn", i)
		case l.Window < 0 || l.Max < 0 || math.IsNaN(l.Max):
			return fmt.Errorf("monitors.limits[%d]: window and max must not be negative", i)
		}
	}
	return nil
}

// EffectiveLimit is a limit with its defaults filled in and where it came from.
type EffectiveLimit struct {
	Limit
	Source string `json:"source"`
}

// Limits are the effective monitor settings a run records.
type Limits struct {
	Interval       time.Duration    `json:"interval"`
	IntervalSource string           `json:"intervalSource"`
	Limits         []EffectiveLimit `json:"limits"`
}

// Effective merges target defaults with scenario overrides: a scenario limit
// replaces the target limit with the same metric and service.
func Effective(target, sc *Spec) Limits {
	e := Limits{Interval: DefaultInterval, IntervalSource: SourceDefault}
	idx := map[string]int{}
	for _, src := range []struct {
		s    *Spec
		name string
	}{{target, SourceTarget}, {sc, SourceScenario}} {
		if src.s == nil {
			continue
		}
		if src.s.Interval > 0 {
			e.Interval, e.IntervalSource = src.s.Interval, src.name
		}
		for _, l := range src.s.Limits {
			if l.Severity == "" {
				l.Severity = SeverityWarn
				if l.Metric == MemoryBytes {
					l.Severity = SeverityFail
				}
			}
			if l.Window == 0 {
				l.Window = DefaultWindow
			}
			k := l.Metric + "\x00" + l.Service
			if i, ok := idx[k]; ok {
				e.Limits[i] = EffectiveLimit{l, src.name}
				continue
			}
			idx[k] = len(e.Limits)
			e.Limits = append(e.Limits, EffectiveLimit{l, src.name})
		}
	}
	return e
}

// Key identifies the effective limits: runs with different keys are not baseline-comparable.
func (e Limits) Key() string {
	b, _ := json.Marshal(e)
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// Sample is one probe read: values by metric, then service. Gap is set when
// the read failed; NotAvailable when the probe has no monitor sections.
type Sample struct {
	At           time.Time                     `json:"at"`
	Gap          string                        `json:"gap,omitempty"`
	NotAvailable bool                          `json:"notAvailable,omitempty"`
	Values       map[string]map[string]float64 `json:"values,omitempty"`
}

// FromProbe turns one probe result into a sample. Never retries.
func FromProbe(at time.Time, r targetops.ProbeResult, err error) Sample {
	s := Sample{At: at}
	if err != nil {
		s.Gap = err.Error()
		return s
	}
	var errs []string
	for _, k := range []string{"container_stats", "celery_queues"} {
		if msg, ok := r.Errors[k]; ok {
			errs = append(errs, k+": "+msg)
		}
	}
	if len(errs) > 0 {
		s.Gap = strings.Join(errs, "; ")
		return s
	}
	if r.ContainerStats == nil && r.CeleryQueues == nil {
		s.NotAvailable = true
		return s
	}
	s.Values = map[string]map[string]float64{CPUPct: {}, MemoryBytes: {}, QueueDepth: {}}
	for _, c := range r.ContainerStats {
		s.Values[CPUPct][c.Name], s.Values[MemoryBytes][c.Name] = c.CPUPct, c.MemBytes
	}
	for q, n := range r.CeleryQueues {
		s.Values[QueueDepth][q] = float64(n)
	}
	return s
}

// Breach is a limit exceeded for its whole window.
type Breach struct {
	Metric   string    `json:"metric"`
	Service  string    `json:"service"`
	Severity string    `json:"severity"`
	Start    time.Time `json:"start"`
	Max      float64   `json:"max"`
	Peak     float64   `json:"peak"`
	Over     float64   `json:"over"` // Peak - Max over the streak
}

// Stats is the per-service summary kept in the ledger.
type Stats struct {
	Peak    float64 `json:"peak"`
	P95     float64 `json:"p95"`
	Mean    float64 `json:"mean"`
	Samples int     `json:"samples"`
}

// Result is the monitor verdict a run records.
type Result struct {
	Verdict      string                      `json:"verdict"`
	Limits       Limits                      `json:"limits"`
	LimitsKey    string                      `json:"limitsKey"`
	Samples      int                         `json:"samples"`
	Gaps         int                         `json:"gaps"`
	NotAvailable int                         `json:"notAvailable"`
	Breaches     []Breach                    `json:"breaches,omitempty"`
	Summary      map[string]map[string]Stats `json:"summary,omitempty"`
}

func matches(name, want string) bool {
	return want == "" || name == want || strings.Contains("-"+name+"-", "-"+want+"-")
}

// Evaluate judges samples in time order. A gap breaks a streak: a sustained
// breach needs consecutive good samples. FAIL wins over INCONCLUSIVE.
func Evaluate(samples []Sample, lim Limits) Result {
	res := Result{Verdict: VerdictPass, Limits: lim, LimitsKey: lim.Key(), Samples: len(samples)}
	series := map[string]map[string][]float64{}
	for _, s := range samples {
		switch {
		case s.Gap != "":
			res.Gaps++
		case s.NotAvailable:
			res.NotAvailable++
		}
		for m, vs := range s.Values {
			for svc, v := range vs {
				if series[m] == nil {
					series[m] = map[string][]float64{}
				}
				series[m][svc] = append(series[m][svc], v)
			}
		}
	}
	missing := res.Gaps + res.NotAvailable
	if len(samples) == 0 || res.NotAvailable == len(samples) {
		res.Verdict = VerdictNotAvailable
		return res
	}
	res.Summary = map[string]map[string]Stats{}
	for m, bySvc := range series {
		res.Summary[m] = map[string]Stats{}
		for svc, vs := range bySvc {
			res.Summary[m][svc] = summarize(vs)
		}
	}
	for _, l := range lim.Limits {
		for svc := range series[l.Metric] {
			if matches(svc, l.Service) {
				res.Breaches = append(res.Breaches, breaches(samples, l, svc)...)
			}
		}
	}
	sort.Slice(res.Breaches, func(i, j int) bool {
		a, b := res.Breaches[i], res.Breaches[j]
		if !a.Start.Equal(b.Start) {
			return a.Start.Before(b.Start)
		}
		return a.Metric+a.Service < b.Metric+b.Service
	})
	switch {
	case slices.ContainsFunc(res.Breaches, func(b Breach) bool { return b.Severity == SeverityFail }):
		res.Verdict = VerdictFail
	case missing*100 > maxMissingPct*len(samples):
		res.Verdict = VerdictInconclusive
	}
	return res
}

func breaches(samples []Sample, l EffectiveLimit, svc string) []Breach {
	var out []Breach
	var cur *Breach
	n := 0
	for _, s := range samples {
		v, ok := s.Values[l.Metric][svc]
		if !ok || v <= l.Max {
			cur, n = nil, 0
			continue
		}
		n++
		if n == 1 {
			cur = &Breach{Metric: l.Metric, Service: svc, Severity: l.Severity, Start: s.At, Max: l.Max}
		}
		cur.Peak = math.Max(cur.Peak, v)
		cur.Over = cur.Peak - l.Max
		if n == l.Window {
			out = append(out, *cur)
			cur = &out[len(out)-1] // later samples in the same streak raise its peak
		}
	}
	return out
}

func summarize(vs []float64) Stats {
	s := slices.Clone(vs)
	slices.Sort(s)
	sum := 0.0
	for _, v := range s {
		sum += v
	}
	i := int(math.Ceil(0.95*float64(len(s)))) - 1 // nearest-rank p95
	return Stats{Peak: s[len(s)-1], P95: s[max(i, 0)], Mean: sum / float64(len(s)), Samples: len(s)}
}
