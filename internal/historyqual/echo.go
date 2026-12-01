package historyqual

import "time"

func AssessEcho(p Plan, name string, before, after Snapshot) Assessment {
	result := func(v, why string) Assessment { return Assessment{name, v, why} }
	if p.Validate() != nil || before.RunID != p.RunID || after.RunID != p.RunID || before.Target != p.Target || after.Target != p.Target || before.Truncated || after.Truncated || !before.SchemaClearSegments || !after.SchemaClearSegments {
		return result("INCONCLUSIVE", "invalid echo checkpoint context")
	}
	disposition := "receipt_echo_guarded"
	wantRows := 1
	if name == "stale-echo" {
		disposition = "stale_echo_guarded"
		wantRows = 2
	} else if name != "receipt-echo" {
		return result("INCONCLUSIVE", "unknown echo case")
	}
	events := []Event{}
	sources := map[string]bool{}
	for _, e := range p.Events {
		if e.Case == name {
			events = append(events, e)
			sources[e.Request(p).Labels["oscar_test_event_id"]] = true
		}
	}
	if len(events) < 2 {
		return result("INCONCLUSIVE", "echo schedule missing")
	}
	prior := map[string]History{}
	later := map[string]History{}
	for _, h := range before.Histories {
		if sources[h.Source] {
			if _, ok := prior[h.ID]; ok {
				return result("INCONCLUSIVE", "duplicate checkpoint History")
			}
			prior[h.ID] = h
		}
	}
	for _, h := range after.Histories {
		if sources[h.Source] {
			if _, ok := later[h.ID]; ok {
				return result("INCONCLUSIVE", "duplicate final History")
			}
			later[h.ID] = h
		}
	}
	if len(prior) != wantRows {
		return result("INCONCLUSIVE", "echo checkpoint lacks resolved source rows")
	}
	if len(later) != len(prior) {
		return result("FAIL", "echo changed History row cardinality")
	}
	var original Receipt
	for _, e := range events[:len(events)-1] {
		req := e.Request(p)
		found := false
		for _, r := range before.Receipts {
			if r.Source == req.Labels["oscar_test_event_id"] && r.NativeStart.Equal(req.StartsAt) && r.NativeState == "firing" && r.State == "complete" && r.ID != "" && r.CallbackID != "" && r.NativeFingerprint != "" && (r.Disposition == "created" || r.Disposition == "updated") {
				h, ok := prior[r.HistoryID]
				if !ok || h.Status != "resolved" || h.Clear != e.Clear || (!e.Clear && h.ResolutionSource != "trap_correlation_late") {
					continue
				}
				for _, pair := range before.Pairs {
					if pair.HistoryID == h.ID && pair.Fingerprint == r.NativeFingerprint && pair.Start.Equal(r.NativeStart) {
						found = true
					}
				}
				if e.ID == events[0].ID {
					original = r
				}
			}
		}
		if !found {
			return result("INCONCLUSIVE", "echo checkpoint lacks committed source pair and clear")
		}
	}
	reached := false
	priorReceipts := map[string]bool{}
	for _, r := range before.Receipts {
		priorReceipts[r.ID] = true
	}
	for _, r := range after.Receipts {
		if !priorReceipts[r.ID] && r.ID != "" && r.CallbackID != "" && r.CallbackID != original.CallbackID && r.Source == original.Source && r.NativeFingerprint == original.NativeFingerprint && r.NativeStart.Equal(original.NativeStart) && r.NativeState == "firing" && r.State == "complete" && r.Disposition == disposition && r.HistoryID == "" {
			reached = true
		}
	}
	if !reached {
		return result("INCONCLUSIVE", "intended completed NULL-History echo disposition was not observed")
	}
	for id, h := range prior {
		current, ok := later[id]
		if !ok || !sameHistory(h, current) {
			return result("FAIL", "echo modified the resolved History checkpoint")
		}
	}
	return result("PASS", "actual echo disposition preserved resolved History checkpoint")
}

func sameHistory(a, b History) bool {
	if !a.First.Equal(b.First) || !a.Last.Equal(b.Last) || !a.ClearEvidenceCreatedAt.Equal(b.ClearEvidenceCreatedAt) {
		return false
	}
	a.First = time.Time{}
	b.First = time.Time{}
	a.Last = time.Time{}
	b.Last = time.Time{}
	a.ClearEvidenceCreatedAt = time.Time{}
	b.ClearEvidenceCreatedAt = time.Time{}
	return a == b
}
