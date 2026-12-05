package runner

import (
	"fmt"
	"strings"
	"time"

	"github.com/cmetech/oscar-corrtest/internal/domain"
	"github.com/cmetech/oscar-corrtest/internal/oscar"
	"github.com/cmetech/oscar-corrtest/internal/scenario"
)

type assertionResult struct {
	Kind        string         `json:"kind"`
	Outcome     string         `json:"outcome,omitempty"`
	Expected    int            `json:"expected"`
	Min         *int           `json:"min,omitempty"`
	Max         *int           `json:"max,omitempty"`
	Observed    int            `json:"observed"`
	Latency     string         `json:"latency,omitempty"`
	Actual      string         `json:"actual,omitempty"`
	Verdict     domain.Verdict `json:"verdict"`
	Explanation string         `json:"explanation"`
}

// evaluateAssertions counts evidence per assertion. In shadow (phase_a_audit_only)
// the correlator writes audit rows but CORRELATOR_DISPATCH_ENABLED=false gates the
// synthetic emit, so synthetic-alert-count can never be satisfied and is SKIPPED
// rather than scored.
// injectedAt anchors within: latency runs from the first accepted stimulus to the earliest counted record.
func evaluateAssertions(assertions []scenario.Assertion, snapshot observationSnapshot, shadow bool, injectedAt time.Time) ([]assertionResult, error) {
	results := make([]assertionResult, 0, len(assertions))
	for _, assertion := range assertions {
		observed := 0
		var records []record
		if shadow && assertion.Kind == "synthetic-alert-count" {
			results = append(results, assertionResult{
				Kind: assertion.Kind, Expected: assertion.Equals, Observed: len(snapshot.Parents), Verdict: domain.VerdictSkipped,
				Explanation: "synthetic emit is gated off in shadow (phase_a_audit_only); assert on audit outcomes instead",
			})
			continue
		}
		switch assertion.Kind {
		case "downstream-no-match-count":
			if !snapshot.NoMatchReady {
				results = append(results, assertionResult{Kind: assertion.Kind, Expected: assertion.Equals, Verdict: domain.VerdictInconclusive, Explanation: "current source History and explicit no_matching_rules audit not proven; receiver health, revision, delivery and isolation are outside this witness"})
				continue
			}
			observed = snapshot.NoMatchCount
		case "source-episode-state-count":
			if !snapshot.SourceEpisodesReady {
				results = append(results, assertionResult{Kind: assertion.Kind, Outcome: assertion.Outcome, Expected: assertion.Equals, Verdict: domain.VerdictInconclusive, Explanation: "current named episode timestamp, labels, identity or unambiguous History status not proven; no physical recovery inference"})
				continue
			}
			for _, source := range snapshot.SourceEpisodes {
				if source.Status == assertion.Outcome {
					observed++
				}
			}
		case "synthetic-alert-count":
			for _, parent := range snapshot.Parents {
				records = append(records, historyRecord(parent))
			}
			observed = len(records)
		case "audit-count":
			for _, audit := range snapshot.Audits {
				if audit.Outcome == assertion.Outcome {
					records = append(records, auditRecord(audit))
				}
			}
			observed = len(records)
		case "parent-link-count":
			for _, audit := range snapshot.Audits {
				if audit.Outcome == assertion.Outcome && childLink(audit) {
					records = append(records, auditRecord(audit))
				}
			}
			observed = len(records)
		default:
			return nil, fmt.Errorf("unsupported assertion kind %q", assertion.Kind)
		}
		low, high := assertion.Bounds()
		result := assertionResult{
			Kind: assertion.Kind, Outcome: assertion.Outcome, Expected: assertion.Equals, Min: assertion.Min, Max: assertion.Max, Observed: observed, Verdict: domain.VerdictPass,
			Explanation: fmt.Sprintf("observed %d, expected exactly %d", observed, assertion.Equals),
		}
		if assertion.Ranged() {
			result.Explanation = fmt.Sprintf("observed %d, expected %s", observed, rangeText(low, high))
		}
		if observed < low || (high >= 0 && observed > high) {
			result.Verdict = domain.VerdictFail
		}
		if assertion.Within > 0 {
			checkLatency(&result, assertion.Within, records, injectedAt)
		}
		if assertion.Match != nil {
			checkMatch(&result, *assertion.Match, records)
		}
		results = append(results, result)
	}
	return results, nil
}

// childLink reports whether an audit row is a child's link to its parent. OSCAR
// writes a second row with the same outcome for the parent itself
// (reason=parent_registered, role=parent, parent fingerprint = its own), which
// is not a link. Rows without a role label fall back to the fingerprints.
func childLink(audit oscar.AuditRecord) bool {
	switch audit.AddedLabels["oscar_correlation_role"] {
	case "child":
		return true
	case "parent":
		return false
	}
	return audit.ParentFingerprint != "" && audit.ParentFingerprint != audit.AlertFingerprint
}

// zeroCount reports an upper bound of zero, the only count a single early poll can violate.
func (r assertionResult) zeroCount() bool {
	if r.Max != nil {
		return *r.Max == 0
	}
	return r.Min == nil && r.Expected == 0
}

func assertionsPass(results []assertionResult) bool {
	if len(results) == 0 {
		return false
	}
	scored := 0
	for _, result := range results {
		if result.Verdict == domain.VerdictSkipped {
			continue
		}
		scored++
		if result.Verdict != domain.VerdictPass {
			return false
		}
	}
	if scored == 0 {
		return false
	}
	return true
}

func requiresFullWindow(assertions []scenario.Assertion) bool {
	for _, assertion := range assertions {
		if _, high := assertion.Bounds(); high == 0 || assertion.Max != nil {
			return true
		}
	}
	return false
}

// record is the comparable view of one counted History or audit row.
type record struct {
	createdAt time.Time
	fields    map[string]string
	labels    map[string]string
}

func historyRecord(row oscar.HistoryRecord) record {
	severity := ""
	if row.Severity != nil {
		severity = *row.Severity
	}
	return record{createdAt: row.CreatedAt, labels: row.Labels, fields: map[string]string{"status": row.Status, "severity": severity}}
}

func auditRecord(row oscar.AuditRecord) record {
	return record{createdAt: row.CreatedAt, labels: row.AddedLabels, fields: map[string]string{"outcome": row.Outcome, "reason": row.Reason}}
}

func (r record) value(field string) string {
	if label, ok := strings.CutPrefix(field, "labels."); ok {
		return r.labels[label]
	}
	return r.fields[field]
}

func rangeText(low, high int) string {
	if high < 0 {
		return fmt.Sprintf("at least %d", low)
	}
	return fmt.Sprintf("between %d and %d", low, high)
}

func checkLatency(result *assertionResult, limit time.Duration, records []record, injectedAt time.Time) {
	if len(records) == 0 {
		result.Verdict = domain.VerdictFail
		result.Explanation += fmt.Sprintf("; no record to measure within %s", limit)
		return
	}
	earliest := records[0].createdAt
	for _, row := range records[1:] {
		if row.createdAt.Before(earliest) {
			earliest = row.createdAt
		}
	}
	latency := earliest.Sub(injectedAt).Round(time.Millisecond)
	result.Latency = latency.String()
	result.Explanation += fmt.Sprintf("; first record after %s, limit %s", latency, limit)
	if latency > limit {
		result.Verdict = domain.VerdictFail
	}
}

func checkMatch(result *assertionResult, match scenario.FieldMatch, records []record) {
	for _, row := range records {
		actual := row.value(match.Field)
		if match.Matches(actual) {
			continue
		}
		result.Verdict = domain.VerdictFail
		result.Actual = actual
		result.Explanation += fmt.Sprintf("; %s is %q", match.Field, actual)
		return
	}
}
