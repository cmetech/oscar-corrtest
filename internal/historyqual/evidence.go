package historyqual

import (
	"fmt"
	"time"
)

// Receipt is a small operator-collected fact from a verified callback/source link.
// ObservedAt is when the collector first saw completion, not exact commit time.
type EpisodeRef struct {
	Authority  string `json:"authority_id"`
	Episode    string `json:"episode_id"`
	Generation uint64 `json:"generation"`
	Variant    uint64 `json:"variant_revision"`
}

func (r EpisodeRef) valid() bool {
	return r.Authority != "" && r.Episode != "" && r.Generation > 0 && r.Variant > 0
}

type Receipt struct {
	LifecycleSeq      uint64     `json:"lifecycleSeq"`
	EpisodeRef        EpisodeRef `json:"episodeRef"`
	ID                string     `json:"id"`
	CallbackID        string     `json:"callbackId"`
	Source            string     `json:"source"`
	NativeFingerprint string     `json:"nativeFingerprint"`
	NativeStart       time.Time  `json:"nativeStart"`
	NativeState       string     `json:"nativeState"`
	State             string     `json:"state"`
	Disposition       string     `json:"disposition"`
	HistoryID         string     `json:"historyId"`
	ObservedAt        time.Time  `json:"observedAt"`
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
	if first.CallbackID == terminal.CallbackID || first.CallbackID == next.CallbackID || terminal.CallbackID == next.CallbackID {
		return fmt.Errorf("native smoke callback identity reused")
	}
	if next.LifecycleSeq == 0 || !next.EpisodeRef.valid() || first.LifecycleSeq == 0 || terminal.LifecycleSeq <= first.LifecycleSeq || !first.EpisodeRef.valid() || first.EpisodeRef != terminal.EpisodeRef {
		return fmt.Errorf("native smoke lifecycle sequence or episode scope invalid")
	}
	if !terminal.ObservedAt.Before(p.Start.Add(time.Duration(p.Events[1].Send) * time.Second)) {
		return fmt.Errorf("predecessor terminal was not observed before next offer")
	}
	if first.ObservedAt.IsZero() || !first.ObservedAt.Before(firstRequest.EndsAt) || terminal.ObservedAt.Before(first.ObservedAt) || !next.ObservedAt.After(terminal.ObservedAt) || !next.ObservedAt.Before(nextRequest.EndsAt) {
		return fmt.Errorf("native smoke completion was not observed before expiry in sequence")
	}
	return nil
}
