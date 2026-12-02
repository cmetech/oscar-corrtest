package historyqual_test

import (
	"encoding/json"
	"github.com/cmetech/oscar-corrtest/internal/historyqual"
	"testing"
	"time"
)

func guardReceipt(t *testing.T, p historyqual.Plan, e historyqual.Event, at time.Time, terminal bool) historyqual.Receipt {
	t.Helper()
	r := guardSource(p, e)
	r.ReceiptID = e.ID
	r.ReceivedAt = at
	r.CreatedAt = at
	r.AdmittedAt = at
	r.LifecycleSeq = 1
	r.MemberSeq = 1
	r.EpisodeRef = historyqual.EpisodeRef{Authority: "authority", Episode: e.ID, Generation: 1, Variant: 1}
	r.MemberRef = r.EpisodeRef
	r.NativeFingerprint = e.ID
	r.MemberFingerprint = r.NativeFingerprint
	r.MemberStart = r.NativeStart
	r.AlertStart = r.NativeStart
	r.MemberState = "firing"
	r.ReceiptState = "complete"
	r.Disposition = "created"
	r.HistoryID = e.ID
	if terminal {
		r.ReceiptID += "-terminal"
		r.LifecycleSeq = 2
		r.MemberSeq = 2
		r.NativeState = "resolved"
		r.MemberState = "resolved"
		r.Disposition = "guarded"
		r.HistoryID = ""
	}
	r.DeliveryID = r.ReceiptID
	r.CallbackID = r.ReceiptID
	r.CallbackSourceID = r.ReceiptID
	r.BindingCallbackID = r.ReceiptID
	r.MemberCallbackID = r.ReceiptID
	r.Index = indexPointer(0)
	r.BindingIndex = indexPointer(0)
	r.MemberIndex = indexPointer(0)
	r.FanIn.CommandDeliveryID = r.DeliveryID
	r.FanIn.CommandCallbackID = r.CallbackID
	if terminal {
		r = droppedRow(r)
		r.DroppedSource.ReceiptDigest = r.FanIn.ReceiptDigest
		r.DroppedSource.SourceDigest = r.FanIn.ReceiptDigest
		r.DroppedSource.CommandDigest = r.FanIn.ReceiptDigest
	}
	result, owned, err := historyqual.AttributeReceipt(p, r, at)
	if err != nil || !owned {
		t.Fatalf("receipt fixture: %v", err)
	}
	return result
}

func guardFirstSnapshot(t *testing.T, p historyqual.Plan) historyqual.Snapshot {
	e := p.Events[0]
	q := e.Request(p)
	at := p.Start.Add(12 * time.Second)
	labels := [][2]string{}
	for k, v := range q.Labels {
		labels = append(labels, [2]string{k, v})
	}
	raw, _ := json.Marshal(labels)
	h := historyqual.History{ID: e.ID, Source: q.Labels["oscar_test_event_id"], Fingerprint: "history-fp", Status: "resolved", Clear: true, ResolutionSource: "self_clear", DistinctCount: 1, First: q.StartsAt, Last: q.StartsAt, Uptime: "1000", ClearEvidenceCreatedAt: p.Start.Add(time.Second), IdentityLabels: string(raw)}
	h.GuardState = &historyqual.GuardHistoryState{ResolvedAt: at, OccurrenceCount: 1, Severity: e.Severity}
	return historyqual.Snapshot{RunID: p.RunID, Target: p.Target, SchemaClearSegments: true, CollectedAt: at, Database: historyqual.DatabaseInfo{Host: "db", ServerID: "uuid", ClearSchema: true, ServerTime: at, Uptime: 112}, Histories: []historyqual.History{h}, Pairs: []historyqual.Pair{{HistoryID: h.ID, Fingerprint: e.ID, Start: q.StartsAt}}, Receipts: []historyqual.Receipt{guardReceipt(t, p, e, p.Start.Add(time.Second), false), guardReceipt(t, p, e, p.Start.Add(11*time.Second), true)}}
}

// AC-4/5: prerequisite is actual committed History and terminal callback, not elapsed time.
func TestGuardCheckpointRequiresCommittedResolvedRowAndTerminal(t *testing.T) {
	p, _ := historyqual.CompileGuards("checkpoint", "lab", time.Date(2026, 12, 2, 0, 0, 0, 0, time.UTC))
	s := guardFirstSnapshot(t, p)
	if got := historyqual.AssessGuardCheckpoint(p, p.Events[1].ID, s); got.Verdict != "PASS" {
		t.Fatal(got)
	}
	s.Receipts = s.Receipts[:1]
	if got := historyqual.AssessGuardCheckpoint(p, p.Events[1].ID, s); got.Verdict == "PASS" {
		t.Fatal("missing terminal passed")
	}
	s = guardFirstSnapshot(t, p)
	s.Histories[0].Status = "firing"
	if got := historyqual.AssessGuardCheckpoint(p, p.Events[1].ID, s); got.Verdict == "PASS" {
		t.Fatal("open clear row passed")
	}
	s = guardFirstSnapshot(t, p)
	s.Histories = append(s.Histories, historyqual.History{ID: "unexpected", Source: s.Histories[0].Source, Fingerprint: "history-fp", Status: "resolved"})
	if got := historyqual.AssessGuardCheckpoint(p, p.Events[1].ID, s); got.Verdict == "PASS" {
		t.Fatal("extra owned row passed")
	}
	s = guardFirstSnapshot(t, p)
	s.Pairs = nil
	if got := historyqual.AssessGuardCheckpoint(p, p.Events[1].ID, s); got.Verdict == "PASS" {
		t.Fatal("missing original occurrence ownership passed")
	}
}

func guardCreatedSnapshot(t *testing.T, p historyqual.Plan, events []historyqual.Event) historyqual.Snapshot {
	s := historyqual.Snapshot{RunID: p.RunID, Target: p.Target, SchemaClearSegments: true}
	for _, e := range events {
		q := e.Request(p)
		at := q.StartsAt
		h := historyqual.History{ID: e.ID, Source: q.Labels["oscar_test_event_id"], Fingerprint: "history-fp", Status: "resolved", Clear: e.Clear, ResolutionSource: "self_clear", DistinctCount: 1, First: at, Last: at, Uptime: "1000", ClearEvidenceCreatedAt: at.Add(time.Second)}
		if !e.Clear {
			h.Fingerprint = "problem-fp"
			h.Status = "firing"
			h.ResolutionSource = ""
			h.DistinctCount = 0
			h.Uptime = "900"
			h.ClearEvidenceCreatedAt = time.Time{}
		}
		h.GuardState = &historyqual.GuardHistoryState{OccurrenceCount: 1, Severity: e.Severity}
		if h.Status == "resolved" {
			h.GuardState.ResolvedAt = at.Add(time.Second)
		}
		labels := [][2]string{}
		for k, v := range q.Labels {
			labels = append(labels, [2]string{k, v})
		}
		raw, _ := json.Marshal(labels)
		h.IdentityLabels = string(raw)
		for _, terminal := range []bool{false, true} {
			r := guardReceipt(t, p, e, at.Add(time.Duration(1+10*btoi(terminal))*time.Second), terminal)
			proof := *r.Proof
			policy := *proof.FanIn
			var decision map[string]any
			_ = json.Unmarshal(policy.Decision, &decision)
			decision["fingerprint"] = h.Fingerprint
			policy.Decision, _ = json.Marshal(decision)
			policy.CommandFingerprint = h.Fingerprint
			proof.FanIn = &policy
			r.Proof = &proof
			s.Receipts = append(s.Receipts, r)
		}
		s.Histories = append(s.Histories, h)
		s.Pairs = append(s.Pairs, historyqual.Pair{HistoryID: h.ID, Fingerprint: e.ID, Start: at})
		s.CollectedAt = at.Add(12 * time.Second)
	}
	if len(events) == 2 && events[0].Case == "stale-echo" {
		s.Histories[0].Status = "resolved"
		s.Histories[0].ResolutionSource = "trap_correlation_late"
		s.Histories[0].GuardState.ResolvedAt = s.CollectedAt.Add(-time.Second)
	}
	s.Database = historyqual.DatabaseInfo{Host: "db", ServerID: "uuid", ClearSchema: true, ServerTime: s.CollectedAt, Uptime: 100 + uint64(s.CollectedAt.Sub(p.Start)/time.Second)}
	return s
}
func btoi(v bool) int {
	if v {
		return 1
	}
	return 0
}

func TestGuardCheckpointProtectsStaleAndOlderPreconditions(t *testing.T) {
	p, _ := historyqual.CompileGuards("other_guards", "lab", time.Date(2026, 12, 2, 0, 0, 0, 0, time.UTC))
	for _, tc := range []struct {
		next  int
		prior []historyqual.Event
	}{{3, p.Events[2:3]}, {4, p.Events[2:4]}, {6, p.Events[5:6]}} {
		s := guardCreatedSnapshot(t, p, tc.prior)
		if got := historyqual.AssessGuardCheckpoint(p, p.Events[tc.next].ID, s); got.Verdict != "PASS" {
			t.Fatal(p.Events[tc.next].ID, got)
		}
		s.Receipts = s.Receipts[:len(s.Receipts)-1]
		if got := historyqual.AssessGuardCheckpoint(p, p.Events[tc.next].ID, s); got.Verdict == "PASS" {
			t.Fatal("missing predecessor terminal accepted")
		}
	}
}

func TestGuardCheckpointRequiresFullPersistedIdentity(t *testing.T) {
	p, _ := historyqual.CompileGuards("identity_barrier", "lab", time.Date(2026, 12, 2, 0, 0, 0, 0, time.UTC))
	for _, labels := range []string{"", `[]`, `[["severity","info"],["severity","warning"]]`} {
		s := guardFirstSnapshot(t, p)
		s.Histories[0].IdentityLabels = labels
		if got := historyqual.AssessGuardCheckpoint(p, p.Events[1].ID, s); got.Verdict == "PASS" {
			t.Fatal("missing identity checkpoint passed")
		}
	}
}
