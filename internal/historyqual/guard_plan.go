package historyqual

import (
	"fmt"
	"reflect"
	"time"
)

const GuardFormat = "corrtest-history-guard-variants-v1"

// GuardOffer binds the planned transport clock to the recorded prerequisite
// observation. The runner and offline verifier separately prove that prerequisite.
type GuardOffer struct {
	EventID   string    `json:"eventId"`
	ReadyAt   time.Time `json:"readyAt"`
	OfferAt   time.Time `json:"offerAt"`
	ExpiresAt time.Time `json:"expiresAt"`
}

func PrepareGuardOffer(p Plan, e Event, ready time.Time) (GuardOffer, error) {
	if p.Format != GuardFormat || p.Validate() != nil || ready.IsZero() {
		return GuardOffer{}, fmt.Errorf("invalid guard phase")
	}
	found := false
	for _, expected := range p.Events {
		if reflect.DeepEqual(expected, e) {
			found = true
		}
	}
	if !found {
		return GuardOffer{}, fmt.Errorf("unknown guard event")
	}
	earliest := p.Start.Add(time.Duration(e.Send) * time.Second)
	if ready.Before(earliest) {
		return GuardOffer{}, fmt.Errorf("guard phase precedes case")
	}
	offer := ready.UTC().Add(2 * time.Second).Truncate(time.Second)
	if offer.Before(ready.Add(2 * time.Second)) {
		offer = offer.Add(time.Second)
	}
	if source := p.Start.Add(time.Duration(e.At) * time.Second); offer.Before(source) {
		offer = source
	}
	expires := offer.Add(10 * time.Second)
	if !expires.Add(30 * time.Second).Before(earliest.Add(180 * time.Second)) {
		return GuardOffer{}, fmt.Errorf("guard phase exceeded case deadline")
	}
	return GuardOffer{EventID: e.ID, ReadyAt: ready.UTC(), OfferAt: offer, ExpiresAt: expires}, nil
}

func GuardRequest(p Plan, e Event, phase GuardOffer) (Request, error) {
	expected, err := PrepareGuardOffer(p, e, phase.ReadyAt)
	if err != nil || expected.EventID != phase.EventID || !expected.OfferAt.Equal(phase.OfferAt) || !expected.ExpiresAt.Equal(phase.ExpiresAt) {
		return Request{}, fmt.Errorf("guard offer differs from recorded phase")
	}
	r := e.Request(p)
	r.EndsAt = phase.ExpiresAt
	return r, nil
}

// CompileGuards fixes source identity/clocks. Its runner records prerequisite-
// dependent offer times separately; the original lifecycle schedule is unchanged.
func CompileGuards(runID, target string, start time.Time) (Plan, error) {
	p := Plan{Format: GuardFormat, RunID: runID, Target: target, Start: start.UTC().Truncate(time.Second), Validity: 10}
	if !safeID.MatchString(runID) || !safeID.MatchString(target) || start.Year() < 2000 || start.Year() > 2100 {
		return Plan{}, fmt.Errorf("invalid guard qualification plan")
	}
	up := func(v int64) *int64 { return &v }
	p.Events = []Event{
		{ID: "receipt-echo-000", Case: "receipt-echo", Source: "clear", Mode: "trap_clear", Clear: true, Severity: "info", At: 0, Send: 0, End: 10, Uptime: up(1000)},
		{ID: "receipt-echo-001", Case: "receipt-echo", Source: "clear", Mode: "trap_clear", Clear: true, Severity: "warning", At: 0, Send: 0, End: 10, Uptime: up(1000)},
		{ID: "stale-echo-000", Case: "stale-echo", Source: "problem", Mode: "trap_clear", Severity: "major", At: 180, Send: 180, End: 190, Uptime: up(900)},
		{ID: "stale-echo-001", Case: "stale-echo", Source: "clear", Mode: "trap_clear", Clear: true, Severity: "info", At: 190, Send: 180, End: 190, Uptime: up(1000)},
		{ID: "stale-echo-002", Case: "stale-echo", Source: "problem", Mode: "trap_clear", Severity: "warning", At: 180, Send: 180, End: 190, Uptime: up(900)},
		{ID: "older-clear-000", Case: "older-clear", Source: "clear", Mode: "trap_clear", Clear: true, Severity: "info", At: 360, Send: 360, End: 370, Uptime: up(1000)},
		{ID: "older-clear-001", Case: "older-clear", Source: "clear", Mode: "trap_clear", Clear: true, Severity: "info", At: 355, Send: 360, End: 370, Uptime: up(900)},
	}
	return p, nil
}
