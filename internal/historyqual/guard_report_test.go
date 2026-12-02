package historyqual_test

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"github.com/cmetech/oscar-corrtest/internal/historyqual"
	"testing"
	"time"
)

func guardEchoLedger(t *testing.T) (historyqual.Plan, []historyqual.Entry) {
	p, _ := historyqual.CompileGuards("guard_ledger", "lab", time.Date(2026, 12, 2, 0, 0, 0, 0, time.UTC))
	raw, _ := json.Marshal(p)
	sum := sha256.Sum256(raw)
	initial := historyqual.Snapshot{RunID: p.RunID, Target: p.Target, SchemaClearSegments: true, CollectedAt: p.Start, Database: historyqual.DatabaseInfo{Host: "db", ServerID: "uuid", ClearSchema: true, ServerTime: p.Start, Uptime: 100}}
	entries := []historyqual.Entry{{Kind: "start", PlanDigest: hex.EncodeToString(sum[:]), At: p.Start}, {Kind: "cleanup-responsibility", Outcome: "external", At: p.Start}, {Kind: "database-preflight", Database: &initial.Database, At: p.Start}, {Kind: "observation", Snapshot: &initial, At: p.Start}}
	before := guardFirstSnapshot(t, p)
	before.CollectedAt = p.Start.Add(14 * time.Second)
	before.Database.ServerTime = before.CollectedAt
	before.Database.Uptime = 114
	before.Receipts = []historyqual.Receipt{guardReceipt(t, p, p.Events[0], p.Start.Add(3*time.Second), false), guardReceipt(t, p, p.Events[0], p.Start.Add(13*time.Second), true)}
	after := before
	after.CollectedAt = p.Start.Add(30 * time.Second)
	after.Database.ServerTime = after.CollectedAt
	after.Database.Uptime = 130
	after.Receipts = append(append([]historyqual.Receipt{}, before.Receipts...), guardDroppedFiring(t, p, p.Events[1], p.Start.Add(17*time.Second), "receipt_echo_guarded"), guardReceipt(t, p, p.Events[1], p.Start.Add(27*time.Second), true))
	for i, e := range p.Events[:2] {
		ready := p.Start
		if i == 1 {
			ready = before.CollectedAt
		}
		phase, err := historyqual.PrepareGuardOffer(p, e, ready)
		if err != nil {
			t.Fatal(err)
		}
		q, _ := historyqual.GuardRequest(p, e, phase)
		entries = append(entries, historyqual.Entry{Kind: "guard-ready", EventID: e.ID, GuardOffer: &phase, At: ready}, historyqual.Entry{Kind: "offer", EventID: e.ID, Request: &q, Endpoint: "https://lab/webhookreceiver/webhook/corrtest_ordinary_v1", At: phase.OfferAt}, historyqual.Entry{Kind: "offer-result", EventID: e.ID, Outcome: "accepted", StatusCode: 200, At: phase.OfferAt})
		snapshot := before
		if i == 1 {
			snapshot = after
		}
		entries = append(entries, historyqual.Entry{Kind: "observation", Snapshot: &snapshot, At: snapshot.CollectedAt})
	}
	entries = append(entries, historyqual.Entry{Kind: "run-finished", Outcome: "inconclusive", At: after.CollectedAt})
	for i := range entries {
		entries[i].Sequence = i + 1
	}
	return p, entries
}
func TestGuardLedgerReplaysPrerequisitesAndDynamicRequests(t *testing.T) {
	p, entries := guardEchoLedger(t)
	report := historyqual.EvaluateLedger(p, entries, nil)
	if !report.EvidenceValid || report.Cases[0].Verdict != "PASS" || report.Cleanup.Status != "CLEAN" || report.Verdict != "INCONCLUSIVE" {
		t.Fatal(report)
	}
}

func TestGuardLedgerRejectsForgedPhaseAndKeepsMissingVariantUnproved(t *testing.T) {
	p, entries := guardEchoLedger(t)
	for i, e := range entries {
		if e.Kind == "guard-ready" && e.EventID == p.Events[1].ID {
			copyEntries := append([]historyqual.Entry{}, entries...)
			phase := *e.GuardOffer
			phase.ReadyAt = phase.ReadyAt.Add(time.Second)
			copyEntries[i].GuardOffer = &phase
			if historyqual.EvaluateLedger(p, copyEntries, nil).EvidenceValid {
				t.Fatal("forged phase accepted")
			}
		}
	}
	final := *entries[len(entries)-2].Snapshot
	final.Receipts = final.Receipts[:2]
	entries[len(entries)-2].Snapshot = &final
	report := historyqual.EvaluateLedger(p, entries, nil)
	if !report.EvidenceValid || report.Cleanup.Status == "CLEAN" || report.Cases[0].Verdict == "PASS" {
		t.Fatal("first variant substituted for missing second", report)
	}
}
func TestGuardLedgerLateNotSentRemainsRecollectable(t *testing.T) {
	p, entries := guardEchoLedger(t)
	for i := range entries {
		if entries[i].EventID == p.Events[1].ID && entries[i].Kind == "offer" {
			entries[i].At = entries[i].At.Add(3 * time.Second)
		}
		if entries[i].EventID == p.Events[1].ID && entries[i].Kind == "offer-result" {
			entries[i].At = entries[i].At.Add(3 * time.Second)
			entries[i].Outcome = "not-sent"
			entries[i].StatusCode = 0
		}
	}
	final := *entries[len(entries)-2].Snapshot
	final.Receipts = final.Receipts[:2]
	entries[len(entries)-2].Snapshot = &final
	report := historyqual.EvaluateLedger(p, entries, nil)
	if !report.EvidenceValid || report.Cleanup.Status != "CLEAN" || report.Cases[0].Verdict == "PASS" {
		t.Fatal(report)
	}
}
