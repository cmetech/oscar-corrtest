package report

import (
	"strings"
	"testing"
	"time"

	"github.com/cmetech/oscar-corrtest/internal/domain"
)

func TestHTMLRendersVerdictCasesTimingsAndCleanup_AC1(t *testing.T) {
	start := time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)
	end := start.Add(90 * time.Second)
	run := domain.Run{ID: "crt_01", Status: domain.RunCompleted, Verdict: domain.VerdictPass, CleanupStatus: domain.CleanupClean,
		StartedAt: &start, EndedAt: &end, HarnessVersion: "1.2.3",
		CanonicalReportJSON: []byte(`{"pattern":"flood","cases":[{"name":"<b>burst</b>","code":"F01","verdict":"FAIL","explanation":"saw 2","startedAt":"2026-12-05T10:00:00Z","endedAt":"2026-12-05T10:00:42Z","assertions":[{"kind":"synthetic-alert-count","expected":1,"observed":2,"verdict":"FAIL","explanation":"too many"}]}]}`)}
	page, err := HTML(run, "builtin:flood")
	if err != nil {
		t.Fatal(err)
	}
	text := string(page)
	for _, want := range []string{"crt_01", "PASS", "CLEAN", "builtin:flood", "F01", "&lt;b&gt;burst&lt;/b&gt;", "42s", "1m30s", "synthetic-alert-count", "too many"} {
		if !strings.Contains(text, want) {
			t.Errorf("report lacks %q", want)
		}
	}
	for _, external := range []string{"<script src", "<link", "http://", "https://"} {
		if strings.Contains(text, external) {
			t.Errorf("report is not self-contained: %q", external)
		}
	}
}

func TestHTMLRejectsInvalidReport_AC1(t *testing.T) {
	if _, err := HTML(domain.Run{ID: "crt_01", CanonicalReportJSON: []byte("{")}, ""); err == nil {
		t.Fatal("expected invalid canonical report to fail")
	}
}

func TestHTMLShowsRangeLatencyAndActualFromAssertions(t *testing.T) {
	run := domain.Run{ID: "crt_02", Status: domain.RunCompleted, Verdict: domain.VerdictFail, CanonicalReportJSON: []byte(`{"cases":[{"name":"c","code":"C1","verdict":"FAIL","assertions":[
		{"kind":"audit-count","min":2,"max":5,"observed":6,"verdict":"FAIL"},
		{"kind":"parent-link-count","min":1,"observed":1,"latency":"3.2s","verdict":"PASS"},
		{"kind":"synthetic-alert-count","expected":1,"observed":1,"actual":"severity=minor","verdict":"FAIL"},
		{"kind":"audit-count","expected":0,"observed":0,"verdict":"PASS"}]}]}`)}
	page, err := HTML(run, "")
	if err != nil {
		t.Fatal(err)
	}
	text := string(page)
	for _, want := range []string{"expected between 2 and 5, observed 6", "expected at least 1, observed 1, latency 3.2s", "expected exactly 1, observed 1, actual severity=minor", "expected exactly 0, observed 0"} {
		if !strings.Contains(text, want) {
			t.Errorf("report lacks %q", want)
		}
	}
}
