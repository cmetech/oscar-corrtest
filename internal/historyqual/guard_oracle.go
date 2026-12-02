package historyqual

import (
	"encoding/json"
	"fmt"
	"reflect"
	"strconv"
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
	if a.GuardState == nil || b.GuardState == nil {
		return false
	}
	aState, bState := *a.GuardState, *b.GuardState
	aState.ResolvedAt = aState.ResolvedAt.UTC()
	bState.ResolvedAt = bState.ResolvedAt.UTC()
	a.GuardState = &aState
	b.GuardState = &bState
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
	if name == "older-clear" {
		return assessOlderGuard(p, before, after)
	}
	if len(events) < 2 {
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
	if err != nil || !next.ReceivedAt.After(before.CollectedAt) || next.Disposition != expected || next.HistoryID != "" || next.NativeFingerprint == first.NativeFingerprint || next.Proof.FanIn.CommandFingerprint != first.Proof.FanIn.CommandFingerprint || !guardTerminal(next, after) {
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
			if !guardReceiptOutcome(r, next) {
				return result("INCONCLUSIVE", "unexpected variant callback outcome")
			}
			continue
		}
		retained.Receipts = append(retained.Receipts, r)
	}
	if AssessGuardCheckpoint(p, last.ID, retained).Verdict != "PASS" {
		return result("INCONCLUSIVE", "unexpected or missing original responsibility")
	}
	return result("PASS", "named ordinary guard preserved committed History and terminal responsibility")
}

func assessOlderGuard(p Plan, before, after Snapshot) Assessment {
	result := func(v, why string) Assessment { return Assessment{"older-clear", v, why} }
	if p.Format != GuardFormat || p.Validate() != nil {
		return result("INCONCLUSIVE", "invalid guard plan")
	}
	firstEvent, lastEvent := p.Events[5], p.Events[6]
	if AssessGuardCheckpoint(p, lastEvent.ID, before).Verdict != "PASS" || validateSnapshot(p, after) != nil || !SameDatabaseBoot(before.Database, after.Database) || !after.CollectedAt.After(before.CollectedAt) {
		return result("INCONCLUSIVE", "invalid predecessor or final evidence")
	}
	first, err := guardFiring(p, firstEvent, before)
	if err != nil {
		return result("INCONCLUSIVE", "first source missing")
	}
	last, err := guardFiring(p, lastEvent, after)
	if err != nil || last.Disposition != "created" || last.HistoryID == "" || last.HistoryID == first.HistoryID || last.NativeFingerprint == first.NativeFingerprint || last.Proof.FanIn.CommandFingerprint != first.Proof.FanIn.CommandFingerprint || !last.ReceivedAt.After(before.CollectedAt) || !guardTerminal(last, after) {
		return result("INCONCLUSIVE", "distinct completed older segment and terminal required")
	}
	var old, newRow History
	count := 0
	for _, h := range after.Histories {
		if h.Source != first.Source {
			continue
		}
		count++
		if h.ID == first.HistoryID {
			old = h
		}
		if h.ID == last.HistoryID {
			newRow = h
		}
	}
	if count != 2 || old.ID == "" || newRow.ID == "" {
		return result("INCONCLUSIVE", "two exact owned segments required")
	}
	left, err := guardIdentity(old.IdentityLabels, true)
	if err != nil {
		return result("INCONCLUSIVE", err.Error())
	}
	right, err := guardIdentity(newRow.IdentityLabels, true)
	if err != nil || left != right || old.NotifierID != newRow.NotifierID || old.Fingerprint != newRow.Fingerprint {
		return result("INCONCLUSIVE", "full stable consolidation identity differs")
	}
	q := lastEvent.Request(p)
	if !newRow.Clear || newRow.Status != "resolved" || newRow.ResolutionSource != "self_clear" || newRow.DistinctCount != 1 || !newRow.First.Equal(q.StartsAt) || !newRow.Last.Equal(q.StartsAt) || newRow.Uptime != strconv.FormatInt(*lastEvent.Uptime, 10) {
		return result("FAIL", "older clear segment clock or outcome differs")
	}
	for _, h := range before.Histories {
		if h.ID == old.ID && !guardSameHistory(h, old) {
			return result("FAIL", "original clear segment changed")
		}
	}
	retained := after
	retained.Histories = nil
	retained.Pairs = nil
	retained.Receipts = nil
	for _, h := range after.Histories {
		if h.ID != last.HistoryID {
			retained.Histories = append(retained.Histories, h)
		}
	}
	pairCount := 0
	for _, pair := range after.Pairs {
		if pair.HistoryID == last.HistoryID {
			if pair.Fingerprint != last.NativeFingerprint || !pair.Start.Equal(last.NativeStart) {
				return result("INCONCLUSIVE", "older segment occurrence identity differs")
			}
			pairCount++
			continue
		}
		retained.Pairs = append(retained.Pairs, pair)
	}
	if pairCount != 1 {
		return result("INCONCLUSIVE", "exact older occurrence owner missing")
	}
	for _, r := range after.Receipts {
		if r.Source == last.Source && r.NativeFingerprint == last.NativeFingerprint && r.NativeStart.Equal(last.NativeStart) && r.EpisodeRef == last.EpisodeRef {
			if !guardReceiptOutcome(r, last) {
				return result("INCONCLUSIVE", "unexpected older variant callback outcome")
			}
			continue
		}
		retained.Receipts = append(retained.Receipts, r)
	}
	if AssessGuardCheckpoint(p, lastEvent.ID, retained).Verdict != "PASS" {
		return result("INCONCLUSIVE", "unexpected or missing predecessor responsibility")
	}
	return result("PASS", "same consolidation identity retained separate older-clock clear segment")
}
