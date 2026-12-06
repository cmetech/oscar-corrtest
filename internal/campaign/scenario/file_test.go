package scenario

import (
	"bytes"
	"encoding/json"
	"flag"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"gopkg.in/yaml.v3"

	corr "github.com/cmetech/oscar-corrtest/internal/scenario"
)

var updateFiles = flag.Bool("update-files", false, "write builtin/*.yaml from the Go built-ins")

// fileOf is the File form of an evaluated Scenario (the inverse of File.Scenario).
func fileOf(s Scenario) File {
	l := Lanes{Standing: s.Standing, Breaker: s.Breaker, DeadTarget: s.DeadTarget, Fingerprint: s.Fingerprint, Tasks: s.Tasks,
		Report: s.Report, Maintenance: s.Maintenance, Receivers: s.Receivers, NativeWorkload: s.NativeWorkload}
	if !reflect.ValueOf(s.Baseline).IsZero() {
		l.Baseline = &s.Baseline
	}
	if !reflect.ValueOf(s.Correlation).IsZero() {
		l.Correlation = &s.Correlation
	}
	if s.FrontOffice != (FrontOfficeSpec{}) {
		l.FrontOffice = &s.FrontOffice
	}
	if r := (ResendLane{s.Resend, s.Redelivery, s.ResendUntil}); !reflect.ValueOf(r).IsZero() {
		l.Resend = &r
	}
	if p := (Pacing{s.Paced, s.LoadEnd, s.OfferedRate, s.OfferedSpikeRate, s.SmoothCorrelationOffers}); p != (Pacing{}) {
		l.Pacing = &p
	}
	return File{APIVersion: FileAPIVersion, Kind: FileKind, ID: s.ID, Version: s.Version, Custom: s.Custom, Seed: s.Seed,
		Phases: s.Phases, Lanes: &l, Limits: s.Limits, Precheck: s.Precheck}
}

// yamlNode renders v in field order, durations as Go duration strings and
// zero values omitted (absent decodes to zero).
func yamlNode(v reflect.Value) *yaml.Node {
	scalar := func(tag, s string) *yaml.Node { return &yaml.Node{Kind: yaml.ScalarNode, Tag: tag, Value: s} }
	switch {
	case v.Type() == durType:
		return scalar("!!str", time.Duration(v.Int()).String())
	case v.Kind() == reflect.Pointer:
		return yamlNode(v.Elem())
	case v.Kind() == reflect.Struct:
		n := &yaml.Node{Kind: yaml.MappingNode}
		for i := range v.NumField() {
			if v.Field(i).IsZero() {
				continue
			}
			name, _, _, _ := fieldInfo(v.Type().Field(i))
			n.Content = append(n.Content, scalar("!!str", name), yamlNode(v.Field(i)))
		}
		return n
	case v.Kind() == reflect.Slice:
		n := &yaml.Node{Kind: yaml.SequenceNode}
		for i := range v.Len() {
			n.Content = append(n.Content, yamlNode(v.Index(i)))
		}
		return n
	case v.Kind() == reflect.Map:
		n := &yaml.Node{Kind: yaml.MappingNode}
		keys := v.MapKeys()
		sort.Slice(keys, func(i, j int) bool { return keys[i].String() < keys[j].String() })
		for _, k := range keys {
			n.Content = append(n.Content, scalar("!!str", k.String()), yamlNode(v.MapIndex(k)))
		}
		return n
	case v.Kind() == reflect.Float64:
		return scalar("", strconv.FormatFloat(v.Float(), 'g', -1, 64))
	case v.Kind() == reflect.Bool:
		return scalar("", strconv.FormatBool(v.Bool()))
	case v.CanInt():
		return scalar("", strconv.FormatInt(v.Int(), 10))
	}
	return scalar("!!str", v.String())
}

func encodeFile(t *testing.T, f File) []byte {
	t.Helper()
	var buf bytes.Buffer
	buf.WriteString("# Built-in campaign scenario " + f.ID + "@" + f.Version + ". Schema: docs/schema/campaign-scenario.schema.json\n")
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(yamlNode(reflect.ValueOf(f))); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func ref(s Scenario) string { return s.ID + "@" + s.Version }

func resolvedRefs(t *testing.T, s Scenario) []corr.Scenario {
	t.Helper()
	var docs []corr.Scenario
	for _, r := range slices.Concat(s.Correlation.SetA, s.Correlation.SetB) {
		d, err := r.Document()
		if err != nil {
			t.Fatal(err)
		}
		docs = append(docs, d)
	}
	return docs
}

// TestBuiltinFilesCoverEveryBuiltin (AC-2): one shipped file per selector of
// Builtins(), and no file without a selector.
func TestBuiltinFilesCoverEveryBuiltin(t *testing.T) {
	if *updateFiles {
		for _, s := range Builtins() {
			if err := os.WriteFile(filepath.Join("builtin", ref(s)+".yaml"), encodeFile(t, fileOf(s)), 0o644); err != nil { // #nosec G306 -- shipped scenario file
				t.Fatal(err)
			}
		}
	}
	var want []string
	for _, s := range Builtins() {
		want = append(want, ref(s))
	}
	if len(want) != 21 {
		t.Errorf("Builtins() has %d selectors, want 21 (f5cb83f)", len(want))
	}
	sort.Strings(want)
	if got := BuiltinFileRefs(); !slices.Equal(got, want) {
		t.Fatalf("shipped files %v, want one per built-in %v", got, want)
	}
}

// TestBuiltinFilesPreserveGoScenarios (AC-3): the file-loaded Scenario equals
// the Go one, with the same workload hash and resolved correlation documents.
func TestBuiltinFilesPreserveGoScenarios(t *testing.T) {
	for _, want := range Builtins() {
		t.Run(ref(want), func(t *testing.T) {
			got, err := BuiltinFile(ref(want))
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got, want) {
				t.Fatalf("file scenario differs from Go:\n got %+v\nwant %+v", got, want)
			}
			if got.Hash() != want.Hash() {
				t.Fatalf("hash %s, want %s", got.Hash(), want.Hash())
			}
			if !reflect.DeepEqual(resolvedRefs(t, got), resolvedRefs(t, want)) {
				t.Fatal("resolved correlation references differ")
			}
		})
	}
}

// TestPreservationFailsOnASectionChange (AC-3): changing only resend,
// maintenance, a correlation reference or controller pacing in a file is
// caught by the preservation comparison.
func TestPreservationFailsOnASectionChange(t *testing.T) {
	cases := []struct{ name, file, old, new string }{
		{"resend interval", "alerting-day@v1", "interval: 1m50s", "interval: 1m51s"},
		{"maintenance window", "alerting-day-3ps@v2", "for: 5m0s", "for: 6m0s"},
		{"correlation reference", "alerting-day-smoke@v1", "pattern: flood", "pattern: threshold"},
		{"controller pacing", "alerting-day@v4", "spikeRate: 2", "spikeRate: 3"},
		{"offered rate", "alerting-day-3ps@v1", "offeredRate: 3", "offeredRate: 4"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			raw, err := builtinFiles.ReadFile("builtin/" + c.file + ".yaml")
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Contains(raw, []byte(c.old)) {
				t.Fatalf("%s has no %q", c.file, c.old)
			}
			f, err := DecodeFile(bytes.NewReader(bytes.Replace(raw, []byte(c.old), []byte(c.new), 1)))
			if err != nil {
				t.Fatal(err)
			}
			want, _ := Lookup(c.file)
			if got := f.Scenario(); reflect.DeepEqual(got, want) && got.Hash() == want.Hash() &&
				reflect.DeepEqual(resolvedRefs(t, got), resolvedRefs(t, want)) {
				t.Fatal("preservation check passed a changed file")
			}
		})
	}
}

const minimalFile = `apiVersion: corrtest.oscar/v1alpha1
kind: CampaignScenario
id: tiny
version: v1
phases:
  - {name: baseline, start: 0s, end: 1m}
  - {name: drain, start: 1m, end: 2m}
lanes:
  baseline: {rate: 1, uniqueRatio: 0.5, poolSize: 10, instances: 2, severity: {warning: 1}, resolveAfter: 30s}
`

// TestDecodeFileAcceptsAndRejects (AC-1, AC-4): a valid file is accepted;
// unknown fields and invalid values are rejected naming the field.
func TestDecodeFileAcceptsAndRejects(t *testing.T) {
	f, err := DecodeFile(strings.NewReader(minimalFile))
	if err != nil {
		t.Fatal(err)
	}
	if s := f.Scenario(); s.Baseline.ResolveAfter != 30*time.Second || s.Phase("drain").End != 2*time.Minute {
		t.Fatalf("decoded %+v", s)
	}
	stepsOnly := strings.Replace(minimalFile, minimalFile[strings.Index(minimalFile, "lanes:"):], "checks:\n  - {name: probe, type: api-call, effect: owned, call: {method: POST, path: /api/v1/x, cleanup: {method: DELETE, path: /api/v1/x/1}}}\n", 1)
	if _, err := DecodeFile(strings.NewReader(stepsOnly)); err != nil {
		t.Fatalf("steps-only scenario: %v", err)
	}
	if _, err := DecodeFile(strings.NewReader(`{"apiVersion":"corrtest.oscar/v1alpha1","kind":"CampaignScenario","id":"j","version":"v1","phases":[{"name":"drain"}],"checks":[{"name":"a","type":"cleanup"}]}`)); err != nil {
		t.Fatalf("JSON scenario: %v", err)
	}
	withMon := strings.Replace(minimalFile, "lanes:\n", "monitors: {interval: 10s, limits: [{metric: cpu_pct, max: 90, severity: fail, window: 2}]}\nlanes:\n", 1)
	if f, err := DecodeFile(strings.NewReader(withMon)); err != nil {
		t.Fatalf("monitors: %v", err)
	} else if m := f.Scenario().Monitors; m == nil || m.Interval != 10*time.Second || m.Limits[0].Severity != "fail" {
		t.Fatalf("monitors decoded %+v", m)
	}
	tagged := strings.Replace(minimalFile, "lanes:\n", "tags: [delivery, tickets]\nlanes:\n", 1)
	if f, err := DecodeFile(strings.NewReader(tagged)); err != nil {
		t.Fatalf("tags: %v", err)
	} else if tags := f.Scenario().Tags; len(tags) != 2 || tags[1] != "tickets" {
		t.Fatalf("tags decoded %v", tags)
	}
	for _, c := range []struct{ name, old, new, want string }{
		{"unknown monitor severity", "lanes:\n", "monitors: {limits: [{metric: cpu_pct, max: 1, severity: page}]}\nlanes:\n", "severity"},
		{"unknown monitor metric", "lanes:\n", "monitors: {limits: [{metric: disk, max: 1}]}\nlanes:\n", "metric"},
		{"unknown top-level field", "id: tiny", "id: tiny\ncolour: red", "colour: unknown field"},
		{"unknown lane field", "poolSize: 10", "poolSize: 10, pool: 3", "lanes.baseline.pool: unknown field"},
		{"unknown lane", "lanes:\n", "lanes:\n  chaos: {}\n", "lanes.chaos: unknown field"},
		{"integer duration", "resolveAfter: 30s", "resolveAfter: 30", "lanes.baseline.resolveAfter: want a duration string"},
		{"bad duration", "resolveAfter: 30s", "resolveAfter: soon", "lanes.baseline.resolveAfter"},
		{"wrong kind", "kind: CampaignScenario", "kind: CorrelationScenario", "kind: CorrelationScenario is not one of CampaignScenario"},
		{"missing id", "id: tiny\n", "", "id: required"},
		{"ratio out of range", "uniqueRatio: 0.5", "uniqueRatio: 1.5", "lanes.baseline.uniqueRatio: must be between 0 and 1"},
		{"wrong scalar type", "poolSize: 10", "poolSize: ten", "poolSize"},
		{"unknown policy mode", "lanes:\n", "lanes:\n  resend: {policies: [{key: R1, action: notification, mode: sometimes}]}\n", "lanes.resend.policies[0].mode: sometimes is not one of time, occurrences, either"},
		{"unresolvable reference", "lanes:\n", "lanes:\n  correlation: {setA: [{pattern: nope, level: builtin}]}\n", `lanes.correlation.setA[0]: no built-in correlation pattern "nope"`},
		{"phase ends before start", "{name: baseline, start: 0s, end: 1m}", "{name: baseline, start: 2m, end: 1m}", "phases[0].end: ends before it starts"},
		{"negative phase start", "{name: baseline, start: 0s, end: 1m}", "{name: baseline, start: -1m, end: 1m}", "phases[0].start: must not be negative"},
		{"negative redelivery", "lanes:\n", "lanes:\n  resend: {redelivery: -1m}\n", "lanes.resend.redelivery: must not be negative"},
		{"zero policy interval", "lanes:\n", "lanes:\n  resend: {policies: [{key: R1, action: notification, mode: time, interval: 0s}]}\n", "lanes.resend.policies[0].interval: must be positive"},
		{"negative maxResends", "lanes:\n", "lanes:\n  resend: {policies: [{key: R1, action: notification, mode: time, interval: 1m, maxResends: -1}]}\n", "lanes.resend.policies[0].maxResends: must not be negative"},
		{"second YAML document", "lanes:\n", "lanes:\n  baseline: {rate: 1}\n---\nid: other\n", "one YAML document"},
		{"no drain", "name: drain", "name: tail", "phases: needs a drain phase"},
		{"step without type", "lanes:\n", "setup:\n  - {name: s}\nlanes:\n", "setup[0].type: required"},
		// OSC-492 AC-6 and AC-6a: api-call guards.
		{"api-call without cleanup (AC-6)", "lanes:\n", "setup:\n  - {name: c, type: api-call, effect: owned, call: {method: POST, path: /api/v1/x}}\nlanes:\n", "api-call needs a cleanup call"},
		{"api-call without effect (AC-6)", "lanes:\n", "setup:\n  - {name: c, type: api-call, call: {method: POST, path: /api/v1/x, cleanup: {method: DELETE, path: /api/v1/x}}}\nlanes:\n", "api-call needs an effect scope"},
		{"credential-producing without secrets (AC-6a)", "lanes:\n", "setup:\n  - {name: c, type: api-call, effect: owned, call: {method: POST, path: /api/v1/keys, credentialProducing: true, cleanup: {method: DELETE, path: /api/v1/keys/1}}}\nlanes:\n", "needs secretOutputs"},
		{"global api-call without prior", "lanes:\n", "setup:\n  - {name: c, type: api-call, effect: global, call: {method: PUT, path: /api/v1/settings/x, cleanup: {method: PUT, path: /api/v1/settings/x}}}\nlanes:\n", "needs prior"},
		{"unknown step type", "lanes:\n", "setup:\n  - {name: c, type: shell}\nlanes:\n", "is not one of"},
		{"neither lanes nor steps", minimalFile[strings.Index(minimalFile, "lanes:"):], "", "a scenario needs lanes or steps"},
		{"empty lanes and no steps", minimalFile[strings.Index(minimalFile, "lanes:"):], "lanes: {}\n", "a scenario needs lanes or steps"},
	} {
		t.Run(c.name, func(t *testing.T) {
			doc := strings.Replace(minimalFile, c.old, c.new, 1)
			if doc == minimalFile {
				t.Fatalf("case does not change the file")
			}
			_, err := DecodeFile(strings.NewReader(doc))
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("error %v, want it to contain %q", err, c.want)
			}
		})
	}
}

// TestCommittedFileSchemaMatchesGenerator (AC-5): the committed JSON Schema is
// the one generated from the Go File type, and every object in it is closed.
func TestCommittedFileSchemaMatchesGenerator(t *testing.T) {
	want, err := GenerateFileSchema()
	if err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile("../../../docs/schema/campaign-scenario.schema.json")
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(want, got) {
		t.Fatal("committed campaign scenario schema differs from generated schema; run go run ./cmd/generate-scenario-schema")
	}
	var doc map[string]any
	if err := json.Unmarshal(got, &doc); err != nil {
		t.Fatal(err)
	}
	objects := []map[string]any{doc}
	for _, d := range doc["$defs"].(map[string]any) {
		objects = append(objects, d.(map[string]any))
	}
	for _, o := range objects {
		if o["additionalProperties"] != false {
			t.Errorf("object %v is not closed", o["properties"])
		}
	}
}
