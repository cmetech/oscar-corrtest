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

func TestGuardOlderClearRequiresSameFullIdentityAndSeparateOlderSegment(t *testing.T) {
	p, _ := historyqual.CompileGuards("older_result", "lab", time.Date(2026, 12, 2, 0, 0, 0, 0, time.UTC))
	before := guardCreatedSnapshot(t, p, p.Events[5:6])
	after := guardCreatedSnapshot(t, p, p.Events[5:7])
	after.CollectedAt = p.Start.Add(390 * time.Second)
	after.Database.ServerTime = after.CollectedAt
	after.Database.Uptime = 490
	after.Histories[1].Uptime = "900"
	after.Receipts[2] = guardReceipt(t, p, p.Events[6], p.Start.Add(376*time.Second), false)
	after.Receipts[3] = guardReceipt(t, p, p.Events[6], p.Start.Add(386*time.Second), true)
	if got := historyqual.AssessGuardCase(p, "older-clear", before, after); got.Verdict != "PASS" {
		t.Fatal(got)
	}
	after.Histories[1].IdentityLabels = `[["severity","warning"]]`
	if got := historyqual.AssessGuardCase(p, "older-clear", before, after); got.Verdict == "PASS" {
		t.Fatal("identity mismatch bypassed clock guard")
	}
}

func TestGuardOlderClearRejectsChangedPredecessorAndUnprovedResponsibility(t *testing.T) {
	p, _ := historyqual.CompileGuards("older_adverse", "lab", time.Date(2026, 12, 2, 0, 0, 0, 0, time.UTC))
	before := guardCreatedSnapshot(t, p, p.Events[5:6])
	makeAfter := func() historyqual.Snapshot {
		s := guardCreatedSnapshot(t, p, p.Events[5:7])
		s.CollectedAt = p.Start.Add(390 * time.Second)
		s.Database.ServerTime = s.CollectedAt
		s.Database.Uptime = 490
		s.Histories[1].Uptime = "900"
		s.Receipts[2] = guardReceipt(t, p, p.Events[6], p.Start.Add(376*time.Second), false)
		s.Receipts[3] = guardReceipt(t, p, p.Events[6], p.Start.Add(386*time.Second), true)
		return s
	}
	for _, mutate := range []func(*historyqual.Snapshot){
		func(s *historyqual.Snapshot) { s.Histories[0].Last = s.Histories[1].Last },
		func(s *historyqual.Snapshot) { s.Histories[1].Uptime = "1000" },
		func(s *historyqual.Snapshot) { s.Histories[1].NotifierID = "changed" },
		func(s *historyqual.Snapshot) { s.Pairs = s.Pairs[:1] },
		func(s *historyqual.Snapshot) { s.Receipts = s.Receipts[:3] },
		func(s *historyqual.Snapshot) {
			s.Receipts[2] = guardReceipt(t, p, p.Events[6], p.Start.Add(356*time.Second), false)
		},
	} {
		after := makeAfter()
		mutate(&after)
		if got := historyqual.AssessGuardCase(p, "older-clear", before, after); got.Verdict == "PASS" {
			t.Fatal("invalid older evidence passed")
		}
	}
}

func TestGuardCheckpointRejectsChangedResolutionCountAndSeverity(t *testing.T) {
	p, _ := historyqual.CompileGuards("checkpoint_fields", "lab", time.Date(2026, 12, 2, 0, 0, 0, 0, time.UTC))
	before := guardFirstSnapshot(t, p)
	for _, mutation := range []func(*historyqual.GuardHistoryState){
		func(s *historyqual.GuardHistoryState) { s.ResolvedAt = s.ResolvedAt.Add(time.Second) },
		func(s *historyqual.GuardHistoryState) { s.OccurrenceCount++ },
		func(s *historyqual.GuardHistoryState) { s.Severity = "critical" },
	} {
		after := before
		after.Histories = append([]historyqual.History{}, before.Histories...)
		state := *before.Histories[0].GuardState
		mutation(&state)
		after.Histories[0].GuardState = &state
		after.CollectedAt = p.Start.Add(30 * time.Second)
		after.Database.ServerTime = after.CollectedAt
		after.Database.Uptime = 130
		after.Receipts = append(append([]historyqual.Receipt{}, before.Receipts...), guardDroppedFiring(t, p, p.Events[1], p.Start.Add(16*time.Second), "receipt_echo_guarded"), guardReceipt(t, p, p.Events[1], p.Start.Add(26*time.Second), true))
		if got := historyqual.AssessGuardCase(p, "receipt-echo", before, after); got.Verdict == "PASS" {
			t.Fatal("changed guard state passed")
		}
	}
}

func TestGuardEchoRejectsSourceBeforeCheckpointAndBoundTerminal(t *testing.T) {
	p, _ := historyqual.CompileGuards("echo_order", "lab", time.Date(2026, 12, 2, 0, 0, 0, 0, time.UTC))
	before := guardFirstSnapshot(t, p)
	for _, mode := range []int{0, 1, 2} {
		boundTerminal := mode > 0
		after := before
		after.CollectedAt = p.Start.Add(30 * time.Second)
		after.Database.ServerTime = after.CollectedAt
		after.Database.Uptime = 130
		f := guardDroppedFiring(t, p, p.Events[1], p.Start.Add(16*time.Second), "receipt_echo_guarded")
		terminal := guardReceipt(t, p, p.Events[1], p.Start.Add(26*time.Second), true)
		var raw historyqual.ReceiptRow
		if boundTerminal {
			raw = *guardReceipt(t, p, p.Events[1], p.Start.Add(26*time.Second), false).Proof
			raw.NativeState = "resolved"
			raw.MemberState = "resolved"
			raw.LifecycleSeq = 2
			raw.MemberSeq = 2
			raw.HistoryID = "unrelated"
			raw.Disposition = "resolved"
			raw.ReceiptID += "-bad-terminal"
			raw.CallbackID += "-bad-terminal"
			raw.DeliveryID = raw.ReceiptID
			raw.CallbackSourceID = raw.DeliveryID
			raw.BindingCallbackID = raw.CallbackID
			raw.MemberCallbackID = raw.CallbackID
			raw.FanIn.CommandDeliveryID = raw.DeliveryID
			raw.FanIn.CommandCallbackID = raw.CallbackID
			var err error
			terminal, _, err = historyqual.AttributeReceipt(p, raw, p.Start.Add(26*time.Second))
			if err != nil {
				t.Fatal(err)
			}
		} else {
			raw = *f.Proof
			raw.ReceivedAt = p.Start.Add(10 * time.Second)
			var err error
			f, _, err = historyqual.AttributeReceipt(p, raw, p.Start.Add(16*time.Second))
			if err != nil {
				t.Fatal(err)
			}
		}
		after.Receipts = append(append([]historyqual.Receipt{}, before.Receipts...), f, terminal)
		if mode == 2 {
			after.Receipts = append(after.Receipts, guardReceipt(t, p, p.Events[1], p.Start.Add(26*time.Second), true))
		}
		if got := historyqual.AssessGuardCase(p, "receipt-echo", before, after); got.Verdict == "PASS" {
			t.Error("invalid source order or bound terminal passed", boundTerminal)
		}
	}
}

func TestGuardStaleEchoPreservesBothResolvedRows(t *testing.T) {
	p, _ := historyqual.CompileGuards("stale_result", "lab", time.Date(2026, 12, 2, 0, 0, 0, 0, time.UTC))
	before := guardCreatedSnapshot(t, p, p.Events[2:4])
	after := before
	after.CollectedAt = p.Start.Add(230 * time.Second)
	after.Database.ServerTime = after.CollectedAt
	after.Database.Uptime = 330
	after.Receipts = append(append([]historyqual.Receipt{}, before.Receipts...), guardDroppedFiring(t, p, p.Events[4], p.Start.Add(207*time.Second), "stale_echo_guarded"), guardReceipt(t, p, p.Events[4], p.Start.Add(217*time.Second), true))
	for i := len(after.Receipts) - 2; i < len(after.Receipts); i++ {
		proof := *after.Receipts[i].Proof
		policy := *proof.FanIn
		var decision map[string]any
		_ = json.Unmarshal(policy.Decision, &decision)
		decision["fingerprint"] = "problem-fp"
		policy.Decision, _ = json.Marshal(decision)
		policy.CommandFingerprint = "problem-fp"
		proof.FanIn = &policy
		after.Receipts[i].Proof = &proof
	}
	if got := historyqual.AssessGuardCase(p, "stale-echo", before, after); got.Verdict != "PASS" {
		t.Fatal(got)
	}
	after.Histories = append([]historyqual.History{}, before.Histories...)
	state := *after.Histories[0].GuardState
	state.ResolvedAt = state.ResolvedAt.Add(time.Second)
	after.Histories[0].GuardState = &state
	if got := historyqual.AssessGuardCase(p, "stale-echo", before, after); got.Verdict != "FAIL" {
		t.Fatal("stale guard resolution checkpoint changed", got)
	}
}
