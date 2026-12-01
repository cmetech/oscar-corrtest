package historyqual_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"github.com/cmetech/oscar-corrtest/internal/evidence"
	"github.com/cmetech/oscar-corrtest/internal/historyqual"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func compatibleLedger(t *testing.T) (historyqual.Plan, []historyqual.Entry) {
	t.Helper()
	p, _ := historyqual.Compile("run419", "lab", time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC), 2, 15, 10)
	raw, _ := json.Marshal(p)
	digest := sha256.Sum256(raw)
	entries := []historyqual.Entry{{Kind: "start", PlanDigest: hex.EncodeToString(digest[:]), At: p.Start.Add(-2 * time.Second)}, {Kind: "cleanup-responsibility", Outcome: "external", At: p.Start.Add(-time.Second)}}
	preflight := historyqual.DatabaseInfo{Host: "lab-db", ServerID: "uuid", ClearSchema: true, Uptime: 99, ServerTime: p.Start.Add(-time.Second)}
	entries = append(entries, historyqual.Entry{Kind: "database-preflight", At: p.Start.Add(-500 * time.Millisecond), Database: &preflight})
	s := historyqual.Snapshot{RunID: p.RunID, Target: p.Target, SchemaClearSegments: true, CollectedAt: p.Start.Add(30 * time.Second), Database: historyqual.DatabaseInfo{Host: "lab-db", ServerID: "uuid", ClearSchema: true, Uptime: 130, ServerTime: p.Start.Add(30 * time.Second)}}
	for i, e := range p.Events[:2] {
		req := e.Request(p)
		at := req.StartsAt
		entries = append(entries, historyqual.Entry{Kind: "offer", EventID: e.ID, Endpoint: "https://lab/api/v1/webhookreceiver/webhook/corrtest_ordinary_v1", At: at, Request: &req}, historyqual.Entry{Kind: "offer-result", EventID: e.ID, At: at.Add(100 * time.Millisecond), Outcome: "accepted", StatusCode: 200})
		ref := historyqual.EpisodeRef{Authority: "authority", Episode: e.ID, Generation: 1, Variant: 1}
		for _, state := range []string{"firing", "resolved"} {
			id := e.ID + state
			seq := uint64(1)
			offset := time.Second
			history := "h"
			disposition := "updated"
			if state == "resolved" {
				seq = 2
				offset = 2 * time.Second
				history = ""
				disposition = "guarded"
			} else if i == 0 {
				disposition = "created"
			}
			row := historyqual.ReceiptRow{Index: indexPointer(0), BindingIndex: indexPointer(0), MemberIndex: indexPointer(0), ReceiptID: id, DeliveryID: id + "d", CallbackID: id + "c", CallbackSourceID: id + "d", BindingCallbackID: id + "c", MemberCallbackID: id + "c", Labels: req.Labels, NativeFingerprint: "fp", MemberFingerprint: "fp", NativeStart: req.StartsAt, MemberStart: req.StartsAt, AlertStart: req.StartsAt, NativeState: state, MemberState: state, ReceiptState: "complete", Disposition: disposition, HistoryID: history, LifecycleSeq: seq, MemberSeq: seq, EpisodeRef: ref, MemberRef: ref, ReceivedAt: at.Add(offset - 100*time.Millisecond), CreatedAt: at.Add(offset - 100*time.Millisecond), AdmittedAt: at.Add(offset - 50*time.Millisecond)}
			fact, owned, err := historyqual.AttributeReceipt(p, row, at.Add(offset))
			if err != nil || !owned {
				t.Fatal(err)
			}
			s.Receipts = append(s.Receipts, fact)
		}
		s.Pairs = append(s.Pairs, historyqual.Pair{HistoryID: "h", Fingerprint: "fp", Start: req.StartsAt})
	}
	s.Histories = []historyqual.History{{ID: "h", Source: p.Events[0].Request(p).Labels["oscar_test_event_id"], Fingerprint: "history-fp", Status: "resolved", Clear: true, ResolutionSource: "self_clear", DistinctCount: 2, First: p.Start, Last: p.Start.Add(15 * time.Second), Uptime: "2500"}}
	entries = append(entries, historyqual.Entry{Kind: "observation", At: p.Start.Add(31 * time.Second), Snapshot: &s}, historyqual.Entry{Kind: "run-finished", At: p.Start.Add(32 * time.Second), Outcome: "inconclusive"})
	for i := range entries {
		entries[i].Sequence = i + 1
	}
	return p, entries
}

func TestReportSeparatesCaseProofCoverageAndCleanup(t *testing.T) {
	p, entries := compatibleLedger(t)
	report := historyqual.EvaluateLedger(p, entries, nil)
	if !report.EvidenceValid || report.Verdict != "INCONCLUSIVE" || report.Cleanup.Status != "CLEAN" || report.Offered != 2 || report.CompleteReceipts != 4 || report.NativePairs != 2 {
		t.Fatal(report)
	}
	if report.Cases[0].Verdict != "PASS" || report.CapacityVerdict != "INCONCLUSIVE" {
		t.Fatal(report)
	}
	entries[len(entries)-2].Snapshot.Receipts[0].Proof.CallbackSourceID = "wrong"
	report = historyqual.EvaluateLedger(p, entries, nil)
	if report.EvidenceValid || report.Verdict == "PASS" || report.Cleanup.Status == "CLEAN" {
		t.Fatal("tampered receipt proof accepted", report)
	}
}

func writeLedgerFixture(t *testing.T, p historyqual.Plan, entries []historyqual.Entry) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "run")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(p)
	if err := os.WriteFile(filepath.Join(dir, "plan.json"), raw, 0600); err != nil {
		t.Fatal(err)
	}
	var ledger []byte
	for _, entry := range entries {
		raw, _ := json.Marshal(entry)
		ledger = append(ledger, raw...)
		ledger = append(ledger, '\n')
	}
	if err := os.WriteFile(filepath.Join(dir, "events.jsonl"), ledger, 0600); err != nil {
		t.Fatal(err)
	}
	return dir
}
func TestQualificationExportUsesExistingVerifiedBundleFormat(t *testing.T) {
	p, entries := compatibleLedger(t)
	dir := writeLedgerFixture(t, p, entries)
	destination := filepath.Join(t.TempDir(), "qualification.zip")
	report, result, err := historyqual.ExportQualification(context.Background(), dir, destination, "test-build")
	if err != nil || result.SHA256 == "" || report.Cases[0].Verdict != "PASS" || report.Verdict != "INCONCLUSIVE" {
		t.Fatal(report, result, err)
	}
	if err := evidence.Verify(context.Background(), destination); err != nil {
		t.Fatal(err)
	}
	_, again, err := historyqual.ExportQualification(context.Background(), dir, filepath.Join(t.TempDir(), "again.zip"), "test-build")
	if err != nil || again.SHA256 != result.SHA256 {
		t.Fatal("re-report changed retained evidence", again, err)
	}
}

type fixedObserver struct {
	snapshot historyqual.Snapshot
	calls    int
}

func (o *fixedObserver) Inspect(context.Context) (historyqual.DatabaseInfo, error) {
	o.calls++
	return o.snapshot.Database, nil
}
func (o *fixedObserver) Collect(context.Context, historyqual.Plan) (historyqual.Snapshot, error) {
	o.calls++
	return o.snapshot, nil
}
func TestRecollectionValidatesProvenanceAndNeverResends(t *testing.T) {
	p, entries := compatibleLedger(t)
	dir := writeLedgerFixture(t, p, entries)
	snapshot := *entries[len(entries)-2].Snapshot
	snapshot.CollectedAt = p.Start.Add(time.Minute)
	snapshot.Database.ServerTime = snapshot.CollectedAt
	snapshot.Database.Uptime = 160
	snapshot.Receipts = append([]historyqual.Receipt{}, snapshot.Receipts...)
	for i := range snapshot.Receipts {
		snapshot.Receipts[i].ObservedAt = snapshot.CollectedAt
	}
	observer := &fixedObserver{snapshot: snapshot}
	if _, err := historyqual.ObserveQualification(context.Background(), dir, "wrong", observer); err == nil || observer.calls != 0 {
		t.Fatal("wrong target observed", err)
	}
	report, err := historyqual.ObserveQualification(context.Background(), dir, p.Target, observer)
	if err != nil || report.Cleanup.Status != "CLEAN" || !report.EvidenceValid {
		t.Fatal(report, err)
	}
	_, got, err := historyqual.ReadLedger(dir)
	if err != nil || len(got) != len(entries)+1 || got[len(got)-1].Kind != "cleanup-observation" {
		t.Fatal(got, err)
	}
	if !got[len(got)-1].Snapshot.Receipts[0].ObservedAt.Equal(entries[len(entries)-2].Snapshot.Receipts[0].ObservedAt) {
		t.Fatal("first completion timestamp changed during recollection")
	}
}

func TestReportAcceptsOnlySupportedPublicProfileAlias(t *testing.T) {
	p, entries := compatibleLedger(t)
	for i := range entries {
		if entries[i].Kind == "offer" {
			entries[i].Endpoint = "https://lab/webhookreceiver/webhook/corrtest_ordinary_v1"
		}
	}
	if report := historyqual.EvaluateLedger(p, entries, nil); !report.EvidenceValid || report.Cases[0].Verdict != "PASS" {
		t.Fatal(report)
	}
	for i := range entries {
		if entries[i].Kind == "offer" {
			entries[i].Endpoint = "https://lab/webhookreceiver/webhook/other"
		}
	}
	if report := historyqual.EvaluateLedger(p, entries, nil); report.EvidenceValid {
		t.Fatal("unrecognized public profile accepted")
	}
}
