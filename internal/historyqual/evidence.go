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
	ReceivedAt        time.Time   `json:"receivedAt"`
	CreatedAt         time.Time   `json:"createdAt"`
	AdmittedAt        time.Time   `json:"admittedAt"`
	Proof             *ReceiptRow `json:"proof"`
	LifecycleSeq      uint64      `json:"lifecycleSeq"`
	EpisodeRef        EpisodeRef  `json:"episodeRef"`
	ID                string      `json:"id"`
	CallbackID        string      `json:"callbackId"`
	Source            string      `json:"source"`
	NativeFingerprint string      `json:"nativeFingerprint"`
	NativeStart       time.Time   `json:"nativeStart"`
	NativeState       string      `json:"nativeState"`
	State             string      `json:"state"`
	Disposition       string      `json:"disposition"`
	HistoryID         string      `json:"historyId"`
	ObservedAt        time.Time   `json:"observedAt"`
}

func smokeMembers(p Plan, receipts []Receipt) (first, terminal, next *Receipt) {
	firstRequest, nextRequest := p.Events[0].Request(p), p.Events[1].Request(p)
	source := firstRequest.Labels["oscar_test_event_id"]
	for i := range receipts {
		r := &receipts[i]
		if r.Source != source || r.State != "complete" || r.ID == "" || r.CallbackID == "" || r.NativeFingerprint == "" || r.ObservedAt.IsZero() {
			continue
		}
		firing := r.NativeState == "firing" && r.HistoryID != "" && (r.Disposition == "created" || r.Disposition == "updated")
		if r.NativeStart.Equal(firstRequest.StartsAt) {
			if firing && (first == nil || r.ObservedAt.Before(first.ObservedAt)) {
				first = r
			}
			if r.NativeState == "resolved" && (terminal == nil || r.ObservedAt.Before(terminal.ObservedAt)) {
				terminal = r
			}
		}
		if r.NativeStart.Equal(nextRequest.StartsAt) && firing && (next == nil || r.ObservedAt.Before(next.ObservedAt)) {
			next = r
		}
	}
	return first, terminal, next
}

func provePredecessor(p Plan, first, terminal *Receipt) error {
	if first == nil || terminal == nil {
		return fmt.Errorf("native smoke lacks completed firing and terminal predecessor")
	}
	if first.NativeFingerprint != terminal.NativeFingerprint || first.ID == terminal.ID || first.CallbackID == terminal.CallbackID {
		return fmt.Errorf("native predecessor identity correspondence changed")
	}
	if first.LifecycleSeq == 0 || terminal.LifecycleSeq <= first.LifecycleSeq || !first.EpisodeRef.valid() || first.EpisodeRef != terminal.EpisodeRef {
		return fmt.Errorf("native predecessor lifecycle scope invalid")
	}
	if !first.ObservedAt.Before(p.Events[0].Request(p).EndsAt) || terminal.ObservedAt.Before(first.ObservedAt) || !terminal.ObservedAt.Before(p.Start.Add(time.Duration(p.Events[1].Send)*time.Second)) {
		return fmt.Errorf("native predecessor was not observed in time before next offer")
	}
	return nil
}

func ProvePredecessor(p Plan, receipts []Receipt) error {
	if err := p.Validate(); err != nil {
		return err
	}
	first, terminal, _ := smokeMembers(p, receipts)
	return provePredecessor(p, first, terminal)
}

// ProveSmoke requires three durable facts, never an input acknowledgement.
func ProveSmoke(p Plan, receipts []Receipt) error {
	if err := p.Validate(); err != nil {
		return err
	}
	first, terminal, next := smokeMembers(p, receipts)
	if err := provePredecessor(p, first, terminal); err != nil {
		return err
	}
	if next == nil {
		return fmt.Errorf("native smoke lacks a completed distinct next pair")
	}
	if next.NativeFingerprint != first.NativeFingerprint || next.ID == first.ID || next.ID == terminal.ID || next.CallbackID == first.CallbackID || next.CallbackID == terminal.CallbackID || next.LifecycleSeq == 0 || !next.EpisodeRef.valid() {
		return fmt.Errorf("native next pair correspondence changed")
	}
	if !next.ObservedAt.After(terminal.ObservedAt) || !next.ObservedAt.Before(p.Events[1].Request(p).EndsAt) {
		return fmt.Errorf("native next pair was not observed before expiry")
	}
	return nil
}
