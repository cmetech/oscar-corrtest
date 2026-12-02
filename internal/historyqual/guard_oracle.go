package historyqual

import (
	"encoding/json"
	"fmt"
	"reflect"
)

func guardIdentity(raw string, stable bool) (string, error) {
	var pairs [][]string
	if err := json.Unmarshal([]byte(raw), &pairs); err != nil || len(pairs) == 0 || len(pairs) > 128 {
		return "", fmt.Errorf("full persisted identity missing")
	}
	labels := map[string]string{}
	seen := map[string]bool{}
	for _, pair := range pairs {
		if len(pair) != 2 || pair[0] == "" || seen[pair[0]] {
			return "", fmt.Errorf("ambiguous persisted identity")
		}
		seen[pair[0]] = true
		if stable && (pair[0] == "sysuptimeinstance" || pair[0] == "am_fingerprint") {
			continue
		}
		labels[pair[0]] = pair[1]
	}
	b, err := json.Marshal(labels)
	return string(b), err
}

func guardSameHistory(a, b History) bool {
	left, err := guardIdentity(a.IdentityLabels, false)
	if err != nil {
		return false
	}
	right, err := guardIdentity(b.IdentityLabels, false)
	if err != nil || left != right {
		return false
	}
	a.IdentityLabels = ""
	b.IdentityLabels = ""
	// SQL and JSON may use different time locations for the same UTC instant.
	a.First = a.First.UTC()
	a.Last = a.Last.UTC()
	a.ClearEvidenceCreatedAt = a.ClearEvidenceCreatedAt.UTC()
	b.First = b.First.UTC()
	b.Last = b.Last.UTC()
	b.ClearEvidenceCreatedAt = b.ClearEvidenceCreatedAt.UTC()
	return reflect.DeepEqual(a, b)
}

// AssessGuardCase proves a committed named drop against a retained prerequisite.
// Transport acceptance alone is never an outcome or a terminal responsibility.
func AssessGuardCase(p Plan, name string, before, after Snapshot) Assessment {
	result := func(v, why string) Assessment { return Assessment{name, v, why} }
	var events []Event
	for _, e := range p.Events {
		if e.Case == name {
			events = append(events, e)
		}
	}
	if len(events) < 2 || name == "older-clear" {
		return result("INCONCLUSIVE", "case oracle unavailable")
	}
	last := events[len(events)-1]
	if AssessGuardCheckpoint(p, last.ID, before).Verdict != "PASS" || validateSnapshot(p, after) != nil || !SameDatabaseBoot(before.Database, after.Database) || !after.CollectedAt.After(before.CollectedAt) {
		return result("INCONCLUSIVE", "invalid prerequisite or final evidence")
	}
	source := last.Request(p).Labels["oscar_test_event_id"]
	first, err := guardFiring(p, events[0], before)
	if err != nil {
		return result("INCONCLUSIVE", "original source missing")
	}
	next, err := guardFiring(p, last, after)
	expected := "receipt_echo_guarded"
	if name == "stale-echo" {
		expected = "stale_echo_guarded"
	}
	if err != nil || next.Disposition != expected || next.HistoryID != "" || next.NativeFingerprint == first.NativeFingerprint || next.Proof.FanIn.CommandFingerprint != first.Proof.FanIn.CommandFingerprint || !guardTerminal(next, after) {
		return result("INCONCLUSIVE", "named ordinary drop and distinct terminal variant required")
	}
	sources := map[string]bool{}
	for _, e := range events {
		sources[e.Request(p).Labels["oscar_test_event_id"]] = true
	}
	original := map[string]History{}
	for _, h := range before.Histories {
		if sources[h.Source] {
			original[h.ID] = h
		}
	}
	count := 0
	for _, h := range after.Histories {
		if !sources[h.Source] {
			continue
		}
		count++
		old, ok := original[h.ID]
		if !ok || !guardSameHistory(old, h) {
			return result("FAIL", "guard changed History checkpoint")
		}
	}
	if count != len(original) {
		return result("INCONCLUSIVE", "prior History evidence missing")
	}
	// Strip only the exact new variant, then recheck all original ownership.
	retained := after
	retained.Receipts = nil
	for _, r := range after.Receipts {
		if r.Source == source && r.NativeFingerprint == next.NativeFingerprint && r.NativeStart.Equal(next.NativeStart) && r.EpisodeRef == next.EpisodeRef {
			continue
		}
		retained.Receipts = append(retained.Receipts, r)
	}
	if AssessGuardCheckpoint(p, last.ID, retained).Verdict != "PASS" {
		return result("INCONCLUSIVE", "unexpected or missing original responsibility")
	}
	return result("PASS", "named ordinary guard preserved committed History and terminal responsibility")
}
