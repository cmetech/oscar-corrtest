package historyqual

import (
	"context"
	"fmt"
	"reflect"
)

// ObserveQualification only recollects evidence after external cleanup. Its
// interface has no ingress or mutation capability and cannot replay a source.
func ObserveQualification(ctx context.Context, directory, confirmTarget string, observer Observer) (Report, error) {
	p, entries, err := ReadLedger(directory)
	if err != nil {
		return Report{}, err
	}
	report := EvaluateLedger(p, entries, nil)
	if !report.EvidenceValid || confirmTarget != p.Target || observer == nil {
		return report, fmt.Errorf("valid evidence and matching isolated target required")
	}
	var baseline *DatabaseInfo
	priorComplete := map[string]Receipt{}
	for _, entry := range entries {
		if entry.Kind == "database-preflight" {
			baseline = entry.Database
		}
		if entry.Snapshot != nil {
			for _, r := range entry.Snapshot.Receipts {
				if r.State == "complete" {
					if _, ok := priorComplete[r.ID]; !ok {
						priorComplete[r.ID] = r
					}
				}
			}
		}
	}
	if baseline == nil {
		return report, fmt.Errorf("original database preflight is unavailable")
	}
	current, err := observer.Inspect(ctx)
	if err != nil {
		return report, err
	}
	if !SameDatabaseBoot(*baseline, current) {
		return report, fmt.Errorf("database boot provenance changed before recollection")
	}
	snapshot, err := observer.Collect(ctx, p)
	if err != nil {
		return report, err
	}
	if !SameDatabaseBoot(*baseline, snapshot.Database) {
		return report, fmt.Errorf("database boot provenance changed during recollection")
	}
	for i := range snapshot.Receipts {
		if prior, ok := priorComplete[snapshot.Receipts[i].ID]; ok {
			snapshot.Receipts[i].ObservedAt = prior.ObservedAt
			if !reflect.DeepEqual(prior, snapshot.Receipts[i]) {
				return report, fmt.Errorf("completed receipt facts changed during recollection")
			}
		}
	}
	if err := validateSnapshot(p, snapshot); err != nil {
		return report, err
	}
	ledger, _, err := OpenObservationLedger(directory)
	if err != nil {
		return report, err
	}
	err = ledger.Append(Entry{Kind: "cleanup-observation", Snapshot: &snapshot})
	closeErr := ledger.Close()
	if err != nil {
		return report, err
	}
	if closeErr != nil {
		return report, closeErr
	}
	p, entries, err = ReadLedger(directory)
	report = EvaluateLedger(p, entries, err)
	if !report.EvidenceValid {
		return report, fmt.Errorf("recollected evidence is incomplete")
	}
	return report, nil
}
