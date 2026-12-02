package historyqual

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/cmetech/oscar-corrtest/internal/domain"
	"github.com/cmetech/oscar-corrtest/internal/evidence"
	"io"
	"path/filepath"
)

func ExportQualification(ctx context.Context, directory, destination, version string) (Report, evidence.Result, error) {
	p, entries, readErr := ReadLedger(directory)
	if p.Validate() != nil {
		return Report{}, evidence.Result{}, fmt.Errorf("cannot export an invalid plan")
	}
	report := EvaluateLedger(p, entries, readErr)
	file, err := privateFile(filepath.Join(directory, "events.jsonl"), maxLedgerBytes)
	if err != nil {
		return report, evidence.Result{}, err
	}
	raw, err := io.ReadAll(io.LimitReader(file, maxLedgerBytes+1))
	err = errors.Join(err, file.Close())
	if err != nil || len(raw) > maxLedgerBytes {
		return report, evidence.Result{}, fmt.Errorf("cannot read bounded evidence ledger")
	}
	attachments := []evidence.Attachment{}
	// Ordered byte chunks reassemble the exact original ledger, including any
	// interrupted tail. Every chunk is below the existing bundle entry limit.
	for offset, part := 0, 0; offset < len(raw); part++ {
		end := min(offset+(8<<20), len(raw))
		content := raw[offset:end]
		sum := sha256.Sum256(content)
		name := fmt.Sprintf("history-events-%03d.jsonl.part", part)
		report.EventParts = append(report.EventParts, name)
		attachments = append(attachments, evidence.Attachment{Name: name, Content: content, SHA256: hex.EncodeToString(sum[:]), ByteSize: int64(len(content))})
		offset = end
	}
	planJSON, _ := json.Marshal(p)
	reportJSON, _ := json.Marshal(report)
	created, updated := p.Start, p.Start
	if len(entries) > 0 {
		created = entries[0].At
		updated = entries[len(entries)-1].At
	}
	scenarioID := "history-lifecycle"
	if p.Format == GuardFormat {
		scenarioID = "history-guard-variants"
	}
	if p.Format == FanInFormat {
		scenarioID = "history-fanin"
	}
	run := domain.Run{ID: p.RunID, ShortToken: p.RunID[:min(8, len(p.RunID))], TargetID: p.Target, ScenarioID: scenarioID, Status: domain.RunCompleted, Verdict: domain.Verdict(report.Verdict), CleanupStatus: domain.CleanupStatus(report.Cleanup.Status), HarnessVersion: version, CompiledPlanJSON: planJSON, CanonicalReportJSON: reportJSON, StartedAt: &p.Start, CreatedAt: created, UpdatedAt: updated}
	result, err := evidence.WriteWithArtifacts(ctx, destination, run, nil, attachments)
	return report, result, err
}
