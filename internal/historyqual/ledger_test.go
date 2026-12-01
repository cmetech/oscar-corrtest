package historyqual_test

import (
	"github.com/cmetech/oscar-corrtest/internal/historyqual"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestLedgerExclusivelyPersistsPlanAndOrderedRequests(t *testing.T) {
	p, _ := historyqual.Compile("run419", "lab", time.Now().UTC(), 2, 15, 10)
	dir := filepath.Join(t.TempDir(), "run")
	ledger, err := historyqual.NewLedger(dir, p)
	if err != nil {
		t.Fatal(err)
	}
	request := p.Events[0].Request(p)
	if err := ledger.Append(historyqual.Entry{Kind: "offer", EventID: p.Events[0].ID, Endpoint: "https://lab/api/v1/webhookreceiver/webhook/corrtest_ordinary_v1", Request: &request}); err != nil {
		t.Fatal(err)
	}
	if err := ledger.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := historyqual.NewLedger(dir, p); err == nil {
		t.Fatal("existing evidence overwritten")
	}
	got, entries, err := historyqual.ReadLedger(dir)
	if err != nil || got.RunID != p.RunID || len(entries) != 2 || entries[1].Sequence != 2 || entries[1].Request == nil {
		t.Fatal(got, entries, err)
	}
	for _, name := range []string{"plan.json", "events.jsonl"} {
		info, err := os.Stat(filepath.Join(dir, name))
		if err != nil || info.Mode().Perm() != 0600 {
			t.Fatal(name, info, err)
		}
	}
	f, _ := os.OpenFile(filepath.Join(dir, "events.jsonl"), os.O_APPEND|os.O_WRONLY, 0600)
	f.WriteString("{broken")
	f.Close()
	_, entries, err = historyqual.ReadLedger(dir)
	if err == nil || len(entries) != 2 {
		t.Fatal("interrupted tail not retained as incomplete", entries, err)
	}
}

func TestReadOnlyRecollectionCanAppendWithoutReplayingOffers(t *testing.T) {
	p, _ := historyqual.Compile("run419", "lab", time.Now().UTC(), 2, 15, 10)
	dir := filepath.Join(t.TempDir(), "run")
	ledger, err := historyqual.NewLedger(dir, p)
	if err != nil {
		t.Fatal(err)
	}
	ledger.Append(historyqual.Entry{Kind: "run-finished", Outcome: "inconclusive"})
	ledger.Close()
	resumed, got, err := historyqual.OpenObservationLedger(dir)
	if err != nil || got.RunID != p.RunID {
		t.Fatal(got, err)
	}
	if err := resumed.Append(historyqual.Entry{Kind: "offer"}); err == nil {
		t.Fatal("recollection admitted traffic")
	}
	if err := resumed.Append(historyqual.Entry{Kind: "cleanup-observation", Snapshot: &historyqual.Snapshot{RunID: p.RunID, Target: p.Target}}); err != nil {
		t.Fatal(err)
	}
	resumed.Close()
	_, entries, err := historyqual.ReadLedger(dir)
	if err != nil || len(entries) != 3 {
		t.Fatal(entries, err)
	}
}
