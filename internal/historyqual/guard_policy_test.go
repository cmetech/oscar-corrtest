package historyqual_test

import (
	"encoding/json"
	"github.com/cmetech/oscar-corrtest/internal/historyqual"
	"strings"
	"testing"
	"time"
)

func guardSource(p historyqual.Plan, e historyqual.Event) historyqual.ReceiptRow {
	labels := e.Request(p).Labels
	fields := []string{"alertname", "correlation_key", "oscar_test_event_id", "oscar_test_harness", "oscar_test_run_id", "resolution_mode"}
	if e.Clear {
		fields = append(fields, "is_resolution")
	}
	if e.Case == "older-clear" {
		fields = append(fields, "alert_type")
	}
	decision, _ := json.Marshal(map[string]any{"fingerprint": "history-fp", "publication_id": "compatibility-baseline", "generation": 0, "serving_mode": "compatibility", "mode": "excluded", "used_fields": fields})
	ordinary := true
	return historyqual.ReceiptRow{Labels: labels, NativeState: "firing", NativeStart: e.Request(p).StartsAt, DeliveryID: "delivery", CallbackID: "callback", GuardOrdinary: &ordinary, FanIn: &historyqual.FanInProof{CommandDeliveryID: "delivery", CommandCallbackID: "callback", ReceiptDigest: strings.Repeat("a", 64), CommandDigest: strings.Repeat("a", 64), CommandFingerprint: "history-fp", Decision: decision}}
}

// AC-4/7: an excluded native variation is not managed/refire authority.
func TestGuardSourceRequiresActualOrdinaryPolicyExclusion(t *testing.T) {
	p, _ := historyqual.CompileGuards("guard", "lab", time.Date(2026, 12, 2, 0, 0, 0, 0, time.UTC))
	for _, e := range p.Events {
		r := guardSource(p, e)
		if err := historyqual.ValidateGuardSource(p, r); err != nil {
			t.Fatal(e.ID, err)
		}
		r.GuardOrdinary = nil
		if historyqual.ValidateGuardSource(p, r) == nil {
			t.Fatal("missing authority proof accepted")
		}
	}
	r := guardSource(p, p.Events[6])
	var d map[string]any
	_ = json.Unmarshal(r.FanIn.Decision, &d)
	d["used_fields"] = append(d["used_fields"].([]any), "sysuptimeinstance")
	r.FanIn.Decision, _ = json.Marshal(d)
	if historyqual.ValidateGuardSource(p, r) == nil {
		t.Fatal("uptime-dependent OSCAR identity accepted")
	}
	r = guardSource(p, p.Events[1])
	r.Labels["severity"] = "critical"
	if historyqual.ValidateGuardSource(p, r) == nil {
		t.Fatal("unplanned native variant accepted")
	}
}
