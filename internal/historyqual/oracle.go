package historyqual

import (
	"strconv"
	"time"
)

// Snapshot contains only facts attributed by the collector to this run.
type Snapshot struct {
	Database            DatabaseInfo `json:"database"`
	CollectedAt         time.Time    `json:"collectedAt"`
	RunID               string       `json:"runId"`
	Target              string       `json:"target"`
	SchemaClearSegments bool         `json:"schemaClearSegments"`
	Truncated           bool         `json:"truncated"`
	Receipts            []Receipt    `json:"receipts"`
	Histories           []History    `json:"histories"`
	Pairs               []Pair       `json:"pairs"`
}
type GuardHistoryState struct {
	ResolvedAt      time.Time `json:"resolvedAt"`
	OccurrenceCount int64     `json:"occurrenceCount"`
	Severity        string    `json:"severity"`
}
type History struct {
	GuardState             *GuardHistoryState `json:"guardState,omitempty"`
	IdentityLabels         string             `json:"identityLabels,omitempty"`
	NotifierID             string             `json:"notifierId,omitempty"`
	ClearEvidenceCreatedAt time.Time          `json:"clearEvidenceCreatedAt"`
	ResolutionSource       string             `json:"resolutionSource"`
	ID                     string             `json:"id"`
	Source                 string             `json:"source"`
	Fingerprint            string             `json:"fingerprint"`
	Status                 string             `json:"status"`
	Clear                  bool               `json:"clear"`
	DistinctCount          int                `json:"distinctCount"`
	First                  time.Time          `json:"first"`
	Last                   time.Time          `json:"last"`
	Uptime                 string             `json:"uptime"`
}
type Pair struct {
	HistoryID   string    `json:"historyId"`
	Fingerprint string    `json:"fingerprint"`
	Start       time.Time `json:"start"`
}
type Assessment struct {
	Case    string `json:"case"`
	Verdict string `json:"verdict"`
	Reason  string `json:"reason"`
}

// AssessCase never treats offered input as proof of a committed History write.
func AssessCase(p Plan, name string, s Snapshot) Assessment {
	result := func(v, why string) Assessment { return Assessment{name, v, why} }
	if p.Validate() != nil || s.RunID != p.RunID || s.Target != p.Target || s.Truncated {
		return result("INCONCLUSIVE", "invalid, mismatched or truncated evidence")
	}
	switch name {
	case "equal-clock":
		return assessSegments(p, name, s, []int{0, 0}, nil)
	case "reboot":
		return assessSegments(p, name, s, []int{0, 1, 2, 3}, map[int]string{2: "trap_correlation_late"})
	case "interrupted":
		return assessSegments(p, name, s, []int{0, 1, 2}, map[int]string{1: "trap_correlation_late"})
	case "older-clear":
		return assessSegments(p, name, s, []int{0, 1}, nil)
	case "unknown-clock":
		return assessSegments(p, name, s, []int{0, 0, 1}, nil)
	}
	if name == "delayed" {
		return assessSegments(p, name, s, []int{0, 1, 2}, map[int]string{1: "trap_correlation_late"})
	}
	guarded := name == "guarded-trap" || name == "guarded-manual"
	if name != "compatible" && !guarded {
		return result("INCONCLUSIVE", "case oracle unavailable")
	}
	var events []Event
	for _, e := range p.Events {
		if e.Case == name {
			events = append(events, e)
		}
	}
	if len(events) == 0 {
		return result("INCONCLUSIVE", "case not scheduled")
	}
	source := events[0].Request(p).Labels["oscar_test_event_id"]
	seenReceipts := map[string]bool{}
	for _, r := range s.Receipts {
		if r.ID == "" || seenReceipts[r.ID] {
			return result("INCONCLUSIVE", "missing or duplicate receipt identity")
		}
		seenReceipts[r.ID] = true
	}
	var fp string
	historyIDs := map[string]bool{}
	for _, e := range events {
		request := e.Request(p)
		found := false
		for _, r := range s.Receipts {
			if r.Source != source || r.NativeState != "firing" || !r.NativeStart.Equal(request.StartsAt) || r.State != "complete" || r.CallbackID == "" || r.NativeFingerprint == "" || r.HistoryID == "" {
				continue
			}
			if r.Disposition != "created" && r.Disposition != "updated" {
				continue
			}
			if fp != "" && fp != r.NativeFingerprint {
				return result("FAIL", "stable source changed native fingerprint")
			}
			fp = r.NativeFingerprint
			historyIDs[r.HistoryID] = true
			for _, pair := range s.Pairs {
				if pair.HistoryID == r.HistoryID && pair.Fingerprint == r.NativeFingerprint && pair.Start.Equal(r.NativeStart) {
					found = true
				}
			}
		}
		if !found {
			return result("INCONCLUSIVE", "missing committed fresh pair or History linkage")
		}
	}
	var histories []History
	for _, h := range s.Histories {
		if h.Source == source {
			histories = append(histories, h)
		}
	}
	if len(histories) > 1 {
		return result("FAIL", "source created multiple History rows")
	}
	if len(histories) != 1 {
		return result("INCONCLUSIVE", "missing History row")
	}
	expectedStarts := map[int64]bool{}
	for _, e := range events {
		expectedStarts[e.Request(p).StartsAt.UnixNano()] = true
	}
	for _, r := range s.Receipts {
		if r.Source == source && r.State == "complete" && r.NativeState == "firing" && r.HistoryID != "" && (!expectedStarts[r.NativeStart.UnixNano()] || r.NativeFingerprint != fp) {
			return result("FAIL", "unexpected committed native pair")
		}
	}
	h := histories[0]
	storedPairs := map[int64]bool{}
	for _, pair := range s.Pairs {
		if pair.HistoryID == h.ID {
			if pair.Fingerprint != fp || !expectedStarts[pair.Start.UnixNano()] || storedPairs[pair.Start.UnixNano()] {
				return result("FAIL", "unexpected or duplicate stored native pair")
			}
			storedPairs[pair.Start.UnixNano()] = true
		}
	}
	if len(storedPairs) != len(expectedStarts) {
		return result("INCONCLUSIVE", "stored native pair set incomplete")
	}

	if len(historyIDs) != 1 || !historyIDs[h.ID] {
		return result("INCONCLUSIVE", "receipt targets differ from observed History segment")
	}
	if guarded {
		for start := range expectedStarts {
			found := false
			for _, r := range s.Receipts {
				if r.Source == source && r.NativeStart.UnixNano() == start && r.NativeFingerprint == fp && r.NativeState == "resolved" && r.State == "complete" && r.CallbackID != "" && r.Disposition == "guarded" && r.HistoryID == "" {
					found = true
				}
			}
			if !found {
				return result("INCONCLUSIVE", "missing completed guarded NULL-History timeout")
			}
		}
		if h.Clear || h.Status != "firing" {
			return result("FAIL", "guarded timeout changed open History state")
		}
		return result("PASS", "fresh pairs timed out with guarded NULL-History outcomes and one open History row")
	}
	if !s.SchemaClearSegments {
		return result("INCONCLUSIVE", "missing distinct-count schema")
	}
	latest := events[len(events)-1]
	if latest.Uptime == nil || h.Uptime != strconv.FormatInt(*latest.Uptime, 10) {
		return result("FAIL", "latest clear device clock differs")
	}
	if !h.Clear || h.Status != "resolved" || h.DistinctCount != len(events) || !h.First.Equal(events[0].Request(p).StartsAt) || !h.Last.Equal(events[len(events)-1].Request(p).StartsAt) {
		return result("FAIL", "clear segment state, count or evidence bounds differ")
	}
	return result("PASS", "fresh committed pairs share one resolved clear segment")
}
