package historyqual

import (
	"fmt"
	"time"
)

// ReceiptRow is a fixed, bounded projection of the receipt, its callback and the
// corresponding retained batch member. It never contains a whole callback batch.
type ReceiptRow struct {
	GuardOrdinary     *bool               `json:"guardOrdinary,omitempty"`
	FanIn             *FanInProof         `json:"fanIn,omitempty"`
	DroppedSource     *DroppedSourceProof `json:"droppedSource,omitempty"`
	AlertState        string              `json:"alertState,omitempty"`
	ReceivedAt        time.Time           `json:"receivedAt"`
	CreatedAt         time.Time           `json:"createdAt"`
	AdmittedAt        time.Time           `json:"admittedAt"`
	LifecycleSeq      uint64              `json:"lifecycleSeq"`
	MemberSeq         uint64              `json:"memberSeq"`
	EpisodeRef        EpisodeRef          `json:"episodeRef"`
	MemberRef         EpisodeRef          `json:"memberRef"`
	ReceiptID         string              `json:"receiptId"`
	DeliveryID        string              `json:"deliveryId"`
	CallbackID        string              `json:"callbackId"`
	CallbackSourceID  string              `json:"callbackSourceId"`
	BindingCallbackID string              `json:"bindingCallbackId"`
	MemberCallbackID  string              `json:"memberCallbackId"`
	Index             *int                `json:"index"`
	BindingIndex      *int                `json:"bindingIndex"`
	MemberIndex       *int                `json:"memberIndex"`
	Labels            map[string]string   `json:"labels"`
	NativeFingerprint string              `json:"nativeFingerprint"`
	MemberFingerprint string              `json:"memberFingerprint"`
	NativeStart       time.Time           `json:"nativeStart"`
	MemberStart       time.Time           `json:"memberStart"`
	AlertStart        time.Time           `json:"alertStart"`
	NativeState       string              `json:"nativeState"`
	MemberState       string              `json:"memberState"`
	ReceiptState      string              `json:"receiptState"`
	Disposition       string              `json:"disposition"`
	HistoryID         string              `json:"historyId"`
}

func AttributeReceipt(p Plan, r ReceiptRow, observed time.Time) (Receipt, bool, error) {
	if r.Labels["oscar_test_run_id"] != p.RunID {
		return Receipt{}, false, nil
	}
	if p.Validate() != nil {
		return Receipt{}, false, fmt.Errorf("invalid receipt plan")
	}
	return attributeReceipt(p, r, observed)
}

// Internal callers validate the full generated plan once before bounded loops.
func attributeReceipt(p Plan, r ReceiptRow, observed time.Time) (Receipt, bool, error) {
	if r.Labels["oscar_test_run_id"] != p.RunID {
		return Receipt{}, false, nil
	}
	if p.Format == FanInFormat {
		if err := validateFanInSource(p, r); err != nil {
			return Receipt{}, false, err
		}
	}
	if p.Format == GuardFormat {
		if err := validateGuardSource(p, r); err != nil {
			return Receipt{}, false, err
		}
	}
	if r.DroppedSource != nil {
		return attributeDropped(p, r, observed)
	}
	bad := func() (Receipt, bool, error) {
		return Receipt{}, false, fmt.Errorf("owned callback/receipt correspondence invalid")
	}
	if r.ReceivedAt.IsZero() || observed.Before(r.ReceivedAt) || r.LifecycleSeq == 0 || r.LifecycleSeq != r.MemberSeq || !r.EpisodeRef.valid() || r.EpisodeRef != r.MemberRef || observed.IsZero() || r.ReceiptID == "" || r.DeliveryID == "" || r.CallbackID == "" || r.CallbackID != r.BindingCallbackID || r.CallbackID != r.MemberCallbackID || r.DeliveryID != r.CallbackSourceID || r.Index == nil || r.BindingIndex == nil || r.MemberIndex == nil || *r.Index < 0 || *r.Index != *r.BindingIndex || *r.Index != *r.MemberIndex || r.NativeFingerprint == "" || r.NativeFingerprint != r.MemberFingerprint || r.NativeStart.IsZero() || !r.NativeStart.Equal(r.MemberStart) || !r.NativeStart.Equal(r.AlertStart) || r.NativeState != r.MemberState || (r.NativeState != "firing" && r.NativeState != "resolved") {
		return bad()
	}
	// Callback severity may become cleared on a resolve. Every other generated
	// identity label must match a known source, including mode and clear identity.
	matched := false
	for _, e := range p.Events {
		req := e.Request(p)
		if req.Labels["oscar_test_event_id"] != r.Labels["oscar_test_event_id"] {
			continue
		}
		same := true
		for k, v := range req.Labels {
			if k != "severity" && r.Labels[k] != v {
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
	return Receipt{ReceivedAt: r.ReceivedAt, CreatedAt: r.CreatedAt, AdmittedAt: r.AdmittedAt, Proof: &r, LifecycleSeq: r.LifecycleSeq, EpisodeRef: r.EpisodeRef, ID: r.ReceiptID, CallbackID: r.CallbackID, Source: r.Labels["oscar_test_event_id"], NativeFingerprint: r.NativeFingerprint, NativeStart: r.NativeStart, NativeState: r.NativeState, State: r.ReceiptState, Disposition: r.Disposition, HistoryID: r.HistoryID, ObservedAt: observed}, true, nil
}
