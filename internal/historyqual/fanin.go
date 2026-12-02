package historyqual

import (
	"encoding/json"
	"fmt"
	"time"
)

const FanInFormat = "corrtest-history-fanin-v1"

// CompileFanIn generates only bounded ordinary problem sources. Variant identity
// lives in the plan: no variant/round label can accidentally change History identity.
func CompileFanIn(runID, target string, start time.Time, keys, rounds int) (Plan, error) {
	return compileFanIn(runID, target, start, keys, rounds, 0)
}
func CompileAgedFanIn(runID, target string, start time.Time, keys, rounds int) (Plan, error) {
	return compileFanIn(runID, target, start, keys, rounds, 900)
}
func compileFanIn(runID, target string, start time.Time, keys, rounds, hold int) (Plan, error) {
	p := Plan{FixtureHoldSeconds: hold, Format: FanInFormat, RunID: runID, Target: target, Start: start.UTC().Truncate(time.Second), FanInKeys: keys, Repeats: rounds, Spacing: 15, Validity: 10}
	if !safeID.MatchString(runID) || !safeID.MatchString(target) || start.Year() < 2000 || start.Year() > 2100 || keys < 1 || keys > 16 || rounds < 1 || rounds > 32 || (hold != 0 && hold != 900) {
		return Plan{}, fmt.Errorf("invalid bounded native fan-in plan")
	}
	variants := []string{"major", "minor", "warning", "critical"}
	for round := 0; round < rounds+2; round++ {
		for key := 0; key < keys; key++ {
			for variant, severity := range variants {
				if round == 0 && variant != 0 {
					continue
				}
				offset := fanInRoundOffset(p, round)
				p.Events = append(p.Events, Event{ID: fmt.Sprintf("fanin-%02d-%02d-%s", round, key, severity), Case: fmt.Sprintf("fanin-%02d", key), Source: "problem", Mode: "trap_clear", Send: offset, At: offset, End: offset + 10, Severity: severity})
			}
		}
	}
	return p, nil
}

// FanInProof retains the actual effective source decision. It is projected from
// the same callback manifest already joined and verified by the native proof.
type FanInProof struct {
	CommandDeliveryID  string          `json:"commandDeliveryId"`
	CommandCallbackID  string          `json:"commandCallbackId"`
	ReceiptDigest      string          `json:"receiptDigest"`
	CommandDigest      string          `json:"commandDigest"`
	CommandFingerprint string          `json:"commandFingerprint"`
	Decision           json.RawMessage `json:"decision"`
}
type fanInPolicy struct {
	Fingerprint string   `json:"fingerprint"`
	Publication string   `json:"publication_id"`
	Generation  int64    `json:"generation"`
	Serving     string   `json:"serving_mode"`
	Mode        string   `json:"mode"`
	Fields      []string `json:"used_fields"`
}

func ValidateFanInSource(p Plan, r ReceiptRow) error {
	if p.Validate() != nil {
		return fmt.Errorf("invalid fan-in plan")
	}
	return validateFanInSource(p, r)
}
func validateFanInSource(p Plan, r ReceiptRow) error {
	bad := fmt.Errorf("fan-in source policy or generated variant invalid")
	if p.Format != FanInFormat || r.FanIn == nil {
		return bad
	}
	if r.FanIn.CommandDeliveryID != r.DeliveryID || r.FanIn.CommandCallbackID != r.CallbackID || !receiptDigestPattern.MatchString(r.FanIn.ReceiptDigest) || r.FanIn.CommandDigest != r.FanIn.ReceiptDigest {
		return bad
	}
	var policy fanInPolicy
	if json.Unmarshal(r.FanIn.Decision, &policy) != nil || policy.Fingerprint == "" || policy.Fingerprint != r.FanIn.CommandFingerprint || policy.Publication == "" || policy.Generation < 0 || policy.Serving != "compatibility" || policy.Mode != "excluded" {
		return bad
	}
	required := map[string]bool{"alertname": false, "correlation_key": false, "oscar_test_event_id": false, "oscar_test_harness": false, "oscar_test_run_id": false, "resolution_mode": false}
	seen := map[string]bool{}
	for _, f := range policy.Fields {
		if seen[f] || f == "severity" || f == "am_fingerprint" {
			return bad
		}
		seen[f] = true
		if _, ok := required[f]; ok {
			required[f] = true
		} else if f != "is_resolution" {
			return bad
		}
	}
	for _, ok := range required {
		if !ok {
			return bad
		}
	}
	start, state := r.NativeStart, r.NativeState
	if r.DroppedSource != nil {
		start, state = r.MemberStart, r.MemberState
	}
	for _, e := range p.Events {
		if !p.Start.Add(time.Duration(e.At) * time.Second).Equal(start) {
			continue
		}
		req := e.Request(p)
		match := true
		for k, v := range req.Labels {
			if k == "severity" && state == "resolved" {
				continue
			}
			if r.Labels[k] != v {
				match = false
			}
		}
		if match {
			return nil
		}
	}
	return bad
}

func fanInRoundOffset(p Plan, round int) int {
	offset := round * 15
	if round >= 2 {
		offset += p.FixtureHoldSeconds
	}
	return offset
}
func fanInEventRound(p Plan, e Event) int {
	offset := e.Send
	if offset >= 30+p.FixtureHoldSeconds {
		offset -= p.FixtureHoldSeconds
	}
	return offset / 15
}
func fanInMeasuredStart(p Plan) time.Time {
	return p.Start.Add(time.Duration(fanInRoundOffset(p, 2)) * time.Second)
}
