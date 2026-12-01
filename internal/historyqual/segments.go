package historyqual

import (
	"fmt"
	"strconv"
)

// Groups and required resolution reasons are literal scenario expectations,
// independent of OSCAR's segment-selection implementation.
func assessSegments(p Plan, name string, s Snapshot, groups []int, resolved map[int]string) Assessment {
	result := func(v, why string) Assessment { return Assessment{name, v, why} }
	events := []Event{}
	for _, e := range p.Events {
		if e.Case == name {
			events = append(events, e)
		}
	}
	if len(events) != len(groups) {
		return result("INCONCLUSIVE", "case expectation unavailable")
	}
	ids := map[int]string{}
	historySources := map[string]string{}
	nativeSources := map[string]string{}
	expectedPairs := map[string]bool{}
	receiptPairs := map[string]bool{}
	caseSources := map[string]bool{}
	receiptIDs := map[string]bool{}
	for _, r := range s.Receipts {
		if r.ID == "" || receiptIDs[r.ID] {
			return result("INCONCLUSIVE", "missing or duplicated receipt")
		}
		receiptIDs[r.ID] = true
	}
	for i, e := range events {
		req := e.Request(p)
		source := req.Labels["oscar_test_event_id"]
		caseSources[source] = true
		found := ""
		for _, r := range s.Receipts {
			if r.Source != source || r.NativeState != "firing" || !r.NativeStart.Equal(req.StartsAt) || r.State != "complete" || r.CallbackID == "" || r.NativeFingerprint == "" || r.HistoryID == "" || (r.Disposition != "created" && r.Disposition != "updated") {
				continue
			}
			if found != "" && found != r.HistoryID {
				return result("FAIL", "one native pair targeted multiple History rows")
			}
			found = r.HistoryID
			if prior := nativeSources[source]; prior != "" && prior != r.NativeFingerprint {
				return result("FAIL", "source native fingerprint changed")
			}
			nativeSources[source] = r.NativeFingerprint
			key := fmt.Sprintf("%s/%s/%d", r.HistoryID, r.NativeFingerprint, r.NativeStart.UnixNano())
			receiptPairs[key] = true
			// G8 born-cleared problems intentionally have no occurrence-gate pair.
			bornCleared := (name == "delayed" && groups[i] == 1) || (name == "reboot" && groups[i] == 2)
			if !bornCleared {
				expectedPairs[key] = true
			}
		}
		if found == "" {
			return result("INCONCLUSIVE", "missing completed fresh source pair")
		}
		group := groups[i]
		if prior := ids[group]; prior != "" && prior != found {
			return result("FAIL", "compatible clears split their segment")
		}
		for other, id := range ids {
			if other != group && id == found {
				return result("FAIL", "distinct lifecycle segments collapsed")
			}
		}
		ids[group] = found
	}
	owned := map[string]History{}
	for _, h := range s.Histories {
		if caseSources[h.Source] {
			if _, exists := owned[h.ID]; exists {
				return result("INCONCLUSIVE", "duplicated History evidence")
			}
			owned[h.ID] = h
			if prior := historySources[h.Source]; prior != "" && prior != h.Fingerprint {
				return result("FAIL", "source History fingerprint changed")
			}
			historySources[h.Source] = h.Fingerprint
		}
	}
	for _, values := range []map[string]string{historySources, nativeSources} {
		unique := map[string]bool{}
		for _, fp := range values {
			if fp == "" || unique[fp] {
				return result("FAIL", "problem and clear fingerprint identity collapsed")
			}
			unique[fp] = true
		}
	}
	for _, r := range s.Receipts {
		if caseSources[r.Source] && r.State == "complete" && r.NativeState == "firing" && r.HistoryID != "" {
			key := fmt.Sprintf("%s/%s/%d", r.HistoryID, r.NativeFingerprint, r.NativeStart.UnixNano())
			if !receiptPairs[key] {
				return result("FAIL", "unexpected committed source pair")
			}
		}
	}
	if len(owned) > len(ids) {
		return result("FAIL", "unexpected additional History rows")
	}
	if len(owned) < len(ids) {
		return result("INCONCLUSIVE", "missing History rows")
	}
	observedPairs := map[string]bool{}
	for _, pair := range s.Pairs {
		if _, yes := owned[pair.HistoryID]; yes {
			key := fmt.Sprintf("%s/%s/%d", pair.HistoryID, pair.Fingerprint, pair.Start.UnixNano())
			if !expectedPairs[key] || observedPairs[key] {
				return result("FAIL", "unexpected or duplicate stored pair")
			}
			observedPairs[key] = true
		}
	}
	if len(observedPairs) != len(expectedPairs) {
		return result("INCONCLUSIVE", "missing stored pair linkage")
	}
	for group, id := range ids {
		h, ok := owned[id]
		if !ok {
			return result("INCONCLUSIVE", "History target not observed")
		}
		indices := []int{}
		for i, g := range groups {
			if g == group {
				indices = append(indices, i)
			}
		}
		first, last := events[indices[0]], events[indices[len(indices)-1]]
		if h.Source != first.Request(p).Labels["oscar_test_event_id"] || !h.First.Equal(first.Request(p).StartsAt) {
			return result("FAIL", "History source or original timestamp changed")
		}
		if first.Clear {
			if !s.SchemaClearSegments {
				return result("INCONCLUSIVE", "distinct clear schema unavailable")
			}
			expectedUp := ""
			if last.Uptime != nil {
				expectedUp = strconv.FormatInt(*last.Uptime, 10)
			}
			if !h.Clear || h.Status != "resolved" || h.DistinctCount != len(indices) || !h.Last.Equal(last.Request(p).StartsAt) || h.Uptime != expectedUp {
				return result("FAIL", "clear segment clocks, state or distinct count differ")
			}
		} else {
			expectedUp := ""
			if last.Uptime != nil {
				expectedUp = strconv.FormatInt(*last.Uptime, 10)
			}
			if h.Uptime != expectedUp {
				return result("FAIL", "problem device clock differs from offered evidence")
			}
			reason := resolved[group]
			if h.Clear || (reason == "" && h.Status != "firing") || (reason != "" && (h.Status != "resolved" || h.ResolutionSource != reason)) {
				return result("FAIL", "problem lifecycle or resolution authority differs")
			}
		}
	}
	return result("PASS", "observed fresh pairs preserve expected clear segments and problem lifecycles")
}
