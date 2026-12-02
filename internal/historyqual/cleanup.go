package historyqual

import (
	"sort"
)

type CleanupReport struct {
	Status                string   `json:"status"`
	OutstandingHistoryIDs []string `json:"outstandingHistoryIds"`
	MissingHistoryIDs     []string `json:"missingHistoryIds"`
	UnprovedEvents        []string `json:"unprovedEvents"`
}

// AssessCleanup never treats deletion, input acknowledgement or elapsed source
// validity as proof of cleanup. The report retains unresolved ownership exactly.
func AssessCleanup(p Plan, offers []Entry, snapshots []Snapshot) CleanupReport {
	result := CleanupReport{Status: "UNKNOWN", OutstandingHistoryIDs: []string{}, MissingHistoryIDs: []string{}, UnprovedEvents: []string{}}
	if len(offers) == 0 {
		result.Status = "NOT_REQUIRED"
		return result
	}
	if p.Validate() != nil || len(snapshots) == 0 {
		for _, offer := range offers {
			result.UnprovedEvents = append(result.UnprovedEvents, offer.EventID)
		}
		return result
	}
	sources := map[string]bool{}
	for _, offer := range offers {
		if offer.Request == nil {
			return result
		}
		sources[offer.Request.Labels["oscar_test_event_id"]] = true
	}
	knownIDs := map[string]bool{}
	knownReceipts := map[string]bool{}
	for _, s := range snapshots {
		if s.RunID != p.RunID || s.Target != p.Target || s.Truncated {
			return result
		}
		for _, h := range s.Histories {
			if sources[h.Source] {
				knownIDs[h.ID] = true
			}
		}
		for _, r := range s.Receipts {
			if sources[r.Source] {
				knownReceipts[r.ID] = true
			}
			if sources[r.Source] && r.HistoryID != "" {
				knownIDs[r.HistoryID] = true
			}
		}
	}
	latest := snapshots[len(snapshots)-1]
	rows := map[string]History{}
	for _, h := range latest.Histories {
		if sources[h.Source] {
			rows[h.ID] = h
		}
	}
	for id := range knownIDs {
		h, ok := rows[id]
		if !ok {
			result.MissingHistoryIDs = append(result.MissingHistoryIDs, id)
		} else if h.Status != "resolved" {
			result.OutstandingHistoryIDs = append(result.OutstandingHistoryIDs, id)
		}
	}
	pending := false
	latestReceipts := map[string]bool{}
	for _, r := range latest.Receipts {
		latestReceipts[r.ID] = true
		if sources[r.Source] && r.State != "complete" {
			pending = true
		}
	}
	for id := range knownReceipts {
		if !latestReceipts[id] {
			pending = true
		}
	}
	for _, offer := range offers {
		request := offer.Request
		source := request.Labels["oscar_test_event_id"]
		firing := map[EpisodeRef]Receipt{}
		for _, snapshot := range snapshots {
			for _, r := range snapshot.Receipts {
				if p.Format == GuardFormat {
					if r.Proof == nil {
						continue
					}
					matches := true
					for k, v := range request.Labels {
						if r.Proof.Labels[k] != v {
							matches = false
						}
					}
					if !matches {
						continue
					}
				}
				if r.Source == source && r.NativeStart.Equal(request.StartsAt) && r.NativeState == "firing" && r.State == "complete" && r.EpisodeRef.valid() && r.LifecycleSeq > 0 {
					prior, ok := firing[r.EpisodeRef]
					if !ok || r.LifecycleSeq > prior.LifecycleSeq {
						firing[r.EpisodeRef] = r
					}
				}
			}
		}
		terminal := len(firing) > 0 && !pending
		for ref, f := range firing {
			found := false
			for _, r := range latest.Receipts {
				if r.Source == source && r.NativeStart.Equal(f.NativeStart) && r.NativeFingerprint == f.NativeFingerprint && r.EpisodeRef == ref && r.NativeState == "resolved" && r.State == "complete" && r.LifecycleSeq > f.LifecycleSeq && r.ID != f.ID && r.CallbackID != f.CallbackID && !r.ReceivedAt.IsZero() && !r.ReceivedAt.Before(offer.At) {
					found = true
				}
			}
			terminal = terminal && found
		}
		if !terminal {
			result.UnprovedEvents = append(result.UnprovedEvents, offer.EventID)
		}
	}
	sort.Strings(result.OutstandingHistoryIDs)
	sort.Strings(result.MissingHistoryIDs)
	sort.Strings(result.UnprovedEvents)
	if len(result.OutstandingHistoryIDs) > 0 {
		result.Status = "DIRTY"
	} else if len(result.MissingHistoryIDs) == 0 && len(result.UnprovedEvents) == 0 {
		result.Status = "CLEAN"
	}
	return result
}
