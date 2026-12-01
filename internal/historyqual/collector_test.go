package historyqual_test

import (
	"github.com/cmetech/oscar-corrtest/internal/historyqual"
	"testing"
	"time"
)

// AC-4/7: NULL History outcomes are attributed through retained callback facts,
// never through a guessed fingerprint or an HTTP acknowledgment.
func TestReceiptAttributionRequiresExactOwnedCallbackBinding(t *testing.T) {
	p, _ := historyqual.Compile("run419", "lab", time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC), 2, 15, 10)
	req := p.Events[0].Request(p)
	ref := historyqual.EpisodeRef{Authority: "a", Episode: "e", Generation: 1, Variant: 1}
	row := historyqual.ReceiptRow{ReceivedAt: p.Start, LifecycleSeq: 1, MemberSeq: 1, EpisodeRef: ref, MemberRef: ref, ReceiptID: "history-receipt", DeliveryID: "source-delivery", CallbackID: "native-callback", CallbackSourceID: "source-delivery", BindingCallbackID: "native-callback", MemberCallbackID: "native-callback", Index: indexPointer(0), BindingIndex: indexPointer(0), MemberIndex: indexPointer(0), Labels: req.Labels, NativeFingerprint: "abc", MemberFingerprint: "abc", NativeStart: req.StartsAt, MemberStart: req.StartsAt, AlertStart: req.StartsAt, NativeState: "resolved", MemberState: "resolved", ReceiptState: "complete", Disposition: "guarded"}
	receipt, owned, err := historyqual.AttributeReceipt(p, row, p.Start.Add(time.Second))
	if err != nil || !owned || receipt.HistoryID != "" || receipt.Disposition != "guarded" || receipt.Proof == nil || !receipt.ReceivedAt.Equal(p.Start) {
		t.Fatal(receipt, owned, err)
	}
	row.MemberSeq = 2
	if _, _, err := historyqual.AttributeReceipt(p, row, p.Start); err == nil {
		t.Fatal("mismatched lifecycle sequence accepted")
	}
	row.MemberSeq = 1
	row.MemberRef.Generation = 2
	if _, _, err := historyqual.AttributeReceipt(p, row, p.Start); err == nil {
		t.Fatal("mismatched episode reference accepted")
	}
	row.MemberRef = ref
	row.CallbackSourceID = "other"
	if _, _, err := historyqual.AttributeReceipt(p, row, p.Start); err == nil {
		t.Fatal("wrong callback source accepted")
	}
	row.CallbackSourceID = row.DeliveryID
	row.MemberStart = row.MemberStart.Add(time.Second)
	if _, _, err := historyqual.AttributeReceipt(p, row, p.Start); err == nil {
		t.Fatal("different native member pair accepted")
	}
	row.Labels = map[string]string{"oscar_test_run_id": "someone-else"}
	if _, owned, err := historyqual.AttributeReceipt(p, row, p.Start); owned || err != nil {
		t.Fatal("unrelated member retained", owned, err)
	}
}

func indexPointer(value int) *int { return &value }
