package historyqual_test

import (
	"encoding/json"
	"github.com/cmetech/oscar-corrtest/internal/historyqual"
	"strings"
	"testing"
	"time"
)

func TestReceiptDecodeRejectsTruncationAndPreservesPendingWithoutHighWater(t *testing.T) {
	p, _ := historyqual.Compile("run419", "lab", time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC), 2, 15, 10)
	ref := historyqual.EpisodeRef{Authority: "a", Episode: "e", Generation: 1, Variant: 1}
	row := historyqual.ReceiptRow{ReceivedAt: p.Start, Index: indexPointer(0), BindingIndex: indexPointer(0), MemberIndex: indexPointer(0), ReceiptID: "r", DeliveryID: "s", CallbackID: "c", CallbackSourceID: "s", BindingCallbackID: "c", MemberCallbackID: "c", Labels: p.Events[0].Request(p).Labels, NativeFingerprint: "fp", MemberFingerprint: "fp", NativeStart: p.Start, MemberStart: p.Start, AlertStart: p.Start, NativeState: "resolved", MemberState: "resolved", ReceiptState: "pending", Disposition: "pending", LifecycleSeq: 1, MemberSeq: 1, EpisodeRef: ref, MemberRef: ref}
	raw, _ := json.Marshal(map[string]any{"kind": "receipt", "row": row})
	input := "{\"kind\":\"window\",\"rows\":1}\n" + string(raw) + "\n"
	facts, err := historyqual.DecodeReceipts(p, strings.NewReader(input), p.Start.Add(time.Second), 100)
	if err != nil || len(facts) != 1 || facts[0].State != "pending" {
		t.Fatal(facts, err)
	}
	for _, field := range []string{"index", "bindingIndex", "memberIndex"} {
		for _, missing := range []bool{false, true} {
			var object map[string]any
			json.Unmarshal(raw, &object)
			projection := object["row"].(map[string]any)
			if missing {
				delete(projection, field)
			} else {
				projection[field] = nil
			}
			mutated, _ := json.Marshal(object)
			if _, err := historyqual.DecodeReceipts(p, strings.NewReader("{\"kind\":\"window\",\"rows\":1}\n"+string(mutated)), p.Start, 100); err == nil {
				t.Fatalf("absent/null %s accepted for member zero", field)
			}
		}
	}
	if _, err := historyqual.DecodeReceipts(p, strings.NewReader(strings.Replace(input, "\"rows\":1", "\"rows\":101", 1)), p.Start, 100); err == nil {
		t.Fatal("truncated collection accepted")
	}
	if _, err := historyqual.DecodeReceipts(p, strings.NewReader(string(raw)), p.Start, 100); err == nil {
		t.Fatal("missing window proof accepted")
	}
}

func TestHistoryDecodeRejectsMissingOwnedRowsAndForeignPairs(t *testing.T) {
	p, _ := historyqual.Compile("run419", "lab", time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC), 2, 15, 10)
	h := historyqual.History{ID: "h", Source: p.Events[0].Request(p).Labels["oscar_test_event_id"], Fingerprint: "fp", Status: "resolved"}
	raw, _ := json.Marshal(map[string]any{"kind": "history", "row": h})
	pair, _ := json.Marshal(map[string]any{"kind": "pair", "row": historyqual.Pair{HistoryID: "h", Fingerprint: "fp", Start: p.Start}})
	input := "{\"kind\":\"historyWindow\",\"rows\":1}\n" + string(raw) + "\n" + string(pair)
	hs, ps, err := historyqual.DecodeHistories(p, strings.NewReader(input), 100)
	if err != nil || len(hs) != 1 || len(ps) != 1 {
		t.Fatal(hs, ps, err)
	}
	if _, _, err := historyqual.DecodeHistories(p, strings.NewReader(strings.Replace(input, "\"rows\":1", "\"rows\":2", 1)), 100); err == nil {
		t.Fatal("missing History row accepted")
	}
	if _, _, err := historyqual.DecodeHistories(p, strings.NewReader(strings.Replace(input, "\"historyId\":\"h\"", "\"historyId\":\"foreign\"", 1)), 100); err == nil {
		t.Fatal("foreign pair accepted")
	}
}
