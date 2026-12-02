package historyqual_test

import (
	"context"
	"encoding/json"
	"github.com/cmetech/oscar-corrtest/internal/historyqual"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func droppedRow(row historyqual.ReceiptRow) historyqual.ReceiptRow {
	labels := []historyqual.CommandLabel{}
	for key, value := range row.Labels {
		if key != "alertname" && key != "severity" {
			labels = append(labels, historyqual.CommandLabel{Label: key, Value: value})
		}
	}
	labels = append(labels, historyqual.CommandLabel{Label: "am_fingerprint", Value: row.MemberFingerprint})
	digest := strings.Repeat("a", 64)
	row.DroppedSource = &historyqual.DroppedSourceProof{CallbackState: "source_dropped", SourceType: "HistoryWriteReceipt", SourceDeliveryID: row.DeliveryID, SourceCallbackID: row.CallbackID, ReceiptDigest: digest, SourceDigest: digest, CommandDigest: digest, SourceHistoryNull: true, CommandDeliveryID: row.DeliveryID, CommandCallbackID: row.CallbackID, CommandStart: row.MemberStart, CommandStatus: row.MemberState, CommandSourceStatus: row.MemberState, CommandAlertName: row.Labels["alertname"], CommandLabels: labels}
	row.BindingCallbackID = ""
	row.BindingIndex = nil
	row.LifecycleSeq = 0
	row.EpisodeRef = historyqual.EpisodeRef{}
	row.NativeFingerprint = ""
	row.NativeStart = time.Time{}
	row.NativeState = ""
	row.AlertState = row.MemberState
	return row
}
func droppedFixture(t *testing.T) (historyqual.Plan, historyqual.ReceiptRow, time.Time) {
	t.Helper()
	p, entries := compatibleLedger(t)
	receipt := entries[len(entries)-2].Snapshot.Receipts[1]
	return p, droppedRow(*receipt.Proof), receipt.ObservedAt
}

// AC-4/7: match the actual native-binding-NULL guarded write, not a made-up
// binding. Other physical callbacks sharing source_delivery_id are not proof.
func TestDroppedReceiptRequiresExactAtomicSourceCommandChain(t *testing.T) {
	for _, disposition := range []string{"guarded", "receipt_echo_guarded", "stale_echo_guarded"} {
		p, row, at := droppedFixture(t)
		row.Disposition = disposition
		fact, owned, err := historyqual.AttributeReceipt(p, row, at)
		if err != nil || !owned || fact.Disposition != disposition || fact.HistoryID != "" || fact.EpisodeRef != row.MemberRef || fact.Proof.BindingIndex != nil {
			t.Fatal(fact, owned, err)
		}
	}
	cases := map[string]func(*historyqual.ReceiptRow){
		"callback neighbor sharing source ID":       func(r *historyqual.ReceiptRow) { r.CallbackID = "neighbor"; r.MemberCallbackID = "neighbor" },
		"command points at other physical callback": func(r *historyqual.ReceiptRow) { r.DroppedSource.CommandCallbackID = "other" },
		"source points at other receipt":            func(r *historyqual.ReceiptRow) { r.DroppedSource.SourceDeliveryID = "other" },
		"command points at other receipt":           func(r *historyqual.ReceiptRow) { r.DroppedSource.CommandDeliveryID = "other" },
		"callback foreign source":                   func(r *historyqual.ReceiptRow) { r.CallbackSourceID = "other" },
		"source digest":                             func(r *historyqual.ReceiptRow) { r.DroppedSource.SourceDigest = strings.Repeat("b", 64) },
		"command digest":                            func(r *historyqual.ReceiptRow) { r.DroppedSource.CommandDigest = strings.Repeat("b", 64) },
		"missing receipt digest":                    func(r *historyqual.ReceiptRow) { r.DroppedSource.ReceiptDigest = "" },
		"pending callback":                          func(r *historyqual.ReceiptRow) { r.DroppedSource.CallbackState = "bound" },
		"pending receipt":                           func(r *historyqual.ReceiptRow) { r.ReceiptState = "pending" },
		"unknown disposition":                       func(r *historyqual.ReceiptRow) { r.Disposition = "unmatched_resolve" },
		"source type":                               func(r *historyqual.ReceiptRow) { r.DroppedSource.SourceType = "HistoryRow" },
		"source nonnull history":                    func(r *historyqual.ReceiptRow) { r.DroppedSource.SourceHistoryNull = false },
		"history linked":                            func(r *historyqual.ReceiptRow) { r.HistoryID = "h" },
		"missing admission":                         func(r *historyqual.ReceiptRow) { r.AdmittedAt = time.Time{} },
		"mixed binding":                             func(r *historyqual.ReceiptRow) { r.BindingIndex = indexPointer(0) },
		"missing member index":                      func(r *historyqual.ReceiptRow) { r.MemberIndex = nil },
		"negative callback index":                   func(r *historyqual.ReceiptRow) { r.Index = indexPointer(-1) },
		"different member index":                    func(r *historyqual.ReceiptRow) { r.MemberIndex = indexPointer(1) },
		"zero lifecycle sequence":                   func(r *historyqual.ReceiptRow) { r.MemberSeq = 0 },
		"invalid full reference":                    func(r *historyqual.ReceiptRow) { r.MemberRef.Generation = 0 },
		"different source start":                    func(r *historyqual.ReceiptRow) { r.AlertStart = r.AlertStart.Add(time.Second) },
		"different command start":                   func(r *historyqual.ReceiptRow) { r.DroppedSource.CommandStart = r.MemberStart.Add(time.Second) },
		"different command state":                   func(r *historyqual.ReceiptRow) { r.DroppedSource.CommandStatus = "firing" },
		"different source status":                   func(r *historyqual.ReceiptRow) { r.DroppedSource.CommandSourceStatus = "firing" },
		"different raw alert state":                 func(r *historyqual.ReceiptRow) { r.AlertState = "firing" },
		"different alert name":                      func(r *historyqual.ReceiptRow) { r.DroppedSource.CommandAlertName = "other" },
		"duplicate command label": func(r *historyqual.ReceiptRow) {
			r.DroppedSource.CommandLabels = append(r.DroppedSource.CommandLabels, r.DroppedSource.CommandLabels[0])
		},
		"missing command identity": func(r *historyqual.ReceiptRow) { r.DroppedSource.CommandLabels = nil },
		"missing proof":            func(r *historyqual.ReceiptRow) { r.DroppedSource = nil },
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			p, row, at := droppedFixture(t)
			mutate(&row)
			if _, _, err := historyqual.AttributeReceipt(p, row, at); err == nil {
				t.Fatal("invalid dropped proof accepted")
			}
		})
	}
}

func TestDroppedReceiptRetainedProofSupportsSmokeAndCleanupWithoutUpgradingCoverage(t *testing.T) {
	p, entries := compatibleLedger(t)
	snapshot := entries[len(entries)-2].Snapshot
	for i, receipt := range snapshot.Receipts {
		if receipt.NativeState == "resolved" {
			row := droppedRow(*receipt.Proof)
			fact, owned, err := historyqual.AttributeReceipt(p, row, receipt.ObservedAt)
			if err != nil || !owned {
				t.Fatal(err)
			}
			snapshot.Receipts[i] = fact
		}
	}
	report := historyqual.EvaluateLedger(p, entries, nil)
	if !report.EvidenceValid || report.Smoke.Verdict != "PASS" || report.Cleanup.Status != "CLEAN" || report.CompleteReceipts != 4 || report.Verdict != "INCONCLUSIVE" || report.CapacityVerdict != "INCONCLUSIVE" {
		t.Fatal(report)
	}
	// Serialized proof is authoritative during replay; mutation cannot retain PASS.
	snapshot.Receipts[1].Proof.DroppedSource.CommandDigest = strings.Repeat("b", 64)
	report = historyqual.EvaluateLedger(p, entries, nil)
	if report.EvidenceValid || report.Cleanup.Status == "CLEAN" || report.Smoke.Verdict == "PASS" {
		t.Fatal(report)
	}
}
func TestDroppedReceiptDuplicatePhysicalCorrespondenceFailsClosed(t *testing.T) {
	p, row, at := droppedFixture(t)
	raw, _ := json.Marshal(map[string]any{"kind": "receipt", "row": row})
	input := "{\"kind\":\"window\",\"rows\":2}\n" + string(raw) + "\n" + string(raw)
	if _, err := historyqual.DecodeReceipts(p, strings.NewReader(input), at, 100); err == nil {
		t.Fatal("ambiguous receipt accepted")
	}
}

func TestDroppedTerminalRecollectionPreservesOriginalBoundEvidenceAndInconclusiveRun(t *testing.T) {
	p, entries := compatibleLedger(t)
	snapshot := *entries[len(entries)-2].Snapshot
	original := entries[len(entries)-2].Snapshot
	original.Receipts = []historyqual.Receipt{snapshot.Receipts[0], snapshot.Receipts[2]}
	dir := writeLedgerFixture(t, p, entries)
	before, err := os.ReadFile(filepath.Join(dir, "events.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	snapshot.CollectedAt = p.Start.Add(time.Minute)
	snapshot.Database.ServerTime = snapshot.CollectedAt
	snapshot.Database.Uptime = 160
	snapshot.Receipts = append([]historyqual.Receipt{}, snapshot.Receipts...)
	for i, receipt := range snapshot.Receipts {
		if receipt.NativeState == "resolved" {
			row := droppedRow(*receipt.Proof)
			fact, owned, err := historyqual.AttributeReceipt(p, row, snapshot.CollectedAt)
			if err != nil || !owned {
				t.Fatal(err)
			}
			snapshot.Receipts[i] = fact
		}
	}
	report, err := historyqual.ObserveQualification(context.Background(), dir, p.Target, &fixedObserver{snapshot: snapshot})
	if err != nil || !report.EvidenceValid || report.Cleanup.Status != "CLEAN" || report.Verdict != "INCONCLUSIVE" || report.Smoke.Verdict != "INCONCLUSIVE" {
		t.Fatal(report, err)
	}
	after, err := os.ReadFile(filepath.Join(dir, "events.jsonl"))
	if err != nil || !strings.HasPrefix(string(after), string(before)) {
		t.Fatal("original evidence rewritten", err)
	}
}
