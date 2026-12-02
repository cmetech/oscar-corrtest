package historyqual

import (
	"crypto/sha256"
	"fmt"
	"reflect"
	"time"
)

func assessFanInCleanup(p Plan, offers []Entry, snapshots []Snapshot) CleanupReport {
	result := AssessCleanup(p, offers, snapshots)
	if len(offers) == 0 || len(snapshots) == 0 {
		return result
	}
	latest := snapshots[len(snapshots)-1]
	// The lifecycle oracle groups by source/start. Fan-in additionally requires
	// EACH offered severity, so one terminal variant cannot discharge its peers.
	result.UnprovedEvents = nil
	for _, offer := range offers {
		if offer.Request == nil {
			result.Status = "UNKNOWN"
			result.UnprovedEvents = append(result.UnprovedEvents, offer.EventID)
			continue
		}
		var event *Event
		for i := range p.Events {
			if p.Events[i].ID == offer.EventID {
				event = &p.Events[i]
				break
			}
		}
		if event == nil {
			result.Status = "UNKNOWN"
			result.UnprovedEvents = append(result.UnprovedEvents, offer.EventID)
			continue
		}
		f, err := fanInFiring(p, *event, latest.Receipts)
		if err != nil || !fanInTerminal(p, *f, latest.Receipts, time.Time{}) {
			result.UnprovedEvents = append(result.UnprovedEvents, offer.EventID)
		}
	}
	if len(result.UnprovedEvents) > 0 && result.Status == "CLEAN" {
		result.Status = "UNKNOWN"
	}
	return result
}

func evaluateFanInLedger(p Plan, entries []Entry, readErr error) Report {
	r := Report{Format: FanInFormat, RunID: p.RunID, Target: p.Target, Verdict: "INCONCLUSIVE", CapacityVerdict: "INCONCLUSIVE", Cleanup: CleanupReport{Status: "UNKNOWN"}, Smoke: Assessment{"fan-in calibration", "INCONCLUSIVE", "not yet proven"}, Dispositions: map[string]int{}, Gaps: []string{"This native-ingress test does not measure SNMP trap throughput.", "Database transaction overlap is independently observed, not inferred from offered bursts or receipt timestamps.", "No baseline fan-in comparison is implied; operator aging and external queue/UI/lock measurements are separate."}}
	bad := func(why string) Report {
		r.EvidenceValid = false
		r.Error = why
		r.Verdict = "INCONCLUSIVE"
		r.Cleanup.Status = "UNKNOWN"
		return r
	}
	if p.Validate() != nil || p.Format != FanInFormat || len(entries) == 0 || entries[0].Kind != "start" || readErr != nil {
		return bad("invalid fan-in plan or ledger")
	}
	expected := map[string]Event{}
	for _, e := range p.Events {
		expected[e.ID] = e
	}
	offers := map[string]Entry{}
	results := map[string]Entry{}
	active := []Entry{}
	var fixture *FixtureManifest
	fixtureReady := false
	if p.FixtureHoldSeconds > 0 {
		r.Fixture = &FixtureAssessment{Status: "INCONCLUSIVE", MeasuredStart: fanInMeasuredStart(p)}
		r.Gaps = append(r.Gaps, "Database counters cover the whole qualification including fixture preparation; use phase-labeled external observations for load-only comparisons.")
	}
	state := newFanInObservations()
	historiesEver := map[string]History{}
	lateOffers := map[string]bool{}
	databaseObservations := []DatabaseInfo{}
	var latest, qualified Snapshot
	var baseline *DatabaseInfo
	finished, complete, cleanup := false, false, false
	endpoint := ""
	lastRound := -1
	for i, e := range entries {
		if e.Sequence != i+1 || e.At.IsZero() || (i > 0 && e.At.Before(entries[i-1].At)) {
			return bad("invalid ledger order")
		}
		switch e.Kind {
		case "start":
			if i != 0 || e.PlanDigest != planDigest(p) {
				return bad("wrong plan binding")
			}
		case "cleanup-responsibility":
			if cleanup || finished || len(offers) > 0 || e.Outcome != "external" {
				return bad("missing cleanup responsibility")
			}
			cleanup = true
		case "database-preflight":
			if baseline != nil || finished || len(offers) > 0 || e.Database == nil || !SameDatabaseBoot(*e.Database, *e.Database) {
				return bad("invalid database preflight")
			}
			baseline = e.Database
		case "offer":
			event, ok := expected[e.EventID]
			if !ok || !cleanup || baseline == nil || finished || e.Request == nil || !reflect.DeepEqual(*e.Request, event.Request(p)) {
				return bad("unexpected fan-in offer")
			}
			if _, ok := offers[e.EventID]; ok {
				return bad("repeated offer")
			}
			u, err := checkedEndpoint(e.Endpoint)
			if err != nil || !ordinaryProfilePath(u.Path) || (endpoint != "" && endpoint != e.Endpoint) {
				return bad("invalid offer endpoint")
			}
			endpoint = e.Endpoint
			deadline := p.Start.Add(time.Duration(event.Send) * time.Second)
			if e.At.Before(deadline) || e.At.After(deadline.Add(2*time.Second)) {
				lateOffers[e.EventID] = true
			}
			round := fanInEventRound(p, event)
			if round >= 2 && p.FixtureHoldSeconds > 0 && !fixtureReady {
				return bad("measured source lacks accepted fixture proof")
			}
			if round < lastRound || round > lastRound+1 {
				return bad("burst reordered or skipped")
			}
			if round > lastRound {
				if round > 0 {
					for _, prior := range p.Events {
						if fanInEventRound(p, prior) == round-1 {
							result, ok := results[prior.ID]
							if !ok || result.Outcome != "accepted" {
								return bad("next burst before accepted predecessor")
							}
						}
					}
					if err := ProveFanInRound(p, latest, round-1); err != nil {
						return bad(err.Error())
					}
				}
				lastRound = round
			}
			offers[e.EventID] = e
		case "offer-result":
			offer, ok := offers[e.EventID]
			_, duplicate := results[e.EventID]
			if !ok || duplicate || finished || e.At.Before(offer.At) || (e.Outcome != "accepted" && e.Outcome != "unknown" && e.Outcome != "not-sent") || (e.Outcome == "accepted" && e.StatusCode != 200) {
				return bad("invalid concurrent offer result")
			}
			if lateOffers[e.EventID] && e.Outcome != "not-sent" {
				return bad("late source outcome is not proven unsent")
			}
			results[e.EventID] = e
		case "observation", "cleanup-observation":
			if e.Snapshot == nil || baseline == nil || (e.Kind == "observation" && finished) || (e.Kind == "cleanup-observation" && !finished) || e.Snapshot.CollectedAt.After(e.At) || e.Snapshot.CollectedAt.Before(latest.CollectedAt) {
				return bad("invalid observation phase")
			}
			if err := validateSnapshot(p, *e.Snapshot); err != nil {
				return bad(err.Error())
			}
			if !SameDatabaseBoot(*baseline, e.Snapshot.Database) {
				return bad("database boot changed")
			}
			next, err := state.expand(*e.Snapshot, !e.FanInDelta)
			if err != nil {
				return bad(err.Error())
			}
			latest = next
			for _, h := range next.Histories {
				historiesEver[h.ID] = h
			}
			if !finished {
				databaseObservations = append(databaseObservations, next.Database)
			}
			if !finished {
				qualified = next
			}
		case "fixture-hold":
			if p.FixtureHoldSeconds != 900 || fixture != nil || finished || lastRound != 1 || e.FixtureManifest == nil {
				return bad("invalid fixture hold phase")
			}
			expected, err := BuildFanInFixtureManifest(p, latest)
			if err != nil || documentDigest(expected) != documentDigest(*e.FixtureManifest) || e.At.Before(expected.HoldStart) || !e.At.Before(expected.CompletionDeadline) {
				return bad("fixture manifest differs from proved calibration")
			}
			fixture = e.FixtureManifest
		case "fixture-ready":
			if fixture == nil || fixtureReady || finished || lastRound != 1 || e.FixtureCompletion == nil || e.FixtureCompletionModifiedAt == nil || len(e.FixtureCompletionDocument) > 1<<20 {
				return bad("invalid fixture readiness phase")
			}
			var completion FixtureCompletion
			digest := sha256.Sum256([]byte(e.FixtureCompletionDocument))
			if decodeFixtureCompletion([]byte(e.FixtureCompletionDocument), &completion) != nil || documentDigest(completion) != documentDigest(*e.FixtureCompletion) || fmt.Sprintf("%x", digest) != e.FixtureConsumedDigest {
				return bad("fixture completion document binding changed")
			}
			if e.FixtureCompletionModifiedAt.After(fixture.CompletionDeadline) || e.FixtureCompletionModifiedAt.Before(completion.CapturedAt.Add(-2*time.Second)) {
				return bad("fixture completion file missed deadline")
			}
			if err := ValidateFanInFixtureCompletion(p, *fixture, completion, latest, e.At); err != nil {
				return bad(err.Error())
			}
			fixtureReady = true
			r.Fixture = &FixtureAssessment{Status: "PASS", DepthEvidence: "OPERATOR_VERIFIED_DEPTH", EnvironmentEvidence: "OPERATOR_VERIFIED_ENVIRONMENT", ManifestDigest: documentDigest(*fixture), CompletionDigest: e.FixtureConsumedDigest, Rows: len(fixture.Rows), FixtureReceiptsPerRow: fixtureDepth, MeasuredStart: fixture.MeasuredStart}
		case "run-finished":
			if finished || (e.Outcome != "complete" && e.Outcome != "inconclusive") {
				return bad("invalid terminal run record")
			}
			finished = true
			complete = e.Outcome == "complete"
		default:
			return bad("unsupported fan-in ledger record")
		}
	}
	r.EvidenceValid = true
	if baseline != nil {
		r.DatabaseMeasurement = MeasureDatabase(*baseline, databaseObservations)
	}
	r.Offered = len(offers)
	for id, offer := range offers {
		result, ok := results[id]
		if ok && result.Outcome == "accepted" {
			r.Accepted++
		}
		if !ok || result.Outcome != "not-sent" {
			active = append(active, offer)
		}
	}
	if latest.RunID != "" {
		known := latest
		known.Histories = nil
		for _, h := range historiesEver {
			known.Histories = append(known.Histories, h)
		}
		r.Cleanup = assessFanInCleanup(p, active, []Snapshot{known, latest})
	}
	if !finished {
		r.Cleanup.Status = "UNKNOWN"
	}
	if qualified.RunID == "" {
		return r
	}
	measurement := MeasureFanIn(p, qualified)
	r.FanIn = &measurement
	r.HistoryRows = len(qualified.Histories)
	r.NativePairs = len(qualified.Pairs)
	for _, receipt := range qualified.Receipts {
		if receipt.State == "complete" {
			r.CompleteReceipts++
			r.Dispositions[receipt.Disposition]++
		}
	}
	calibration := qualified
	calibration.Receipts = nil
	for _, receipt := range qualified.Receipts {
		if !receipt.NativeStart.After(p.Start.Add(15 * time.Second)) {
			calibration.Receipts = append(calibration.Receipts, receipt)
		}
	}
	if ProveFanInRound(p, calibration, 1) == nil {
		r.Smoke = Assessment{"fan-in calibration", "PASS", "four distinct native variants share each pinned open History"}
	}
	if (p.FixtureHoldSeconds == 0 || fixtureReady) && len(lateOffers) == 0 && complete && finished && len(results) == len(p.Events) && r.Accepted == len(p.Events) && !qualified.CollectedAt.Before(measurement.End) {
		if err := ProveFanInRound(p, qualified, p.Repeats+1); err == nil {
			r.Verdict = "PASS"
			r.Cases = []Assessment{{"same-history bursts", "PASS", "all fresh native sources and terminal predecessors proven on pinned rows"}}
		} else {
			r.Cases = []Assessment{{"same-history bursts", "INCONCLUSIVE", err.Error()}}
		}
	}
	if r.Verdict != "PASS" {
		r.FanIn.SustainedVerdict = "INCONCLUSIVE"
	}
	return r
}
