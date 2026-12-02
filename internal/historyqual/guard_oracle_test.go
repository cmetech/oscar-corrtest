package historyqual_test

import (
	"encoding/json"
	"github.com/cmetech/oscar-corrtest/internal/historyqual"
	"testing"
	"time"
)

func guardDroppedFiring(t *testing.T, p historyqual.Plan, e historyqual.Event, at time.Time, disposition string) historyqual.Receipt {
	r := guardReceipt(t, p, e, at, false)
	raw := *r.Proof
	raw.HistoryID = ""
	raw.Disposition = disposition
	raw = droppedRow(raw)
	got, owned, err := historyqual.AttributeReceipt(p, raw, at)
	if err != nil || !owned {
		t.Fatal(err)
	}
	return got
}

// AC-4: prove the named committed drop on the distinct native variant, never HTTP success.
func TestGuardVariantEchoRequiresActualDroppedOutcomeAndStableCheckpoint(t *testing.T) {
	p, _ := historyqual.CompileGuards("echo_result", "lab", time.Date(2026, 12, 2, 0, 0, 0, 0, time.UTC))
	before := guardFirstSnapshot(t, p)
	after := before
	after.CollectedAt = p.Start.Add(30 * time.Second)
	after.Database.ServerTime = after.CollectedAt
	after.Database.Uptime = 130
	after.Receipts = append(append([]historyqual.Receipt{}, before.Receipts...), guardDroppedFiring(t, p, p.Events[1], p.Start.Add(16*time.Second), "receipt_echo_guarded"), guardReceipt(t, p, p.Events[1], p.Start.Add(26*time.Second), true))
	if got := historyqual.AssessGuardCase(p, "receipt-echo", before, after); got.Verdict != "PASS" {
		t.Fatal(got)
	}
	after.Receipts = after.Receipts[:len(after.Receipts)-1]
	if got := historyqual.AssessGuardCase(p, "receipt-echo", before, after); got.Verdict == "PASS" {
		t.Fatal("missing new variant terminal passed")
	}
	after = before
	if got := historyqual.AssessGuardCase(p, "receipt-echo", before, after); got.Verdict == "PASS" {
		t.Fatal("no new dropped write passed")
	}
}

func TestGuardVariantEchoRejectsMutationAndUnexpectedOwner(t *testing.T) {
	p, _ := historyqual.CompileGuards("echo_adverse", "lab", time.Date(2026, 12, 2, 0, 0, 0, 0, time.UTC))
	before := guardFirstSnapshot(t, p)
	makeAfter := func() historyqual.Snapshot {
		s := before
		s.Histories = append([]historyqual.History{}, before.Histories...)
		s.Pairs = append([]historyqual.Pair{}, before.Pairs...)
		s.CollectedAt = p.Start.Add(30 * time.Second)
		s.Database.ServerTime = s.CollectedAt
		s.Database.Uptime = 130
		s.Receipts = append(append([]historyqual.Receipt{}, before.Receipts...), guardDroppedFiring(t, p, p.Events[1], p.Start.Add(16*time.Second), "receipt_echo_guarded"), guardReceipt(t, p, p.Events[1], p.Start.Add(26*time.Second), true))
		return s
	}
	for _, mutate := range []func(*historyqual.Snapshot){
		func(s *historyqual.Snapshot) { s.Histories[0].DistinctCount++ },
		func(s *historyqual.Snapshot) { s.Histories[0].IdentityLabels = `[["severity","changed"]]` },
		func(s *historyqual.Snapshot) {
			s.Histories[0].IdentityLabels = `[["severity","info"],["severity","info"]]`
		},
		func(s *historyqual.Snapshot) { s.Histories[0].NotifierID = "unexpected" },
		func(s *historyqual.Snapshot) {
			s.Pairs = append(s.Pairs, historyqual.Pair{HistoryID: s.Histories[0].ID, Fingerprint: "extra", Start: p.Start})
		},
		func(s *historyqual.Snapshot) {
			s.Receipts[2] = guardDroppedFiring(t, p, p.Events[1], p.Start.Add(16*time.Second), "stale_echo_guarded")
		},
	} {
		after := makeAfter()
		mutate(&after)
		if got := historyqual.AssessGuardCase(p, "receipt-echo", before, after); got.Verdict == "PASS" {
			t.Fatal("invalid outcome passed")
		}
	}
	// SQL JSON aggregate order is not domain identity.
	after := makeAfter()
	var labels [][2]string
	_ = json.Unmarshal([]byte(after.Histories[0].IdentityLabels), &labels)
	for i, j := 0, len(labels)-1; i < j; i, j = i+1, j-1 {
		labels[i], labels[j] = labels[j], labels[i]
	}
	raw, _ := json.Marshal(labels)
	after.Histories[0].IdentityLabels = string(raw)
	if got := historyqual.AssessGuardCase(p, "receipt-echo", before, after); got.Verdict != "PASS" {
		t.Fatal(got)
	}
}
