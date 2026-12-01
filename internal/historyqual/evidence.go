package historyqual

import (
	"fmt"
	"time"
)

// Receipt is a small operator-collected fact from a verified callback/source link.
// ObservedAt is when the collector first saw completion, not exact commit time.
type Receipt struct {
	ID                string    `json:"id"`
	CallbackID        string    `json:"callbackId"`
	Source            string    `json:"source"`
	NativeFingerprint string    `json:"nativeFingerprint"`
	NativeStart       time.Time `json:"nativeStart"`
	NativeState       string    `json:"nativeState"`
	State             string    `json:"state"`
	Disposition       string    `json:"disposition"`
	HistoryID         string    `json:"historyId"`
	ObservedAt        time.Time `json:"observedAt"`
}

// ProveSmoke requires three durable facts, never an input acknowledgement.
func ProveSmoke(p Plan, receipts []Receipt) error {
	if err := p.Validate(); err != nil {
		return err
	}
	firstRequest, nextRequest := p.Events[0].Request(p), p.Events[1].Request(p)
	source := firstRequest.Labels["oscar_test_event_id"]
	var first, terminal, next *Receipt
	for i := range receipts {
		r := &receipts[i]
		if r.Source != source || r.State != "complete" || r.ID == "" || r.CallbackID == "" || r.NativeFingerprint == "" || r.ObservedAt.IsZero() {
			continue
		}
		if r.NativeStart.Equal(firstRequest.StartsAt) {
			if r.NativeState == "firing" && r.HistoryID != "" && (r.Disposition == "created" || r.Disposition == "updated") {
				if first == nil || r.ObservedAt.Before(first.ObservedAt) {
					first = r
				}
			}
			if r.NativeState == "resolved" {
				if terminal == nil || r.ObservedAt.Before(terminal.ObservedAt) {
					terminal = r
				}
			}
		}
		if r.NativeStart.Equal(nextRequest.StartsAt) && r.NativeState == "firing" && r.HistoryID != "" && (r.Disposition == "created" || r.Disposition == "updated") {
			if next == nil || r.ObservedAt.Before(next.ObservedAt) {
				next = r
			}
		}
	}
	if first == nil || terminal == nil || next == nil {
		return fmt.Errorf("native smoke lacks completed firing, terminal predecessor or distinct next pair")
	}
	if first.NativeFingerprint != terminal.NativeFingerprint || first.NativeFingerprint != next.NativeFingerprint || first.ID == terminal.ID || first.ID == next.ID || terminal.ID == next.ID {
		return fmt.Errorf("native smoke identity or receipt correspondence changed")
	}
	if first.ObservedAt.IsZero() || !first.ObservedAt.Before(firstRequest.EndsAt) || !terminal.ObservedAt.After(first.ObservedAt) || !next.ObservedAt.After(terminal.ObservedAt) || !next.ObservedAt.Before(nextRequest.EndsAt) {
		return fmt.Errorf("native smoke completion was not observed before expiry in sequence")
	}
	return nil
}
