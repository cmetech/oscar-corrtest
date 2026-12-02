package historyqual

import (
	"encoding/json"
	"fmt"
	"reflect"
	"sort"
	"time"
)

func fanInFiring(p Plan, e Event, receipts []Receipt) (*Receipt, error) {
	q := e.Request(p)
	var found *Receipt
	for i := range receipts {
		r := &receipts[i]
		if r.Source != q.Labels["oscar_test_event_id"] || !r.NativeStart.Equal(q.StartsAt) || r.NativeState != "firing" || r.Proof == nil || r.Proof.Labels["severity"] != e.Severity {
			continue
		}
		if r.State != "complete" || r.HistoryID == "" || (r.Disposition != "created" && r.Disposition != "updated") {
			continue
		}
		if r.CreatedAt.IsZero() || r.AdmittedAt.Before(r.CreatedAt) || r.ObservedAt.Before(r.AdmittedAt) {
			return nil, fmt.Errorf("invalid firing admission clocks")
		}
		expected, owned, err := attributeReceipt(p, *r.Proof, r.ObservedAt)
		if err != nil || !owned || !reflect.DeepEqual(expected, *r) {
			return nil, fmt.Errorf("invalid fan-in firing proof")
		}
		if found != nil && (found.NativeFingerprint != r.NativeFingerprint || found.HistoryID != r.HistoryID || found.EpisodeRef != r.EpisodeRef) {
			return nil, fmt.Errorf("ambiguous fan-in source")
		}
		if found == nil || r.LifecycleSeq > found.LifecycleSeq {
			found = r
		}
	}
	if found == nil {
		return nil, fmt.Errorf("missing completed firing source %s", e.ID)
	}
	return found, nil
}
func fanInTerminal(p Plan, f Receipt, receipts []Receipt, deadline time.Time) bool {
	for _, r := range receipts {
		if r.Proof != nil && r.State == "complete" && r.NativeState == "resolved" && r.Source == f.Source && r.NativeFingerprint == f.NativeFingerprint && r.NativeStart.Equal(f.NativeStart) && r.EpisodeRef == f.EpisodeRef && r.LifecycleSeq > f.LifecycleSeq && r.ID != f.ID && r.CallbackID != f.CallbackID && !r.ObservedAt.Before(f.ObservedAt) && (deadline.IsZero() || r.ObservedAt.Before(deadline)) {
			expected, owned, err := attributeReceipt(p, *r.Proof, r.ObservedAt)
			var firingPolicy, terminalPolicy fanInPolicy
			if f.Proof == nil || f.Proof.FanIn == nil || r.Proof.FanIn == nil {
				continue
			}
			if json.Unmarshal(f.Proof.FanIn.Decision, &firingPolicy) != nil || json.Unmarshal(r.Proof.FanIn.Decision, &terminalPolicy) != nil || !reflect.DeepEqual(firingPolicy, terminalPolicy) {
				continue
			}
			if err == nil && owned && reflect.DeepEqual(expected, r) && !r.AdmittedAt.IsZero() && !r.ObservedAt.Before(r.AdmittedAt) {
				return true
			}
		}
	}
	return false
}

// ProveFanInRound requires all preceding real sources, the common pinned History
// and terminal native predecessors before the next burst can be offered.
func ProveFanInRound(p Plan, s Snapshot, round int) error {
	if p.Validate() != nil || p.Format != FanInFormat || round < 0 || round > p.Repeats+1 || s.RunID != p.RunID || s.Target != p.Target || s.Truncated {
		return fmt.Errorf("invalid fan-in round context")
	}
	rows := map[string]History{}
	bySource := map[string]string{}
	for _, h := range s.Histories {
		if old := bySource[h.Source]; old != "" && old != h.ID {
			return fmt.Errorf("fan-in split History")
		}
		bySource[h.Source] = h.ID
		rows[h.ID] = h
	}
	pins := map[string]string{}
	fps := map[string]string{}
	variants := map[string]map[string]string{}
	var policy []byte
	known := map[string]bool{}
	for _, e := range p.Events {
		if fanInEventRound(p, e) > round {
			continue
		}
		f, err := fanInFiring(p, e, s.Receipts)
		if err != nil {
			return err
		}
		h, ok := rows[f.HistoryID]
		if !ok || h.Status != "firing" || h.Source != f.Source || h.Fingerprint != f.Proof.FanIn.CommandFingerprint {
			return fmt.Errorf("fan-in target is not the exact open History")
		}
		if old := pins[e.Case]; old != "" && old != f.HistoryID {
			return fmt.Errorf("fan-in History changed")
		}
		pins[e.Case] = f.HistoryID
		if old := fps[f.HistoryID]; old != "" && old != e.Case {
			return fmt.Errorf("independent keys collapsed")
		}
		fps[f.HistoryID] = e.Case
		var decision fanInPolicy
		_ = json.Unmarshal(f.Proof.FanIn.Decision, &decision)
		decision.Fingerprint = ""
		identity, _ := json.Marshal(decision)
		if policy != nil && string(policy) != string(identity) {
			return fmt.Errorf("fingerprint policy changed")
		}
		policy = identity
		if variants[e.Case] == nil {
			variants[e.Case] = map[string]string{}
		}
		if old := variants[e.Case][e.Severity]; old != "" && old != f.NativeFingerprint {
			return fmt.Errorf("native variant fingerprint changed")
		}
		for severity, fp := range variants[e.Case] {
			if severity != e.Severity && fp == f.NativeFingerprint {
				return fmt.Errorf("native severity variants collapsed")
			}
		}
		variants[e.Case][e.Severity] = f.NativeFingerprint
		pair := false
		for _, v := range s.Pairs {
			if v.HistoryID == f.HistoryID && v.Fingerprint == f.NativeFingerprint && v.Start.Equal(f.NativeStart) {
				pair = true
			}
		}
		if !pair {
			return fmt.Errorf("missing recorded native pair on hot History")
		}
		known[f.Source+"|"+f.NativeFingerprint+"|"+f.NativeStart.UTC().Format(time.RFC3339Nano)] = true
		deadline := p.Start.Add(time.Duration(e.Send+15) * time.Second)
		if !fanInTerminal(p, *f, s.Receipts, deadline) {
			return fmt.Errorf("native variant predecessor unproved before next round")
		}
	}
	for _, r := range s.Receipts {
		if !known[r.Source+"|"+r.NativeFingerprint+"|"+r.NativeStart.UTC().Format(time.RFC3339Nano)] || r.State != "complete" {
			return fmt.Errorf("unexpected or incomplete fan-in native source")
		}
	}
	return nil
}

type FanInWindow struct {
	RepeatedPairFiringReceipts  int                `json:"repeatedPairFiringReceipts"`
	RepeatedPairFiringPerSecond float64            `json:"repeatedPairFiringPerSecond"`
	PerHistoryPerSecond         map[string]float64 `json:"perHistoryPerSecond"`
	Start                       time.Time          `json:"start"`
	End                         time.Time          `json:"end"`
	Seconds                     float64            `json:"seconds"`
	FiringWrites                int                `json:"firingWrites"`
	GuardedReceipts             int                `json:"guardedReceipts"`
	PerHistory                  map[string]int     `json:"perHistory"`
	FiringPerSecond             float64            `json:"firingPerSecond"`
}
type FanInMeasurement struct {
	LateFiringWrites           int           `json:"lateFiringWrites"`
	Start                      time.Time     `json:"start"`
	End                        time.Time     `json:"end"`
	LastOffer                  time.Time     `json:"lastOffer"`
	LastExpiry                 time.Time     `json:"lastExpiry"`
	Windows                    []FanInWindow `json:"windows"`
	SustainedVerdict           string        `json:"sustainedVerdict"`
	PendingSameRow             bool          `json:"pendingSameRow"`
	DatabaseTransactionOverlap string        `json:"databaseTransactionOverlap"`
}

// MeasureFanIn uses fixed 120-second windows, never first/last fast commit times.
// A trailing partial window is reported but cannot certify sustained throughput.
func MeasureFanIn(p Plan, s Snapshot) FanInMeasurement {
	start := fanInMeasuredStart(p)
	end := start.Add(time.Duration(p.Repeats*15) * time.Second)
	m := FanInMeasurement{Start: start, End: end, LastOffer: end.Add(-15 * time.Second), LastExpiry: end.Add(-5 * time.Second), Windows: []FanInWindow{}, SustainedVerdict: "INCONCLUSIVE", DatabaseTransactionOverlap: "UNKNOWN"}
	if p.Validate() != nil || p.Format != FanInFormat {
		return m
	}
	ordered := append([]Receipt{}, s.Receipts...)
	sort.Slice(ordered, func(i, j int) bool {
		if ordered[i].AdmittedAt.Equal(ordered[j].AdmittedAt) {
			return ordered[i].ID < ordered[j].ID
		}
		return ordered[i].AdmittedAt.Before(ordered[j].AdmittedAt)
	})
	seenPairs := map[string]bool{}
	seen := map[string]bool{}
	seenCallbacks := map[string]bool{}
	for at := start; at.Before(end); at = at.Add(120 * time.Second) {
		until := at.Add(120 * time.Second)
		if until.After(end) {
			until = end
		}
		w := FanInWindow{Start: at, End: until, Seconds: until.Sub(at).Seconds(), PerHistory: map[string]int{}, PerHistoryPerSecond: map[string]float64{}}
		for _, r := range ordered {
			if seen[r.ID] || seenCallbacks[r.CallbackID] || r.State != "complete" || r.NativeStart.Before(start) || !r.NativeStart.Before(end) || r.NativeStart.Before(at) || !r.NativeStart.Before(until) || r.AdmittedAt.Before(at) || !r.AdmittedAt.Before(until) {
				continue
			}
			seen[r.ID] = true
			seenCallbacks[r.CallbackID] = true
			if r.NativeState == "firing" && r.HistoryID != "" && (r.Disposition == "created" || r.Disposition == "updated") {
				pair := r.Source + "|" + r.NativeFingerprint + "|" + r.NativeStart.UTC().Format(time.RFC3339Nano)
				if seenPairs[pair] {
					w.RepeatedPairFiringReceipts++
				} else {
					w.FiringWrites++
					w.PerHistory[r.HistoryID]++
					seenPairs[pair] = true
				}
			} else if r.NativeState == "resolved" && r.Disposition == "guarded" {
				w.GuardedReceipts++
			}
		}
		for id, n := range w.PerHistory {
			w.PerHistoryPerSecond[id] = float64(n) / w.Seconds
		}
		w.FiringPerSecond = float64(w.FiringWrites) / w.Seconds
		w.RepeatedPairFiringPerSecond = float64(w.RepeatedPairFiringReceipts) / w.Seconds
		m.Windows = append(m.Windows, w)
	}
	lateSeen := map[string]bool{}
	for _, r := range s.Receipts {
		if r.State != "complete" || r.NativeState != "firing" || r.HistoryID == "" || r.NativeStart.Before(start) || !r.NativeStart.Before(end) || lateSeen[r.ID] {
			continue
		}
		lateSeen[r.ID] = true
		window := int(r.NativeStart.Sub(start) / (120 * time.Second))
		until := start.Add(time.Duration(window+1) * 120 * time.Second)
		if until.After(end) {
			until = end
		}
		if !r.AdmittedAt.Before(until) {
			m.LateFiringWrites++
		}
	}
	for _, a := range s.Receipts {
		if a.NativeState != "firing" || a.HistoryID == "" || a.NativeStart.Before(start) {
			continue
		}
		for _, b := range s.Receipts {
			if a.ID != b.ID && a.CallbackID != b.CallbackID && b.NativeState == "firing" && a.HistoryID == b.HistoryID && a.NativeStart.Equal(b.NativeStart) && !b.ReceivedAt.Before(a.ReceivedAt) && b.ReceivedAt.Before(a.AdmittedAt) {
				m.PendingSameRow = true
			}
		}
	}

	completeWindows := 0
	sustained := true
	for _, w := range m.Windows {
		if w.Seconds != 120 {
			continue
		}
		completeWindows++
		if s.CollectedAt.Before(w.End) || len(w.PerHistory) != p.FanInKeys {
			sustained = false
		}
		for _, n := range w.PerHistory {
			if n < 32 {
				sustained = false
			}
		}
	}
	if completeWindows > 0 && sustained {
		m.SustainedVerdict = "PASS"
	}
	return m
}
