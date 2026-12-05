package runner

import (
	"testing"
	"time"

	"github.com/cmetech/oscar-corrtest/internal/domain"
	"github.com/cmetech/oscar-corrtest/internal/oscar"
	"github.com/cmetech/oscar-corrtest/internal/scenario"
)

// Rows as OSCAR wrote them for P01 in camp_5ba5dd2750e7a869: one enriched row
// for the child's link and one for the parent registering itself.
func TestParentLinkCountIgnoresTheParentsOwnRow(t *testing.T) {
	child := oscar.AuditRecord{ID: 1, AlertFingerprint: "7f5695c5039ba7cc", Outcome: "enriched", ParentFingerprint: "ffe2b2d6285d401d",
		AddedLabels: map[string]string{"oscar_correlation_role": "child", "oscar_correlation_parent_fingerprint": "ffe2b2d6285d401d"},
		Reason:      "parent_child_active_parent_present tag_only parent_fp=ffe2b2d6285d401d"}
	parent := oscar.AuditRecord{ID: 2, AlertFingerprint: "ffe2b2d6285d401d", Outcome: "enriched", ParentFingerprint: "ffe2b2d6285d401d",
		AddedLabels: map[string]string{"oscar_correlation_role": "parent"}, Reason: "parent_registered"}
	unlabelledChild := oscar.AuditRecord{ID: 3, AlertFingerprint: "aa", Outcome: "enriched", ParentFingerprint: "ffe2b2d6285d401d"}
	unlabelledParent := oscar.AuditRecord{ID: 4, AlertFingerprint: "ffe2b2d6285d401d", Outcome: "enriched", ParentFingerprint: "ffe2b2d6285d401d"}

	for name, tc := range map[string]struct {
		audits []oscar.AuditRecord
		kind   string
		want   int
	}{
		"P01 role labels":         {[]oscar.AuditRecord{child, parent}, "parent-link-count", 1},
		"fingerprint fallback":    {[]oscar.AuditRecord{unlabelledChild, unlabelledParent}, "parent-link-count", 1},
		"audit-count counts both": {[]oscar.AuditRecord{child, parent}, "audit-count", 2},
	} {
		results, err := evaluateAssertions([]scenario.Assertion{{Kind: tc.kind, Outcome: "enriched", Equals: tc.want}}, observationSnapshot{Audits: tc.audits}, false, time.Time{})
		if err != nil || results[0].Observed != tc.want || results[0].Verdict != domain.VerdictPass {
			t.Errorf("%s: %+v %v", name, results, err)
		}
	}
}

func intp(v int) *int { return &v }

func TestRangeCount(t *testing.T) {
	parents := []oscar.HistoryRecord{{ID: "a"}, {ID: "b"}, {ID: "c"}}
	for name, tc := range map[string]struct {
		min, max *int
		want     domain.Verdict
	}{
		"inside":      {intp(2), intp(4), domain.VerdictPass},
		"below":       {intp(4), intp(5), domain.VerdictFail},
		"above":       {intp(0), intp(2), domain.VerdictFail},
		"min only":    {intp(3), nil, domain.VerdictPass},
		"max only ok": {nil, intp(3), domain.VerdictPass},
	} {
		results, err := evaluateAssertions([]scenario.Assertion{{Kind: "synthetic-alert-count", Min: tc.min, Max: tc.max}}, observationSnapshot{Parents: parents}, false, time.Time{})
		if err != nil || results[0].Verdict != tc.want || results[0].Observed != 3 {
			t.Errorf("%s: %+v %v", name, results, err)
		}
	}
	// Any max waits out the window so a late over-count is caught; min alone may pass early.
	if !requiresFullWindow([]scenario.Assertion{{Kind: "synthetic-alert-count", Max: intp(0)}}) || !requiresFullWindow([]scenario.Assertion{{Kind: "synthetic-alert-count", Min: intp(0), Max: intp(2)}}) || requiresFullWindow([]scenario.Assertion{{Kind: "synthetic-alert-count", Min: intp(1)}}) {
		t.Error("full-window rule must follow the upper bound")
	}
}

func TestWithinRecordsLatency(t *testing.T) {
	injected := time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)
	audits := []oscar.AuditRecord{{Outcome: "parent_emitted", CreatedAt: injected.Add(40 * time.Second)}, {Outcome: "parent_emitted", CreatedAt: injected.Add(12 * time.Second)}}
	for limit, want := range map[time.Duration]domain.Verdict{30 * time.Second: domain.VerdictPass, 10 * time.Second: domain.VerdictFail} {
		results, _ := evaluateAssertions([]scenario.Assertion{{Kind: "audit-count", Outcome: "parent_emitted", Equals: 2, Within: limit}}, observationSnapshot{Audits: audits}, false, injected)
		if results[0].Verdict != want || results[0].Latency != "12s" {
			t.Errorf("within %s: %+v", limit, results[0])
		}
	}
	results, _ := evaluateAssertions([]scenario.Assertion{{Kind: "audit-count", Outcome: "parent_emitted", Min: intp(0), Within: time.Minute}}, observationSnapshot{}, false, injected)
	if results[0].Verdict != domain.VerdictFail {
		t.Errorf("no record cannot meet a latency limit: %+v", results[0])
	}
}

func TestFieldMatchRecordsActualValue(t *testing.T) {
	parents := []oscar.HistoryRecord{{Status: "firing", Labels: map[string]string{"site": "lab-a"}}, {Status: "firing", Labels: map[string]string{"site": "prod"}}}
	for name, tc := range map[string]struct {
		match      scenario.FieldMatch
		want       domain.Verdict
		wantActual string
	}{
		"label equals fails":  {scenario.FieldMatch{Field: "labels.site", Equals: "lab-a"}, domain.VerdictFail, "prod"},
		"label regex passes":  {scenario.FieldMatch{Field: "labels.site", Regex: "^(lab-a|prod)$"}, domain.VerdictPass, ""},
		"status equals":       {scenario.FieldMatch{Field: "status", Equals: "firing"}, domain.VerdictPass, ""},
		"missing label fails": {scenario.FieldMatch{Field: "labels.zone", Equals: "x"}, domain.VerdictFail, ""},
	} {
		match := tc.match
		results, _ := evaluateAssertions([]scenario.Assertion{{Kind: "synthetic-alert-count", Equals: 2, Match: &match}}, observationSnapshot{Parents: parents}, false, time.Time{})
		if results[0].Verdict != tc.want || results[0].Actual != tc.wantActual {
			t.Errorf("%s: %+v", name, results[0])
		}
	}
	audits := []oscar.AuditRecord{{Outcome: "enriched", Reason: "parent_registered", AddedLabels: map[string]string{"oscar_correlation_role": "parent"}}}
	results, _ := evaluateAssertions([]scenario.Assertion{{Kind: "audit-count", Outcome: "enriched", Equals: 1, Match: &scenario.FieldMatch{Field: "labels.oscar_correlation_role", Equals: "child"}}}, observationSnapshot{Audits: audits}, false, time.Time{})
	if results[0].Verdict != domain.VerdictFail || results[0].Actual != "parent" {
		t.Errorf("audit label: %+v", results[0])
	}
}

func TestFieldMatchBadProgrammaticRegexFailsWithoutPanic(t *testing.T) {
	parents := []oscar.HistoryRecord{{Status: "firing"}}
	results, _ := evaluateAssertions([]scenario.Assertion{{Kind: "synthetic-alert-count", Equals: 1, Match: &scenario.FieldMatch{Field: "status", Regex: "("}}}, observationSnapshot{Parents: parents}, false, time.Time{})
	if results[0].Verdict != domain.VerdictFail {
		t.Errorf("bad regex: %+v", results[0])
	}
}
