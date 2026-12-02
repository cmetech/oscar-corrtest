package historyqual

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"
)

// Largest generated profile, realistic UUIDs/digests, maximum generated run ID,
// complete bound+guarded proofs, and TWO full post-run recollections reserved.
func TestFanInMaximumProfileEvidenceBudget(t *testing.T) {
	for _, aged := range []bool{false, true} {
		t.Run(fmt.Sprint("aged=", aged), func(t *testing.T) {
			p, err := compileFanIn(strings.Repeat("r", 64), strings.Repeat("t", 64), time.Now(), 16, 32, map[bool]int{true: 900}[aged])
			if err != nil {
				t.Fatal(err)
			}
			plan, _ := json.Marshal(p)
			if len(plan) > 1<<20 {
				t.Fatalf("plan %d exceeds file budget", len(plan))
			}
			uuid := "12345678-1234-5678-1234-123456789abc"
			digest := strings.Repeat("d", 64)
			index := 0
			ref := EpisodeRef{Authority: uuid, Episode: uuid, Generation: 1, Variant: 1}
			policy := json.RawMessage(`{"contract_version":1,"fingerprint":"123456789abc","publication_id":"compatibility-baseline","generation":0,"serving_mode":"compatibility","mode":"excluded","used_fields":["alertname","correlation_key","is_resolution","oscar_test_event_id","oscar_test_harness","oscar_test_run_id","resolution_mode"],"excluded_fields":[],"matched_revisions":[],"reasons":[],"issues":[],"fallback_basis":null}`)
			snapshot := Snapshot{RunID: p.RunID, Target: p.Target, CollectedAt: p.Start.Add(time.Duration(630+p.FixtureHoldSeconds) * time.Second)}
			totalDeltaBytes := 0
			var projection bytes.Buffer
			fmt.Fprintf(&projection, "{\"kind\":\"window\",\"rows\":%d}\n", len(p.Events)*2)
			receiptIndex := 0
			for _, e := range p.Events {
				req := e.Request(p)
				nativeSum := sha256.Sum256([]byte(e.Case + e.Severity))
				nativeFP := fmt.Sprintf("%x", nativeSum[:8])
				observed := req.StartsAt.Add(123456 * time.Microsecond)
				snapshot.Pairs = append(snapshot.Pairs, Pair{HistoryID: uuid, Fingerprint: nativeFP, Start: req.StartsAt})
				row := ReceiptRow{ReceivedAt: observed, CreatedAt: observed, AdmittedAt: observed.Add(time.Second), LifecycleSeq: 1, MemberSeq: 1, EpisodeRef: ref, MemberRef: ref, ReceiptID: "123456789012345", DeliveryID: uuid, CallbackID: uuid, CallbackSourceID: uuid, BindingCallbackID: uuid, MemberCallbackID: uuid, Index: &index, BindingIndex: &index, MemberIndex: &index, Labels: req.Labels, NativeFingerprint: nativeFP, MemberFingerprint: nativeFP, NativeStart: req.StartsAt, MemberStart: req.StartsAt, AlertStart: req.StartsAt, NativeState: "firing", MemberState: "firing", ReceiptState: "complete", Disposition: "updated", HistoryID: uuid, FanIn: &FanInProof{CommandDeliveryID: uuid, CommandCallbackID: uuid, ReceiptDigest: digest, CommandDigest: digest, CommandFingerprint: "123456789abc", Decision: policy}}
				for terminal := 0; terminal < 2; terminal++ {
					copy := row
					receiptIndex++
					copy.ReceiptID = fmt.Sprintf("%014d", receiptIndex)
					if terminal == 1 {
						labels := []CommandLabel{}
						for k, v := range req.Labels {
							labels = append(labels, CommandLabel{k, v})
						}
						labels = append(labels, CommandLabel{"am_fingerprint", nativeFP})
						copy.DroppedSource = &DroppedSourceProof{CallbackState: "source_dropped", SourceType: "HistoryWriteReceipt", SourceDeliveryID: uuid, SourceCallbackID: uuid, SourceDigest: digest, ReceiptDigest: digest, SourceHistoryNull: true, CommandDeliveryID: uuid, CommandDigest: digest, CommandCallbackID: uuid, CommandStart: req.StartsAt, CommandStatus: "resolved", CommandSourceStatus: "resolved", CommandAlertName: req.Labels["alertname"], CommandLabels: labels}
						copy.AlertState = "resolved"
						copy.MemberState = "resolved"
						copy.BindingCallbackID = ""
						copy.BindingIndex = nil
						copy.LifecycleSeq = 0
						copy.EpisodeRef = EpisodeRef{}
						copy.NativeFingerprint = ""
						copy.NativeStart = time.Time{}
						copy.NativeState = ""
						copy.HistoryID = ""
						copy.Disposition = "guarded"
					}
					receipt := Receipt{ReceivedAt: row.ReceivedAt, CreatedAt: row.CreatedAt, AdmittedAt: row.AdmittedAt, Proof: &copy, LifecycleSeq: 1, EpisodeRef: ref, ID: "123456789012345", CallbackID: uuid, Source: req.Labels["oscar_test_event_id"], NativeFingerprint: row.NativeFingerprint, NativeStart: req.StartsAt, NativeState: "firing", State: "complete", Disposition: copy.Disposition, HistoryID: copy.HistoryID, ObservedAt: observed.Add(2 * time.Second)}
					snapshot.Receipts = append(snapshot.Receipts, receipt)
					projected, _ := json.Marshal(struct {
						Kind string     `json:"kind"`
						Row  ReceiptRow `json:"row"`
					}{"receipt", copy})
					projection.Write(projected)
					projection.WriteByte('\n')
					raw, _ := json.Marshal(receipt)
					totalDeltaBytes += len(raw)
				}
			}
			for key := 0; key < 16; key++ {
				snapshot.Histories = append(snapshot.Histories, History{ID: uuid, Source: p.Events[key].Request(p).Labels["oscar_test_event_id"], Fingerprint: "123456789abc", Status: "firing", First: p.Start, Last: p.Start.Add(500 * time.Second)})
			}
			started := time.Now()
			collected, err := DecodeReceipts(p, bytes.NewReader(projection.Bytes()), p.Start.Add(time.Duration(630+p.FixtureHoldSeconds)*time.Second), 10000)
			if err != nil || len(collected) != len(p.Events)*2 {
				t.Fatalf("actual maximum-profile collection: %v rows=%d", err, len(collected))
			}
			snapshot.Receipts = collected
			state := newFanInObservations()
			delta, err := state.delta(snapshot)
			if err != nil {
				t.Fatal(err)
			}
			rebuilt, err := newFanInObservations().expand(delta, false)
			if err != nil || len(rebuilt.Receipts) != len(snapshot.Receipts) || len(rebuilt.Pairs) != len(snapshot.Pairs) {
				t.Fatal("delta reconstruction lost facts", err)
			}
			byID := map[string]Receipt{}
			for _, r := range rebuilt.Receipts {
				byID[r.ID] = r
			}
			for _, r := range snapshot.Receipts {
				if !reflect.DeepEqual(r, byID[r.ID]) {
					t.Fatal("receipt proof changed during reconstruction")
				}
			}
			t.Logf("actual full-profile projection=%d bytes, collect/reconstruct=%s", projection.Len(), time.Since(started))
			raw, _ := json.Marshal(snapshot)
			// The collector emits only ReceiptRow proofs, whereas a ledger snapshot also
			// includes derived Receipt facts. Each SINGLE entry must fit its 16MiB cap.
			if len(raw) > maxCollectionBytes {
				t.Fatalf("full cleanup snapshot %d exceeds %d", len(raw), maxCollectionBytes)
			}
			// Reserve one changed-pending delta per receipt, two full cleanup snapshots,
			// 350 observation headers/history censuses at 16KiB, and offers/results at4KiB.
			observations := 350 + p.FixtureHoldSeconds/2
			// Reserve full bounded manifest plus typed completion and its exact raw document.
			fixtureReserve := 0
			if aged {
				fixtureReserve = 3 * (1 << 20)
			}
			estimate := totalDeltaBytes*2 + len(raw)*2 + observations*16384 + len(p.Events)*4096 + fixtureReserve
			if estimate > maxLedgerBytes {
				t.Fatalf("worst-profile ledger reserve %d exceeds %d", estimate, maxLedgerBytes)
			}
			t.Logf("plan=%d, complete snapshot=%d, ledger reserve=%d", len(plan), len(raw), estimate)

		})
	}
}
