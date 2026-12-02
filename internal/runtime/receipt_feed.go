package runtime

import (
	"context"
	"fmt"
	"time"

	"github.com/cmetech/oscar-corrtest/internal/snmpload"
)

type receiptFeed struct {
	progress *snmpload.ReceiptProgress
	event    func(string, any) error
	err      error
	closed   bool
}

func (r *Runtime) prepareReceiptFeed(m snmpload.FixtureManifest, event func(string, any) error) {
	ids := []string{}
	for _, row := range append(append([]snmpload.FixtureRow{}, m.Rows...), m.Controls...) {
		ids = append(ids, row.HistoryID)
	}
	r.activeMu.Lock()
	defer r.activeMu.Unlock()
	if r.receiptFeeds == nil {
		r.receiptFeeds = map[string]*receiptFeed{}
	}
	r.receiptFeeds[m.RunID] = &receiptFeed{progress: snmpload.NewReceiptProgress(m.RunID, m.TargetHost, ids), event: event}
}
func (r *Runtime) SubmitReceiptSample(ctx context.Context, id string, s snmpload.ReceiptSample) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	r.activeMu.Lock()
	defer r.activeMu.Unlock()
	f := r.receiptFeeds[id]
	if f == nil || f.closed {
		return fmt.Errorf("run is not accepting receipt evidence")
	}
	candidate := *f.progress
	if err := candidate.Add(s, time.Now().UTC()); err != nil {
		return err
	}
	if err := f.event("trap.receipt-sample", s); err != nil {
		f.err = &hotStorageError{err}
		return err
	}
	f.progress = &candidate
	return nil
}
func (r *Runtime) startReceiptFeed(id string, now time.Time) error {
	r.activeMu.Lock()
	defer r.activeMu.Unlock()
	f := r.receiptFeeds[id]
	if f == nil {
		return fmt.Errorf("operator receipt telemetry required")
	}
	if f.err != nil {
		return f.err
	}
	return f.progress.Start(now)
}
func (r *Runtime) checkReceiptFeed(id string, now time.Time) error {
	r.activeMu.Lock()
	defer r.activeMu.Unlock()
	f := r.receiptFeeds[id]
	if f == nil {
		return fmt.Errorf("operator receipt telemetry missing")
	}
	if f.err != nil {
		return f.err
	}
	return f.progress.Check(now)
}
func (r *Runtime) finishReceiptFeed(id string, now time.Time) ([]snmpload.ReceiptSample, float64, error) {
	r.activeMu.Lock()
	defer r.activeMu.Unlock()
	f := r.receiptFeeds[id]
	if f == nil {
		return nil, 0, fmt.Errorf("operator receipt telemetry missing")
	}
	f.closed = true
	if f.err != nil {
		return f.progress.Samples(), 0, f.err
	}
	return f.progress.Samples(), f.progress.Rate(), f.progress.Finish(now)
}
