package historyqual

import (
	"fmt"
	"strconv"
)

func guardEvent(p Plan, id string) (Event, int, error) {
	for i, e := range p.Events {
		if e.ID == id {
			return e, i, nil
		}
	}
	return Event{}, 0, fmt.Errorf("unknown guard phase")
}

func guardFiring(p Plan, e Event, s Snapshot) (Receipt, error) {
	q := e.Request(p)
	var found Receipt
	for _, r := range s.Receipts {
		if r.Source != q.Labels["oscar_test_event_id"] || !r.NativeStart.Equal(q.StartsAt) || r.NativeState != "firing" || r.Proof == nil {
			continue
		}
		match := true
		for key, value := range q.Labels {
			if r.Proof.Labels[key] != value {
				match = false
			}
		}
		if !match {
			continue
		}
		if r.State != "complete" {
			return Receipt{}, fmt.Errorf("source write pending")
		}
		if found.ID != "" && (found.EpisodeRef != r.EpisodeRef || found.NativeFingerprint != r.NativeFingerprint || found.HistoryID != r.HistoryID || found.Disposition != r.Disposition) {
			return Receipt{}, fmt.Errorf("ambiguous source responsibility")
		}
		if found.ID == "" || r.LifecycleSeq > found.LifecycleSeq {
			found = r
		}
	}
	if found.ID == "" {
		return found, fmt.Errorf("completed firing source missing")
	}
	return found, nil
}

func guardReceiptOutcome(r, f Receipt) bool {
	if r.State != "complete" {
		return false
	}
	switch r.NativeState {
	case "firing":
		return r.HistoryID == f.HistoryID && r.Disposition == f.Disposition
	case "resolved":
		return r.HistoryID == "" && r.Disposition == "guarded" && r.LifecycleSeq > f.LifecycleSeq
	default:
		return false
	}
}

func guardTerminal(f Receipt, s Snapshot) bool {
	for _, r := range s.Receipts {
		if r.Source == f.Source && r.NativeFingerprint == f.NativeFingerprint && r.NativeStart.Equal(f.NativeStart) && r.EpisodeRef == f.EpisodeRef && r.NativeState == "resolved" && r.State == "complete" && r.HistoryID == "" && r.Disposition == "guarded" && r.LifecycleSeq > f.LifecycleSeq && r.ID != f.ID && r.CallbackID != f.CallbackID && !r.ReceivedAt.Before(f.ReceivedAt) {
			return true
		}
	}
	return false
}

// AssessGuardCheckpoint is the phase barrier, not a final case verdict.
func AssessGuardCheckpoint(p Plan, id string, s Snapshot) Assessment {
	e, index, err := guardEvent(p, id)
	result := func(v, why string) Assessment { return Assessment{e.Case, v, why} }
	if err != nil || p.Format != GuardFormat || validateSnapshot(p, s) != nil || !s.SchemaClearSegments {
		return result("INCONCLUSIVE", "invalid guard checkpoint")
	}
	prior := []Event{}
	for _, x := range p.Events[:index] {
		if x.Case == e.Case {
			prior = append(prior, x)
		}
	}
	sources := map[string]bool{}
	for _, x := range p.Events {
		if x.Case == e.Case {
			sources[x.Request(p).Labels["oscar_test_event_id"]] = true
		}
	}
	rows := map[string]History{}
	for _, h := range s.Histories {
		if sources[h.Source] {
			if h.GuardState == nil || h.GuardState.OccurrenceCount < 1 || h.GuardState.Severity == "" || (h.Status == "resolved") == h.GuardState.ResolvedAt.IsZero() {
				return result("INCONCLUSIVE", "History guard state missing or inconsistent")
			}
			if _, err := guardIdentity(h.IdentityLabels, false); err != nil {
				return result("INCONCLUSIVE", "full persisted checkpoint identity missing")
			}
			rows[h.ID] = h
		}
	}
	if len(prior) == 0 {
		if len(rows) != 0 {
			return result("FAIL", "new case already has owned History")
		}
		for _, r := range s.Receipts {
			if sources[r.Source] {
				return result("FAIL", "new case already has callback responsibility")
			}
		}
		return result("PASS", "empty owned case verified")
	}
	if len(rows) != len(prior) {
		return result("INCONCLUSIVE", "checkpoint History cardinality differs")
	}
	owners := map[string]Receipt{}
	for _, previous := range prior {
		f, err := guardFiring(p, previous, s)
		if err != nil || !guardTerminal(f, s) {
			return result("INCONCLUSIVE", "committed predecessor and native terminal required")
		}
		h, ok := rows[f.HistoryID]
		if !ok || f.Disposition != "created" || h.Clear != previous.Clear || h.Fingerprint != f.Proof.FanIn.CommandFingerprint || !h.First.Equal(f.NativeStart) || !h.Last.Equal(f.NativeStart) {
			return result("INCONCLUSIVE", "predecessor History identity differs")
		}
		if previous.Uptime == nil || h.Uptime != strconv.FormatInt(*previous.Uptime, 10) {
			return result("INCONCLUSIVE", "predecessor device clock differs")
		}
		if previous.Clear {
			if h.Status != "resolved" || h.ResolutionSource != "self_clear" || h.DistinctCount != 1 {
				return result("INCONCLUSIVE", "resolved clear checkpoint differs")
			}
		} else if len(prior) == 1 {
			if h.Status != "firing" || h.ResolutionSource != "" {
				return result("INCONCLUSIVE", "problem must remain open before clear")
			}
		} else if h.Status != "resolved" || h.ResolutionSource != "trap_correlation_late" {
			return result("INCONCLUSIVE", "problem was not resolved by the ordinary clear")
		}
		if _, exists := owners[h.ID]; exists {
			return result("INCONCLUSIVE", "different source roles share History")
		}
		for _, other := range owners {
			if other.NativeFingerprint == f.NativeFingerprint || other.Proof.FanIn.CommandFingerprint == f.Proof.FanIn.CommandFingerprint {
				return result("INCONCLUSIVE", "problem and clear identity must differ")
			}
		}
		owners[h.ID] = f
	}
	pairs := map[string]bool{}
	for _, pair := range s.Pairs {
		if _, owned := rows[pair.HistoryID]; !owned {
			continue
		}
		f, known := owners[pair.HistoryID]
		if !known || pair.Fingerprint != f.NativeFingerprint || !pair.Start.Equal(f.NativeStart) || pairs[pair.HistoryID] {
			return result("INCONCLUSIVE", "unexpected occurrence owner before guard")
		}
		pairs[pair.HistoryID] = true
	}
	if len(pairs) != len(owners) {
		return result("INCONCLUSIVE", "original occurrence owner missing")
	}
	for _, r := range s.Receipts {
		if !sources[r.Source] {
			continue
		}
		known := false
		for _, f := range owners {
			if r.Source == f.Source && r.NativeFingerprint == f.NativeFingerprint && r.NativeStart.Equal(f.NativeStart) && r.EpisodeRef == f.EpisodeRef {
				if !guardReceiptOutcome(r, f) {
					return result("INCONCLUSIVE", "unexpected predecessor callback outcome")
				}
				known = true
			}
		}
		if !known {
			return result("INCONCLUSIVE", "unexpected callback responsibility before guard")
		}
	}
	return result("PASS", "committed source checkpoints and terminal predecessors verified")
}

// guardCheckpointUnchanged compares all projected case rows across the retained
// readiness observation and every subsequent pre-offer observation.
func guardCheckpointUnchanged(p Plan, e Event, before, after Snapshot) bool {
	sources := map[string]bool{}
	for _, event := range p.Events {
		if event.Case == e.Case {
			sources[event.Request(p).Labels["oscar_test_event_id"]] = true
		}
	}
	old := map[string]History{}
	for _, h := range before.Histories {
		if sources[h.Source] {
			old[h.ID] = h
		}
	}
	seen := 0
	for _, h := range after.Histories {
		if !sources[h.Source] {
			continue
		}
		seen++
		prior, ok := old[h.ID]
		if !ok || !guardSameHistory(prior, h) {
			return false
		}
	}
	return seen == len(old)
}
