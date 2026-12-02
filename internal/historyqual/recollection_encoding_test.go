package historyqual_test

import (
	"bytes"
	"context"
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/cmetech/oscar-corrtest/internal/historyqual"
)

// AC-5: MySQL formatting must survive the durable ledger boundary without
// hiding changes to any retained policy fact, including unknown fields.
func TestReceiptProjectionMatchesLedgerEncoding(t *testing.T) {
	p, _ := historyqual.CompileFanIn("encoding", "lab", time.Now().UTC().Add(-time.Minute), 1, 1)
	gp, ge := guardEchoLedger(t)
	for _, tc := range []struct {
		name string
		plan historyqual.Plan
		row  historyqual.ReceiptRow
	}{
		{"fanin", p, *fanInSnapshot(t, p, 1).Receipts[0].Proof},
		{"guard", gp, *ge[len(ge)-2].Snapshot.Receipts[0].Proof},
	} {
		t.Run(tc.name, func(t *testing.T) {
			proof := *tc.row.FanIn
			tc.row.FanIn = &proof
			proof.Decision = append(append([]byte{}, proof.Decision[:len(proof.Decision)-1]...), []byte(",\"future\":9007199254740993,\"text\":\"<>&\u2028\",\"extra\":1,\"extra\":2}")...)
			raw, err := json.MarshalIndent(map[string]any{"kind": "receipt", "row": tc.row}, "", "  ")
			if err != nil {
				t.Fatal(err)
			}
			// MySQL emits literal HTML characters; the ledger encoder escapes them.
			raw = bytes.ReplaceAll(raw, []byte(`\u003c`), []byte("<"))
			raw = bytes.ReplaceAll(raw, []byte(`\u003e`), []byte(">"))
			raw = bytes.ReplaceAll(raw, []byte(`\u0026`), []byte("&"))
			raw = bytes.ReplaceAll(raw, []byte(`\u2028`), []byte("\u2028"))
			decode := func(raw []byte) historyqual.Receipt {
				t.Helper()
				r, err := historyqual.DecodeReceipts(tc.plan, strings.NewReader("{\"kind\":\"window\",\"rows\":1}\n"+string(raw)), tc.plan.Start.Add(time.Hour), 100)
				if err != nil || len(r) != 1 {
					t.Fatalf("projection: %v %+v", err, r)
				}
				return r[0]
			}
			fresh := decode(raw)
			encoded, err := json.Marshal(fresh)
			if err != nil {
				t.Fatal(err)
			}
			var retained historyqual.Receipt
			if err := json.Unmarshal(encoded, &retained); err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(fresh, retained) {
				t.Fatal("unchanged receipt differs after ledger roundtrip")
			}
			decision := string(fresh.Proof.FanIn.Decision)
			if !strings.Contains(decision, "9007199254740993") || strings.Count(decision, `"extra"`) != 2 {
				t.Fatal("unknown policy facts lost", decision)
			}
			changed := decode(bytes.Replace(raw, []byte("9007199254740993"), []byte("9007199254740994"), 1))
			if reflect.DeepEqual(changed, retained) {
				t.Fatal("changed policy fact accepted as equal")
			}
		})
	}
}

// AC-5/AC-7: recollection consumes real decoded projections and preserves
// qualification results; changed immutable proof still fails closed.
func TestGuardRecollectionFromFormattedProjection(t *testing.T) {
	for _, changed := range []bool{false, true} {
		p, entries := guardEchoLedger(t)
		dir := writeLedgerFixture(t, p, entries)
		snapshot := *entries[len(entries)-2].Snapshot
		snapshot.CollectedAt = snapshot.CollectedAt.Add(time.Minute)
		snapshot.Database.ServerTime = snapshot.CollectedAt
		snapshot.Database.Uptime += 60
		var projection strings.Builder
		projection.WriteString(`{"kind":"window","rows":4}` + "\n")
		for _, r := range snapshot.Receipts {
			if changed {
				d := r.Proof.FanIn.Decision
				r.Proof.FanIn.Decision = append(append([]byte{}, d[:len(d)-1]...), []byte(`,"newFact":true}`)...)
			}
			raw, err := json.MarshalIndent(map[string]any{"kind": "receipt", "row": r.Proof}, "", "  ")
			if err != nil {
				t.Fatal(err)
			}
			projection.Write(raw)
			projection.WriteByte('\n')
		}
		receipts, err := historyqual.DecodeReceipts(p, strings.NewReader(projection.String()), snapshot.CollectedAt, 100)
		if err != nil {
			t.Fatal(err)
		}
		snapshot.Receipts = receipts
		report, err := historyqual.ObserveQualification(context.Background(), dir, p.Target, &fixedObserver{snapshot: snapshot})
		if changed {
			if err == nil || !strings.Contains(err.Error(), "completed receipt facts changed") {
				t.Fatalf("recollection did not reject changed policy facts: %v", err)
			}
			continue
		}
		if err != nil || !report.EvidenceValid || report.Cases[0].Verdict != "PASS" || report.Cleanup.Status != "CLEAN" {
			t.Fatalf("recollection: %v %+v", err, report)
		}
	}
}
