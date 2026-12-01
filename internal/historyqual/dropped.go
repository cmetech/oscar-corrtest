package historyqual

import (
	"fmt"
	"regexp"
	"time"
)

// DroppedSourceProof is the atomic callback/source-command chain retained when
// a completed guarded write deliberately has no History/native binding.
type DroppedSourceProof struct {
	CallbackState       string         `json:"callbackState"`
	SourceType          string         `json:"sourceType"`
	SourceDeliveryID    string         `json:"sourceDeliveryId"`
	SourceCallbackID    string         `json:"sourceCallbackId"`
	SourceDigest        string         `json:"sourceDigest"`
	ReceiptDigest       string         `json:"receiptDigest"`
	SourceHistoryNull   bool           `json:"sourceHistoryNull"`
	CommandDeliveryID   string         `json:"commandDeliveryId"`
	CommandDigest       string         `json:"commandDigest"`
	CommandCallbackID   string         `json:"commandCallbackId"`
	CommandStart        time.Time      `json:"commandStart"`
	CommandStatus       string         `json:"commandStatus"`
	CommandSourceStatus string         `json:"commandSourceStatus"`
	CommandAlertName    string         `json:"commandAlertName"`
	CommandLabels       []CommandLabel `json:"commandLabels"`
}
type CommandLabel struct {
	Label string `json:"Label"`
	Value string `json:"Value"`
}

var receiptDigestPattern = regexp.MustCompile(`^[0-9a-f]{64}$`)

func attributeDropped(p Plan, r ReceiptRow, observed time.Time) (Receipt, bool, error) {
	bad := func() (Receipt, bool, error) {
		return Receipt{}, false, fmt.Errorf("owned dropped callback/receipt correspondence invalid")
	}
	d := r.DroppedSource
	if d == nil || p.Validate() != nil || observed.IsZero() || r.ReceivedAt.IsZero() || observed.Before(r.ReceivedAt) || r.CreatedAt.IsZero() || r.AdmittedAt.IsZero() || r.AdmittedAt.Before(r.CreatedAt) || r.ReceiptState != "complete" || r.HistoryID != "" {
		return bad()
	}
	switch r.Disposition {
	case "guarded", "receipt_echo_guarded", "stale_echo_guarded":
	default:
		return bad()
	}
	// A distinct proof cannot disguise or replace an existing native binding.
	if r.BindingCallbackID != "" || r.BindingIndex != nil || r.LifecycleSeq != 0 || r.EpisodeRef != (EpisodeRef{}) || r.NativeFingerprint != "" || !r.NativeStart.IsZero() || r.NativeState != "" {
		return bad()
	}
	if r.ReceiptID == "" || r.DeliveryID == "" || r.CallbackID == "" || r.CallbackID != r.MemberCallbackID || r.CallbackSourceID != r.DeliveryID || r.Index == nil || r.MemberIndex == nil || *r.Index < 0 || *r.Index != *r.MemberIndex || r.MemberSeq == 0 || !r.MemberRef.valid() || r.MemberFingerprint == "" || r.MemberStart.IsZero() || !r.MemberStart.Equal(r.AlertStart) || r.AlertState != r.MemberState || (r.MemberState != "firing" && r.MemberState != "resolved") {
		return bad()
	}
	if d.CallbackState != "source_dropped" || d.SourceType != "HistoryWriteReceipt" || !d.SourceHistoryNull || d.SourceDeliveryID != r.DeliveryID || d.CommandDeliveryID != r.DeliveryID || d.SourceCallbackID != r.CallbackID || d.CommandCallbackID != r.CallbackID || !receiptDigestPattern.MatchString(d.ReceiptDigest) || d.SourceDigest != d.ReceiptDigest || d.CommandDigest != d.ReceiptDigest || !d.CommandStart.Equal(r.MemberStart) || d.CommandStatus != r.MemberState || d.CommandSourceStatus != r.MemberState || d.CommandAlertName != r.Labels["alertname"] || len(d.CommandLabels) > 128 {
		return bad()
	}
	labels := map[string]string{}
	for _, label := range d.CommandLabels {
		if label.Label == "" {
			return bad()
		}
		if _, exists := labels[label.Label]; exists {
			return bad()
		}
		labels[label.Label] = label.Value
	}
	if labels["am_fingerprint"] != r.MemberFingerprint {
		return bad()
	}
	matched := false
	for _, e := range p.Events {
		req := e.Request(p)
		if req.Labels["oscar_test_event_id"] != r.Labels["oscar_test_event_id"] {
			continue
		}
		same := true
		for key, value := range req.Labels {
			if key == "severity" {
				continue
			}
			if r.Labels[key] != value || (key != "alertname" && labels[key] != value) {
				same = false
			}
		}
		if same {
			matched = true
			break
		}
	}
	if !matched {
		return bad()
	}
	return Receipt{ReceivedAt: r.ReceivedAt, CreatedAt: r.CreatedAt, AdmittedAt: r.AdmittedAt, Proof: &r, LifecycleSeq: r.MemberSeq, EpisodeRef: r.MemberRef, ID: r.ReceiptID, CallbackID: r.CallbackID, Source: r.Labels["oscar_test_event_id"], NativeFingerprint: r.MemberFingerprint, NativeStart: r.MemberStart, NativeState: r.MemberState, State: r.ReceiptState, Disposition: r.Disposition, HistoryID: r.HistoryID, ObservedAt: observed}, true, nil
}
