package historyqual_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"github.com/cmetech/oscar-corrtest/internal/historyqual"
	"strconv"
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

func TestGuardReadOnlyRecollectionPreservesVerdictAndMissingResponsibility(t *testing.T) {
	p, entries := guardEchoLedger(t)
	dir := writeLedgerFixture(t, p, entries)
	snapshot := *entries[len(entries)-2].Snapshot
	snapshot.CollectedAt = snapshot.CollectedAt.Add(time.Minute)
	snapshot.Database.ServerTime = snapshot.CollectedAt
	snapshot.Database.Uptime += 60
	snapshot.Receipts = append([]historyqual.Receipt{}, snapshot.Receipts[1:]...)
	report, err := historyqual.ObserveQualification(context.Background(), dir, p.Target, &fixedObserver{snapshot: snapshot})
	if err != nil || !report.EvidenceValid || report.Cases[0].Verdict != "PASS" || report.Cleanup.Status == "CLEAN" {
		t.Fatal(report, err)
	}
	_, got, err := historyqual.ReadLedger(dir)
	if err != nil || len(got) != len(entries)+1 || got[len(got)-1].Kind != "cleanup-observation" {
		t.Fatal("recollection changed original source ledger", err)
	}
}

func TestGuardAllCasesReplayCompleteClosedPlan(t *testing.T) {
	p, _ := historyqual.CompileGuards("guard_all", "lab", time.Date(2026, 12, 2, 0, 0, 0, 0, time.UTC))
	raw, _ := json.Marshal(p)
	sum := sha256.Sum256(raw)
	baseline := historyqual.DatabaseInfo{Host: "db", ServerID: "uuid", ClearSchema: true, ServerTime: p.Start, Uptime: 100}
	entries := []historyqual.Entry{{Kind: "start", PlanDigest: hex.EncodeToString(sum[:]), At: p.Start}, {Kind: "cleanup-responsibility", Outcome: "external", At: p.Start}, {Kind: "database-preflight", Database: &baseline, At: p.Start}}
	snapshot := historyqual.Snapshot{RunID: p.RunID, Target: p.Target, SchemaClearSegments: true, CollectedAt: p.Start, Database: baseline}
	observe := func(at time.Time) {
		snapshot.CollectedAt = at
		snapshot.Database.ServerTime = at
		snapshot.Database.Uptime = 100 + uint64(at.Sub(p.Start)/time.Second)
		copySnapshot := snapshot
		copySnapshot.Histories = append([]historyqual.History{}, snapshot.Histories...)
		copySnapshot.Receipts = append([]historyqual.Receipt{}, snapshot.Receipts...)
		copySnapshot.Pairs = append([]historyqual.Pair{}, snapshot.Pairs...)
		entries = append(entries, historyqual.Entry{Kind: "observation", Snapshot: &copySnapshot, At: at})
	}
	for index, e := range p.Events {
		ready := snapshot.CollectedAt
		if base := p.Start.Add(time.Duration(e.Send) * time.Second); ready.Before(base) {
			ready = base
		}
		observe(ready)
		phase, err := historyqual.PrepareGuardOffer(p, e, ready)
		if err != nil {
			t.Fatal(err)
		}
		request, _ := historyqual.GuardRequest(p, e, phase)
		entries = append(entries, historyqual.Entry{Kind: "guard-ready", EventID: e.ID, GuardOffer: &phase, At: ready}, historyqual.Entry{Kind: "offer", EventID: e.ID, Request: &request, Endpoint: "https://lab/webhookreceiver/webhook/corrtest_ordinary_v1", At: phase.OfferAt}, historyqual.Entry{Kind: "offer-result", EventID: e.ID, Outcome: "accepted", StatusCode: 200, At: phase.OfferAt})
		drop := ""
		if index == 1 {
			drop = "receipt_echo_guarded"
		}
		if index == 4 {
			drop = "stale_echo_guarded"
		}
		firing := guardReceipt(t, p, e, phase.OfferAt.Add(time.Second), false)
		if drop != "" {
			firing = guardDroppedFiring(t, p, e, phase.OfferAt.Add(time.Second), drop)
		}
		terminal := guardReceipt(t, p, e, phase.OfferAt.Add(11*time.Second), true)
		if !e.Clear {
			for _, r := range []*historyqual.Receipt{&firing, &terminal} {
				proof := *r.Proof
				policy := *proof.FanIn
				var decision map[string]any
				_ = json.Unmarshal(policy.Decision, &decision)
				decision["fingerprint"] = "problem-fp"
				policy.Decision, _ = json.Marshal(decision)
				policy.CommandFingerprint = "problem-fp"
				proof.FanIn = &policy
				r.Proof = &proof
			}
		}
		snapshot.Receipts = append(snapshot.Receipts, firing, terminal)
		if drop == "" {
			one := guardCreatedSnapshot(t, p, []historyqual.Event{e})
			h := one.Histories[0]
			h.Uptime = strconv.FormatInt(*e.Uptime, 10)
			snapshot.Histories = append(snapshot.Histories, h)
			snapshot.Pairs = append(snapshot.Pairs, one.Pairs...)
		}
		if index == 3 {
			for i, h := range snapshot.Histories {
				if h.ID == p.Events[2].ID {
					h.Status = "resolved"
					h.ResolutionSource = "trap_correlation_late"
					state := *h.GuardState
					state.ResolvedAt = phase.OfferAt.Add(time.Second)
					h.GuardState = &state
					snapshot.Histories[i] = h
				}
			}
		}
		observe(phase.OfferAt.Add(12 * time.Second))
	}
	entries = append(entries, historyqual.Entry{Kind: "run-finished", Outcome: "complete", At: snapshot.CollectedAt})
	for i := range entries {
		entries[i].Sequence = i + 1
	}
	report := historyqual.EvaluateLedger(p, entries, nil)
	if !report.EvidenceValid || report.Verdict != "PASS" || report.Cleanup.Status != "CLEAN" || report.Accepted != 7 || report.CapacityVerdict != "INCONCLUSIVE" {
		t.Fatal(report)
	}
}

func TestGuardLedgerRejectsCheckpointMutationBeforeOfferEvenIfReverted(t *testing.T) {
	p, entries := guardEchoLedger(t)
	for i, e := range entries {
		if e.Kind == "guard-ready" && e.EventID == p.Events[1].ID {
			prior := *entries[i-1].Snapshot
			prior.Histories = append([]historyqual.History{}, prior.Histories...)
			state := *prior.Histories[0].GuardState
			state.OccurrenceCount++
			prior.Histories[0].GuardState = &state
			prior.CollectedAt = e.At.Add(time.Second)
			prior.Database.ServerTime = prior.CollectedAt
			prior.Database.Uptime++
			modified := make([]historyqual.Entry, 0, len(entries)+1)
			modified = append(modified, entries[:i+1]...)
			modified = append(modified, historyqual.Entry{Kind: "observation", Snapshot: &prior, At: prior.CollectedAt})
			modified = append(modified, entries[i+1:]...)
			entries = modified
			break
		}
	}
	for i := range entries {
		entries[i].Sequence = i + 1
	}
	if report := historyqual.EvaluateLedger(p, entries, nil); !report.EvidenceValid || report.Cases[0].Verdict != "INCONCLUSIVE" || report.Cleanup.Status != "CLEAN" {
		t.Fatal("intermediate mutation must preserve cleanup and invalidate case proof", report)
	}
}
