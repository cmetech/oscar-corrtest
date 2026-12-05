package scenario_test

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"github.com/cmetech/oscar-corrtest/internal/scenario"
)

const positiveAssertion = "      - {kind: synthetic-alert-count, equals: 1}"

func withPositiveAssertion(line string) string {
	return strings.Replace(validCustom, positiveAssertion, line, 1)
}

func TestDecodeRangeTimingAndFieldChecks(t *testing.T) {
	input := withPositiveAssertion(`      - {kind: synthetic-alert-count, min: 1, max: 3, within: 20s, match: {field: labels.site, regex: "^lab-"}}
      - {kind: synthetic-alert-count, min: 1, match: {field: status, equals: firing}}`)
	document, err := scenario.Decode(strings.NewReader(input))
	if err != nil {
		t.Fatal(err)
	}
	got := document.Cases[0].Assertions[0]
	if got.Min == nil || *got.Min != 1 || got.Max == nil || *got.Max != 3 || got.Within != 20*time.Second || got.Match == nil || got.Match.Field != "labels.site" || got.Match.Regex != "^lab-" {
		t.Fatalf("assertion=%+v match=%+v", got, got.Match)
	}
	encoded, err := scenario.Encode(document)
	if err != nil {
		t.Fatal(err)
	}
	again, err := scenario.Decode(bytes.NewReader(encoded))
	if err != nil {
		t.Fatalf("round trip: %v\n%s", err, encoded)
	}
	if a := again.Cases[0].Assertions; *a[0].Max != 3 || a[1].Max != nil || a[1].Match.Equals != "firing" {
		t.Fatalf("round trip lost fields: %+v", a)
	}
}

func TestDecodeRejectsBadAssertionChecks(t *testing.T) {
	for name, line := range map[string]string{
		"no count":            "      - {kind: synthetic-alert-count}",
		"equals and min":      "      - {kind: synthetic-alert-count, equals: 1, min: 1}",
		"min above max":       "      - {kind: synthetic-alert-count, min: 3, max: 2}",
		"max over budget":     "      - {kind: synthetic-alert-count, max: 101}",
		"negative min":        "      - {kind: synthetic-alert-count, min: -1}",
		"zero within":         "      - {kind: synthetic-alert-count, equals: 1, within: 0s}",
		"within too long":     "      - {kind: synthetic-alert-count, equals: 1, within: 10m}",
		"unknown match field": "      - {kind: synthetic-alert-count, equals: 1, match: {field: secret, equals: x}}",
		"match without value": "      - {kind: synthetic-alert-count, equals: 1, match: {field: status}}",
		"match equals+regex":  "      - {kind: synthetic-alert-count, equals: 1, match: {field: status, equals: a, regex: b}}",
		"bad regex":           "      - {kind: synthetic-alert-count, equals: 1, match: {field: status, regex: \"(\"}}",
		"unknown match key":   "      - {kind: synthetic-alert-count, equals: 1, match: {field: status, equals: a, x: 1}}",
		"episode with within": "      - {kind: source-episode-state-count, outcome: firing, equals: 1, within: 5s}",
		"no-match with range": "      - {kind: downstream-no-match-count, min: 1}",
	} {
		if _, err := scenario.Decode(strings.NewReader(withPositiveAssertion(line))); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestExistingExactCountScenariosEncodeUnchanged(t *testing.T) {
	document, err := scenario.Decode(strings.NewReader(validCustom))
	if err != nil {
		t.Fatal(err)
	}
	encoded, err := scenario.Encode(document)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(encoded), "- kind: synthetic-alert-count\n        equals: 0\n") || strings.Contains(string(encoded), "min") || strings.Contains(string(encoded), "within") {
		t.Fatalf("legacy encoding changed:\n%s", encoded)
	}
}

func TestDecodeCompilesMatchRegexOnce(t *testing.T) {
	document, err := scenario.Decode(strings.NewReader(withPositiveAssertion(`      - {kind: synthetic-alert-count, equals: 1, match: {field: status, regex: "^fir"}}`)))
	if err != nil {
		t.Fatal(err)
	}
	if m := document.Cases[0].Assertions[0].Match; m.Pattern == nil || !m.Matches("firing") || m.Matches("resolved") {
		t.Fatalf("match=%+v", m)
	}
}
