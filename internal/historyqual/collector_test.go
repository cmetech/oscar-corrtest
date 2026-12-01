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
	row := historyqual.ReceiptRow{ReceiptID: "history-receipt", DeliveryID: "source-delivery", CallbackID: "native-callback", CallbackSourceID: "source-delivery", BindingCallbackID: "native-callback", MemberCallbackID: "native-callback", Index: 0, BindingIndex: 0, MemberIndex: 0, Labels: req.Labels, NativeFingerprint: "abc", MemberFingerprint: "abc", NativeStart: req.StartsAt, MemberStart: req.StartsAt, AlertStart: req.StartsAt, NativeState: "resolved", MemberState: "resolved", ReceiptState: "complete", Disposition: "guarded"}
	receipt, owned, err := historyqual.AttributeReceipt(p, row, p.Start.Add(time.Second))
	if err != nil || !owned || receipt.HistoryID != "" || receipt.Disposition != "guarded" {
		t.Fatal(receipt, owned, err)
	}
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
