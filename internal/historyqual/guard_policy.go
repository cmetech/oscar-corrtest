package historyqual

import (
	"encoding/json"
	"fmt"
)

// ValidateGuardSource proves the ordinary command's actual fingerprint decision.
// It complements (never replaces) exact callback/member/receipt attribution.
func ValidateGuardSource(p Plan, r ReceiptRow) error {
	if p.Validate() != nil || p.Format != GuardFormat {
		return fmt.Errorf("invalid guard plan")
	}
	return validateGuardSource(p, r)
}
func validateGuardSource(p Plan, r ReceiptRow) error {
	bad := fmt.Errorf("guard ordinary source or policy proof invalid")
	if r.GuardOrdinary == nil || !*r.GuardOrdinary || r.FanIn == nil {
		return bad
	}
	proof := r.FanIn
	if proof.CommandDeliveryID != r.DeliveryID || proof.CommandCallbackID != r.CallbackID || !receiptDigestPattern.MatchString(proof.ReceiptDigest) || proof.CommandDigest != proof.ReceiptDigest {
		return bad
	}
	var policy fanInPolicy
	if json.Unmarshal(proof.Decision, &policy) != nil || policy.Fingerprint == "" || policy.Fingerprint != proof.CommandFingerprint || policy.Publication == "" || policy.Generation < 0 || policy.Serving != "compatibility" || policy.Mode != "excluded" {
		return bad
	}
	start, state := r.NativeStart, r.NativeState
	if r.DroppedSource != nil {
		start, state = r.MemberStart, r.MemberState
	}
	for _, e := range p.Events {
		req := e.Request(p)
		if !req.StartsAt.Equal(start) {
			continue
		}
		match := true
		for key, value := range req.Labels {
			if key == "severity" && state == "resolved" {
				continue
			}
			if r.Labels[key] != value {
				match = false
			}
		}
		if !match {
			continue
		}
		required := map[string]bool{}
		for key := range req.Labels {
			if key != "severity" && key != "sysuptimeinstance" {
				required[key] = false
			}
		}
		for _, key := range policy.Fields {
			seen, exists := required[key]
			if !exists || seen {
				return bad
			}
			required[key] = true
		}
		for _, seen := range required {
			if !seen {
				return bad
			}
		}
		return nil
	}
	return bad
}
