package historyqual

import (
	"strings"
	"testing"
	"time"
)

func TestFanInDeltaRetainsProofAndRejectsDisappearance(t *testing.T) {
	s := newFanInObservations()
	receipt := Receipt{ID: "one", State: "complete", ObservedAt: time.Now()}
	full := Snapshot{Receipts: []Receipt{receipt}, Pairs: []Pair{{HistoryID: "h", Fingerprint: "native", Start: time.Now()}}, Histories: []History{{ID: "h"}}}
	d, err := s.delta(full)
	if err != nil || len(d.Receipts) != 1 || len(d.Pairs) != 1 {
		t.Fatal(d, err)
	}
	d, err = s.delta(full)
	if err != nil || len(d.Receipts) != 0 || len(d.Pairs) != 0 || len(d.Histories) != 1 {
		t.Fatal(d, err)
	}
	if _, err = s.delta(Snapshot{}); err == nil {
		t.Fatal("disappeared proof accepted")
	}
	full.Receipts[0].HistoryID = "changed"
	if _, err = s.delta(full); err == nil {
		t.Fatal("changed complete receipt accepted")
	}
}
func TestFanInDeltaExpansionPreservesOriginalObservation(t *testing.T) {
	state := newFanInObservations()
	at := time.Now()
	first := Snapshot{Receipts: []Receipt{{ID: "one", State: "complete", ObservedAt: at}}, Histories: []History{{ID: "h"}}}
	if _, err := state.expand(first, false); err != nil {
		t.Fatal(err)
	}
	second := Snapshot{Receipts: []Receipt{{ID: "two", State: "complete", ObservedAt: at.Add(time.Second)}}, Histories: []History{{ID: "h", Status: "resolved"}}}
	out, err := state.expand(second, false)
	if err != nil || len(out.Receipts) != 2 || out.Histories[0].Status != "resolved" {
		t.Fatal(out, err)
	}
	if _, err := state.expand(second, true); err == nil {
		t.Fatal("full recollection hid known receipt")
	}
}

func TestFanInPrevalidatedLoopsRejectMalformedPlan(t *testing.T) {
	p, _ := CompileFanIn("run", "lab", time.Now(), 1, 1)
	p.Events[0].Severity = "cleared"
	if _, err := DecodeReceipts(p, strings.NewReader(`{"kind":"window","rows":0}`), time.Now(), 100); err == nil {
		t.Fatal("collector bypassed malformed plan")
	}
	if _, _, err := DecodeHistories(p, strings.NewReader(`{"kind":"historyWindow","rows":0}`), 100); err == nil {
		t.Fatal("history collector bypassed malformed plan")
	}
	if _, _, err := AttributeReceipt(p, ReceiptRow{Labels: map[string]string{"oscar_test_run_id": "run"}}, time.Now()); err == nil {
		t.Fatal("public receipt wrapper bypassed malformed plan")
	}
	if err := validateSnapshot(p, Snapshot{RunID: p.RunID, Target: p.Target}); err == nil {
		t.Fatal("snapshot bypassed malformed plan")
	}
	if _, err := ReceiptSQL(p, p.Start.Add(time.Minute), 100); err == nil {
		t.Fatal("SQL accepted malformed plan")
	}
}
