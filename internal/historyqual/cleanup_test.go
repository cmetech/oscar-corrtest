package historyqual_test

import (
	"github.com/cmetech/oscar-corrtest/internal/historyqual"
	"testing"
	"time"
)

func TestCleanupRequiresHistoryAndNativeTerminalEvidence(t *testing.T) {
	p, _ := historyqual.Compile("run419", "lab", time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC), 2, 15, 10)
	e := p.Events[0]
	req := e.Request(p)
	offer := historyqual.Entry{Kind: "offer", EventID: e.ID, Request: &req, At: p.Start}
	source := req.Labels["oscar_test_event_id"]
	ref := historyqual.EpisodeRef{Authority: "a", Episode: "e", Generation: 1, Variant: 1}
	firing := historyqual.Receipt{ID: "f", CallbackID: "cf", Source: source, NativeFingerprint: "fp", NativeStart: p.Start, NativeState: "firing", State: "complete", HistoryID: "h", LifecycleSeq: 1, EpisodeRef: ref, ReceivedAt: p.Start}
	terminal := firing
	terminal.ID = "r"
	terminal.CallbackID = "cr"
	terminal.NativeState = "resolved"
	terminal.LifecycleSeq = 2
	terminal.ReceivedAt = p.Start.Add(time.Second)
	before := historyqual.Snapshot{RunID: p.RunID, Target: p.Target, Histories: []historyqual.History{{ID: "h", Source: source, Status: "firing"}}, Receipts: []historyqual.Receipt{firing}}
	after := before
	after.Histories = []historyqual.History{{ID: "h", Source: source, Status: "resolved"}}
	after.Receipts = []historyqual.Receipt{firing, terminal}
	if got := historyqual.AssessCleanup(p, []historyqual.Entry{offer}, []historyqual.Snapshot{before, after}); got.Status != "CLEAN" {
		t.Fatal(got)
	}
	other := firing
	other.ID = "old-generation"
	other.CallbackID = "old-callback"
	other.EpisodeRef.Generation = 2
	withPrior := before
	withPrior.Receipts = []historyqual.Receipt{firing, other}
	if got := historyqual.AssessCleanup(p, []historyqual.Entry{offer}, []historyqual.Snapshot{withPrior, after}); got.Status != "UNKNOWN" {
		t.Fatal("lost native responsibility treated as clean", got)
	}
	other.State = "pending"
	withPrior.Receipts = []historyqual.Receipt{firing, other}
	if got := historyqual.AssessCleanup(p, []historyqual.Entry{offer}, []historyqual.Snapshot{withPrior, after}); got.Status != "UNKNOWN" {
		t.Fatal("lost pending responsibility treated as clean", got)
	}
	after.Receipts = after.Receipts[:1]
	if got := historyqual.AssessCleanup(p, []historyqual.Entry{offer}, []historyqual.Snapshot{before, after}); got.Status != "UNKNOWN" {
		t.Fatal("missing native terminal accepted", got)
	}
	after.Receipts = append(after.Receipts, terminal)
	after.Histories = nil
	if got := historyqual.AssessCleanup(p, []historyqual.Entry{offer}, []historyqual.Snapshot{before, after}); got.Status != "UNKNOWN" {
		t.Fatal("deleted History treated as clean", got)
	}
	if got := historyqual.AssessCleanup(p, []historyqual.Entry{offer}, []historyqual.Snapshot{before}); got.Status != "DIRTY" {
		t.Fatal("open History omitted", got)
	}
}
