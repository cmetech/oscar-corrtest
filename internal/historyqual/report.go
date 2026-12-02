package historyqual

import (
	"fmt"
	"reflect"
	"sort"
	"time"
)

type Report struct {
	Fixture                           *FixtureAssessment  `json:"fixture,omitempty"`
	FanIn                             *FanInMeasurement   `json:"fanIn,omitempty"`
	DatabaseMeasurement               DatabaseMeasurement `json:"databaseMeasurement"`
	ObservedCompleteReceiptsPerSecond *float64            `json:"observedCompleteReceiptsPerSecond"`
	ReceiptObservationSeconds         float64             `json:"receiptObservationSeconds"`
	EventParts                        []string            `json:"eventParts"`
	Format                            string              `json:"format"`
	RunID                             string              `json:"runId"`
	Target                            string              `json:"target"`
	EvidenceValid                     bool                `json:"evidenceValid"`
	Verdict                           string              `json:"verdict"`
	CapacityVerdict                   string              `json:"capacityVerdict"`
	Smoke                             Assessment          `json:"smoke"`
	Cases                             []Assessment        `json:"cases"`
	Cleanup                           CleanupReport       `json:"cleanup"`
	Offered                           int                 `json:"offered"`
	Accepted                          int                 `json:"accepted"`
	NativePairs                       int                 `json:"nativePairs"`
	CompleteReceipts                  int                 `json:"completeReceipts"`
	Dispositions                      map[string]int      `json:"dispositions"`
	HistoryRows                       int                 `json:"historyRows"`
	MaxObservedCompletionSeconds      float64             `json:"maxObservedCompletionSeconds"`
	MaxReceiptAdmissionSeconds        float64             `json:"maxReceiptAdmissionSeconds"`
	Gaps                              []string            `json:"gaps"`
	Error                             string              `json:"error,omitempty"`
}

func validateSnapshot(p Plan, s Snapshot) error {
	if p.Validate() != nil || s.RunID != p.RunID || s.Target != p.Target || s.Truncated || s.CollectedAt.IsZero() || s.SchemaClearSegments != s.Database.ClearSchema || !SameDatabaseBoot(s.Database, s.Database) {
		return fmt.Errorf("snapshot context or completeness invalid")
	}
	sources := map[string]bool{}
	for _, e := range p.Events {
		sources[e.Request(p).Labels["oscar_test_event_id"]] = true
	}
	receipts := map[string]bool{}
	for _, r := range s.Receipts {
		if r.Proof == nil || r.ObservedAt.After(s.CollectedAt) || receipts[r.ID] {
			return fmt.Errorf("missing or duplicated retained receipt proof")
		}
		receipts[r.ID] = true
		expected, owned, err := attributeReceipt(p, *r.Proof, r.ObservedAt)
		if err != nil || !owned || !reflect.DeepEqual(expected, r) {
			return fmt.Errorf("retained receipt attribution differs")
		}
	}
	histories := map[string]bool{}
	for _, h := range s.Histories {
		if !sources[h.Source] || h.ID == "" || histories[h.ID] || h.Fingerprint == "" || (h.Status != "firing" && h.Status != "resolved") {
			return fmt.Errorf("History scope invalid")
		}
		if p.Format == GuardFormat && (h.GuardState == nil || h.GuardState.OccurrenceCount < 1 || h.GuardState.Severity == "" || (h.Status == "resolved") == h.GuardState.ResolvedAt.IsZero()) {
			return fmt.Errorf("guard History state missing or inconsistent")
		}
		histories[h.ID] = true
	}
	for _, pair := range s.Pairs {
		if !histories[pair.HistoryID] || pair.Fingerprint == "" || pair.Start.IsZero() {
			return fmt.Errorf("History pair scope invalid")
		}
	}
	return nil
}

// EvaluateLedger re-derives findings from retained facts. It never upgrades
// missing transport, callback, schema, checkpoint or cleanup evidence to PASS.
func EvaluateLedger(p Plan, entries []Entry, readErr error) Report {
	if p.Format == FanInFormat {
		return evaluateFanInLedger(p, entries, readErr)
	}
	report := Report{Format: Format, RunID: p.RunID, Target: p.Target, Verdict: "INCONCLUSIVE", CapacityVerdict: "INCONCLUSIVE", Smoke: Assessment{"smoke", "INCONCLUSIVE", "native smoke unproved"}, Cases: []Assessment{}, Cleanup: CleanupReport{Status: "UNKNOWN"}, Dispositions: map[string]int{}, Gaps: []string{
		"Capacity is not certified: compare external lock/deadlock, queue/drop and authenticated UI measurements with the ownership-fixed baseline.",
		"Observed completion latency is a polling upper bound, not database commit or lock-hold time.",
		"Authorized native auto-resolution and exact receipt-ID replay remain separate OSC-416 database-test coverage; this lane does not exercise them live.",
		"Automatic public clear is deferred. External operator cleanup and read-only recollection are required; input acknowledgement or row deletion cannot establish CLEAN.",
	}}
	if p.Format == GuardFormat {
		report.Format = GuardFormat
	}
	guardChanged := map[string]bool{}
	guardPhases := map[string]GuardOffer{}
	guardBefore := map[string]Snapshot{}
	names := []string{}
	seenNames := map[string]bool{}
	for _, e := range p.Events {
		if !seenNames[e.Case] {
			names = append(names, e.Case)
			seenNames[e.Case] = true
			report.Cases = append(report.Cases, Assessment{e.Case, "INCONCLUSIVE", "case source coverage missing"})
		}
	}
	invalid := func(why string) Report {
		report.Error = why
		report.EvidenceValid = false
		report.Verdict = "INCONCLUSIVE"
		report.Cleanup.Status = "UNKNOWN"
		return report
	}
	if p.Validate() != nil || len(entries) == 0 {
		return invalid("invalid plan or missing ledger")
	}
	expected := map[string]Event{}
	for _, e := range p.Events {
		expected[e.ID] = e
	}
	lateGuardOffers := map[string]bool{}
	offers := map[string]Entry{}
	results := map[string]Entry{}
	offerList := []Entry{}
	snapshots := []Snapshot{}
	beforeEcho := map[string]Snapshot{}
	var qualification Snapshot
	var baseline *DatabaseInfo
	cleanupAccepted, finished, runComplete := false, false, false
	endpoint := ""
	awaiting := ""
	for i, entry := range entries {
		if entry.Sequence != i+1 || entry.At.IsZero() || (i > 0 && entry.At.Before(entries[i-1].At)) {
			return invalid("ledger order invalid")
		}
		switch entry.Kind {
		case "start":
			if i != 0 || entry.PlanDigest != planDigest(p) {
				return invalid("ledger plan binding invalid")
			}
		case "cleanup-responsibility":
			if finished || len(offers) > 0 || entry.Outcome != "external" || cleanupAccepted {
				return invalid("cleanup responsibility invalid")
			}
			cleanupAccepted = true
		case "database-preflight":
			if baseline != nil || len(offers) > 0 || finished || entry.Database == nil || !SameDatabaseBoot(*entry.Database, *entry.Database) {
				return invalid("database preflight binding invalid")
			}
			copy := *entry.Database
			baseline = &copy

		case "guard-ready":
			event, ok := expected[entry.EventID]
			if p.Format != GuardFormat || !ok || finished || awaiting != "" || entry.GuardOffer == nil || len(snapshots) == 0 || len(offers) >= len(p.Events) || p.Events[len(offers)].ID != entry.EventID {
				return invalid("guard phase correspondence invalid")
			}
			if _, duplicate := guardPhases[entry.EventID]; duplicate {
				return invalid("guard phase replay")
			}
			prior := snapshots[len(snapshots)-1]
			phase, err := PrepareGuardOffer(p, event, prior.CollectedAt)
			if err != nil || !reflect.DeepEqual(phase, *entry.GuardOffer) || entry.At.Before(prior.CollectedAt) || !entry.At.Before(phase.OfferAt) || AssessGuardCheckpoint(p, event.ID, prior).Verdict != "PASS" {
				return invalid("guard prerequisite proof invalid")
			}
			guardPhases[event.ID] = phase
			guardBefore[event.Case] = prior
		case "offer":
			event, ok := expected[entry.EventID]
			request := event.Request(p)
			if p.Format == GuardFormat {
				phase, found := guardPhases[event.ID]
				if !found {
					return invalid("guard offer lacks prerequisite")
				}
				var err error
				request, err = GuardRequest(p, event, phase)
				if err != nil {
					return invalid("guard request invalid")
				}
				if len(snapshots) == 0 || AssessGuardCheckpoint(p, event.ID, snapshots[len(snapshots)-1]).Verdict != "PASS" {
					guardChanged[event.Case] = true
				}
			}
			if !ok || baseline == nil || !cleanupAccepted || finished || awaiting != "" || entry.Request == nil || !reflect.DeepEqual(*entry.Request, request) {
				return invalid("offer differs from generated plan or run state")
			}
			if _, duplicate := offers[entry.EventID]; duplicate {
				return invalid("offer replay detected")
			}
			u, err := checkedEndpoint(entry.Endpoint)
			if err != nil || !ordinaryProfilePath(u.Path) || (endpoint != "" && endpoint != entry.Endpoint) {
				return invalid("offer endpoint changed")
			}
			endpoint = entry.Endpoint
			if len(offers) >= len(p.Events) || p.Events[len(offers)].ID != entry.EventID {
				return invalid("offer schedule reordered")
			}
			deadline := p.Start.Add(time.Duration(event.Send) * time.Second)
			if p.Format == GuardFormat {
				deadline = guardPhases[event.ID].OfferAt
			}
			if entry.At.Before(deadline) || (p.Format != GuardFormat && entry.At.After(deadline.Add(2*time.Second))) {
				return invalid("offer pacing outside planned window")
			}
			if p.Format == GuardFormat && entry.At.After(deadline.Add(2*time.Second)) {
				lateGuardOffers[event.ID] = true
			}
			if event.Case == "receipt-echo" || event.Case == "stale-echo" {
				if len(snapshots) > 0 {
					beforeEcho[event.Case] = snapshots[len(snapshots)-1]
				}
			}
			offers[entry.EventID] = entry
			offerList = append(offerList, entry)
			awaiting = entry.EventID
		case "offer-result":
			if finished || awaiting != entry.EventID || (entry.Outcome != "accepted" && entry.Outcome != "unknown" && entry.Outcome != "not-sent") || (entry.Outcome == "accepted" && entry.StatusCode != 200) {
				return invalid("offer result correspondence invalid")
			}
			results[entry.EventID] = entry
			awaiting = ""
		case "observation", "cleanup-observation":
			if entry.Snapshot == nil || (entry.Kind == "observation" && finished) || (entry.Kind == "cleanup-observation" && !finished) || entry.Snapshot.CollectedAt.After(entry.At) {
				return invalid("snapshot phase or timestamp invalid")
			}
			snapshot := *entry.Snapshot
			if err := validateSnapshot(p, snapshot); err != nil {
				return invalid(err.Error())
			}
			if baseline == nil || !SameDatabaseBoot(*baseline, snapshot.Database) {
				return invalid("database boot provenance changed")
			}

			if p.Format == GuardFormat && !finished {
				for id := range guardPhases {
					if _, sent := offers[id]; sent {
						continue
					}
					event := expected[id]
					if !guardCheckpointUnchanged(p, event, guardBefore[event.Case], snapshot) || AssessGuardCheckpoint(p, event.ID, snapshot).Verdict != "PASS" {
						guardChanged[event.Case] = true
					}
				}
			}
			snapshots = append(snapshots, snapshot)
			if !finished {
				qualification = snapshot
			}
		case "run-finished":
			if finished || (entry.Outcome != "complete" && entry.Outcome != "inconclusive") {
				return invalid("run terminal record invalid")
			}
			finished = true
			runComplete = entry.Outcome == "complete"
		default:
			return invalid("unsupported ledger record")
		}
	}
	if readErr != nil {
		return invalid("interrupted or malformed ledger tail retained")
	}
	report.EvidenceValid = true
	report.Offered = len(offers)
	for _, result := range results {
		if result.Outcome == "accepted" {
			report.Accepted++
		}
	}
	activeOffers := []Entry{}
	for _, offer := range offerList {
		if result, ok := results[offer.EventID]; !ok || result.Outcome != "not-sent" {
			activeOffers = append(activeOffers, offer)
		}
	}
	report.Cleanup = AssessCleanup(p, activeOffers, snapshots)
	if !finished || awaiting != "" {
		report.Cleanup.Status = "UNKNOWN"
	}
	if qualification.RunID != "" {
		if err := ProveSmoke(p, qualification.Receipts); err == nil {
			_, terminal, _ := smokeMembers(p, qualification.Receipts)
			second, ok := offers[p.Events[1].ID]
			if ok && terminal.ObservedAt.Before(second.At) {
				report.Smoke = Assessment{"smoke", "PASS", "completed native predecessor and distinct next pair verified"}
			}
		}
		pairs := map[string]bool{}
		for _, r := range qualification.Receipts {
			if r.State == "complete" {
				report.CompleteReceipts++
				report.Dispositions[r.Disposition]++
				pairs[fmt.Sprintf("%s/%d", r.NativeFingerprint, r.NativeStart.UnixNano())] = true
				if !r.ReceivedAt.IsZero() {
					report.MaxObservedCompletionSeconds = max(report.MaxObservedCompletionSeconds, r.ObservedAt.Sub(r.ReceivedAt).Seconds())
				}
				if !r.CreatedAt.IsZero() && !r.AdmittedAt.IsZero() {
					report.MaxReceiptAdmissionSeconds = max(report.MaxReceiptAdmissionSeconds, r.AdmittedAt.Sub(r.CreatedAt).Seconds())
				}
			}
		}
		if baseline != nil {
			observations := []DatabaseInfo{}
			for _, snapshot := range snapshots {
				if !snapshot.CollectedAt.After(qualification.CollectedAt) {
					observations = append(observations, snapshot.Database)
				}
			}
			report.DatabaseMeasurement = MeasureDatabase(*baseline, observations)
			seconds := qualification.Database.ServerTime.Sub(baseline.ServerTime).Seconds()
			if seconds > 0 {
				rate := float64(report.CompleteReceipts) / seconds
				report.ObservedCompleteReceiptsPerSecond = &rate
				report.ReceiptObservationSeconds = seconds
			}
		}
		report.NativePairs = len(pairs)
		report.HistoryRows = len(qualification.Histories)
	}
	allPass := true
	anyFail := false
	for i, name := range names {
		complete := !guardChanged[name]
		for _, e := range p.Events {
			if e.Case == name {
				r, ok := results[e.ID]
				complete = complete && ok && r.Outcome == "accepted" && !lateGuardOffers[e.ID]
				if p.Format == GuardFormat {
					f, err := guardFiring(p, e, qualification)
					offer, found := offers[e.ID]
					complete = complete && err == nil && found && !f.ReceivedAt.Before(offer.At)
				}
			}
		}
		if complete && qualification.RunID != "" {
			if p.Format == GuardFormat {
				report.Cases[i] = AssessGuardCase(p, name, guardBefore[name], qualification)
			} else if name == "receipt-echo" || name == "stale-echo" {
				report.Cases[i] = AssessEcho(p, name, beforeEcho[name], qualification)
			} else {
				report.Cases[i] = AssessCase(p, name, qualification)
			}
		}
		allPass = allPass && report.Cases[i].Verdict == "PASS"
		anyFail = anyFail || report.Cases[i].Verdict == "FAIL"
	}
	if p.Format == GuardFormat && len(report.Cases) > 0 && report.Cases[0].Verdict == "PASS" {
		report.Smoke = Assessment{"guard variants", "PASS", "ordinary variant follows terminal predecessor with exact callback proof"}
	}
	if anyFail {
		report.Verdict = "FAIL"
	} else if allPass && runComplete && finished && awaiting == "" && report.Smoke.Verdict == "PASS" {
		report.Verdict = "PASS"
	}
	sort.Strings(report.Gaps)
	return report
}
