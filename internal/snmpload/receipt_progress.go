package snmpload

import (
	"fmt"
	"time"
)

const ReceiptSampleMaxAge = 30 * time.Second
const ReceiptProgressWindow = 120 * time.Second

type ReceiptCount struct {
	HistoryID string `json:"historyId"`
	Completed int64  `json:"completed"`
}
type ReceiptSample struct {
	RunID          string         `json:"runId"`
	TargetHost     string         `json:"targetHost"`
	DatabaseHost   string         `json:"databaseHost"`
	DatabaseUptime int64          `json:"databaseUptime"`
	Sequence       int            `json:"sequence"`
	CapturedAt     time.Time      `json:"capturedAt"`
	Since          time.Time      `json:"since"`
	QueryMillis    int64          `json:"queryMillis"`
	Rows           []ReceiptCount `json:"rows"`
}

// ReceiptProgress is owned by the runtime's active-run mutex.
type ReceiptProgress struct {
	run, target                 string
	ids                         []string
	samples                     []ReceiptSample
	start, baselineAt, boundary time.Time
	baseline, window            map[string]int64
	windows                     int
}

func NewReceiptProgress(run, target string, ids []string) *ReceiptProgress {
	return &ReceiptProgress{run: run, target: target, ids: append([]string(nil), ids...)}
}
func receiptCounts(s ReceiptSample) map[string]int64 {
	m := map[string]int64{}
	for _, r := range s.Rows {
		m[r.HistoryID] = r.Completed
	}
	return m
}
func (p *ReceiptProgress) Add(s ReceiptSample, now time.Time) error {
	if s.RunID != p.run || s.TargetHost != p.target || s.DatabaseHost == "" || s.DatabaseUptime <= 0 || s.Sequence <= 0 || s.QueryMillis < 0 || s.QueryMillis > 10000 || s.CapturedAt.IsZero() || s.Since.IsZero() || s.Since.After(s.CapturedAt) || s.CapturedAt.Sub(s.Since) > 7*time.Hour || now.Sub(s.CapturedAt) > ReceiptSampleMaxAge || s.CapturedAt.Sub(now) > 5*time.Second || len(s.Rows) != len(p.ids) {
		return fmt.Errorf("invalid or stale receipt sample")
	}
	counts := receiptCounts(s)
	if len(counts) != len(p.ids) {
		return fmt.Errorf("duplicate receipt population")
	}
	for _, id := range p.ids {
		n, ok := counts[id]
		if !ok || n < 0 {
			return fmt.Errorf("receipt population mismatch")
		}
	}
	if len(p.samples) == 0 && s.Sequence != 1 {
		return fmt.Errorf("receipt baseline sequence must be one")
	}
	if len(p.samples) > 0 {
		prior := p.samples[len(p.samples)-1]
		if s.DatabaseHost != prior.DatabaseHost || s.DatabaseUptime < prior.DatabaseUptime || s.Sequence != prior.Sequence+1 || !s.CapturedAt.After(prior.CapturedAt) || s.CapturedAt.Sub(prior.CapturedAt) > ReceiptSampleMaxAge || !s.Since.Equal(prior.Since) {
			return fmt.Errorf("receipt sample sequence, database or capture interval changed")
		}
		bootShift := s.CapturedAt.Add(-time.Duration(s.DatabaseUptime) * time.Second).Sub(prior.CapturedAt.Add(-time.Duration(prior.DatabaseUptime) * time.Second))
		if bootShift > 2*time.Second || bootShift < -2*time.Second {
			return fmt.Errorf("database boot time changed")
		}
		for id, n := range receiptCounts(prior) {
			if counts[id] < n {
				return fmt.Errorf("receipt counter regressed")
			}
		}
	}
	s.Rows = append([]ReceiptCount(nil), s.Rows...)
	p.samples = append(p.samples, s)
	return nil
}
func (p *ReceiptProgress) Ready(now time.Time) error {
	if len(p.samples) == 0 || now.Sub(p.samples[len(p.samples)-1].CapturedAt) > ReceiptSampleMaxAge {
		return fmt.Errorf("fresh operator receipt baseline required before traffic")
	}
	return nil
}
func (p *ReceiptProgress) Start(now time.Time) error {
	if err := p.Ready(now); err != nil {
		return err
	}
	p.start = now
	p.boundary = time.Time{}
	p.baselineAt = time.Time{}
	p.baseline = nil
	p.window = nil
	p.windows = 0
	return nil
}
func (p *ReceiptProgress) Check(now time.Time) error {
	if p.start.IsZero() || len(p.samples) == 0 || now.Sub(p.samples[len(p.samples)-1].CapturedAt) > ReceiptSampleMaxAge {
		return fmt.Errorf("receipt telemetry missing or stale")
	}
	if p.baselineAt.IsZero() {
		for _, sample := range p.samples {
			if !sample.CapturedAt.Add(-time.Duration(sample.QueryMillis)*time.Millisecond-5*time.Second).Before(p.start) && !sample.CapturedAt.After(now) {
				p.baselineAt = sample.CapturedAt
				p.baseline = receiptCounts(sample)
				p.boundary = p.baselineAt.Add(ReceiptProgressWindow)
				break
			}
		}
		if p.baselineAt.IsZero() {
			return nil
		}
	}
	for !now.Before(p.boundary) {
		var sample, first *ReceiptSample
		windowStart := p.boundary.Add(-ReceiptProgressWindow)
		for i := range p.samples {
			if !p.samples[i].CapturedAt.After(p.boundary) {
				sample = &p.samples[i]
				if first == nil && !sample.CapturedAt.Add(-time.Duration(sample.QueryMillis)*time.Millisecond).Before(windowStart) {
					first = sample
				}
			} else {
				break
			}
		}
		if first == nil || first.CapturedAt.Sub(windowStart) > ReceiptSampleMaxAge || sample == nil || p.boundary.Sub(sample.CapturedAt) > ReceiptSampleMaxAge {
			return fmt.Errorf("receipt window lacks fresh evidence")
		}
		counts := receiptCounts(*sample)
		p.window = receiptCounts(*first)
		for _, id := range p.ids {
			if counts[id] <= p.window[id] {
				return fmt.Errorf("no completed ordinary receipt progress in fixed 120-second window for %s", id)
			}
		}
		p.window = counts
		p.windows++
		p.boundary = p.boundary.Add(ReceiptProgressWindow)
	}
	return nil
}
func (p *ReceiptProgress) Finish(now time.Time) error {
	if err := p.Check(now); err != nil {
		return err
	}
	if p.windows == 0 {
		return fmt.Errorf("no complete 120-second receipt observation window")
	}
	return nil
}
func (p *ReceiptProgress) Rate() float64 {
	if p.baselineAt.IsZero() || len(p.samples) == 0 {
		return 0
	}
	last := p.samples[len(p.samples)-1]
	seconds := last.CapturedAt.Sub(p.baselineAt).Seconds()
	if seconds <= 0 {
		return 0
	}
	var n int64
	for id, v := range receiptCounts(last) {
		n += v - p.baseline[id]
	}
	return float64(n) / seconds
}

func (p *ReceiptProgress) Samples() []ReceiptSample {
	return append([]ReceiptSample(nil), p.samples...)
}
