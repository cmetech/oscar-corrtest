package scenario

import (
	"bytes"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"reflect"
	"slices"
	"strings"
	"time"

	"gopkg.in/yaml.v3"

	corr "github.com/cmetech/oscar-corrtest/internal/scenario"
)

// Campaign scenario files (OSC-490): one kind with optional closed sections,
// setup steps, lanes, check steps and teardown. Field names are the json tags;
// enum and required tags drive both validation and the generated JSON Schema.
const (
	FileAPIVersion = corr.APIVersion
	FileKind       = "CampaignScenario"
)

// File is the wire form of a campaign scenario.
type File struct {
	APIVersion string         `json:"apiVersion" required:"true" enum:"corrtest.oscar/v1alpha1"`
	Kind       string         `json:"kind" required:"true" enum:"CampaignScenario"`
	ID         string         `json:"id" required:"true"`
	Version    string         `json:"version" required:"true"`
	Custom     bool           `json:"custom,omitempty"`
	Seed       int64          `json:"seed,omitempty"`
	Phases     []Phase        `json:"phases" required:"true"`
	Setup      []Step         `json:"setup,omitempty"`
	Lanes      *Lanes         `json:"lanes,omitempty"`
	Checks     []Step         `json:"checks,omitempty"`
	Teardown   []Step         `json:"teardown,omitempty"`
	Limits     Limits         `json:"limits,omitempty"`
	Precheck   PrecheckLimits `json:"precheck,omitempty"`
}

// Step is a setup, check or teardown step. Step bodies and their execution
// belong to the step executor (OSC-492); this is the closed skeleton.
type Step struct {
	Name string `json:"name" required:"true"`
	Type string `json:"type" required:"true"`
	// Effect is the step's scope on the target (OSC-494): owned objects
	// matched by the run's own labels, or a global setting. An api-call step
	// without one counts as global.
	Effect string `json:"effect,omitempty" enum:"owned,global"`
}

// Lanes are the load and functional lanes that run concurrently between setup
// and the checks; an absent lane does not run.
type Lanes struct {
	Baseline       *BaselineSpec       `json:"baseline,omitempty"`
	Correlation    *CorrelationSpec    `json:"correlation,omitempty"`
	Resend         *ResendLane         `json:"resend,omitempty"`
	FrontOffice    *FrontOfficeSpec    `json:"frontOffice,omitempty"`
	Standing       *StandingSpec       `json:"standing,omitempty"`
	Breaker        *BreakerSpec        `json:"breaker,omitempty"`
	DeadTarget     *DeadTargetSpec     `json:"deadTarget,omitempty"`
	Fingerprint    *FingerprintSpec    `json:"fingerprint,omitempty"`
	Tasks          *TaskExecSpec       `json:"tasks,omitempty"`
	Report         *ReportSpec         `json:"report,omitempty"`
	Maintenance    *MaintenanceSpec    `json:"maintenance,omitempty"`
	Receivers      *ReceiversSpec      `json:"receivers,omitempty"`
	NativeWorkload *NativeWorkloadSpec `json:"nativeWorkload,omitempty"`
	Pacing         *Pacing             `json:"pacing,omitempty"`
}

// ResendLane is the resend cohorts: Policies re-delivered every Redelivery
// until Until (Scenario.Resend, Redelivery, ResendUntil).
type ResendLane struct {
	Policies   []PolicySpec  `json:"policies,omitempty"`
	Redelivery time.Duration `json:"redelivery,omitempty"`
	Until      time.Duration `json:"until,omitempty"`
}

// Pacing is the controller pacing of the lanes (Scenario.Paced, LoadEnd,
// OfferedRate, OfferedSpikeRate, SmoothCorrelationOffers).
type Pacing struct {
	Paced                   bool          `json:"paced,omitempty"`
	LoadEnd                 time.Duration `json:"loadEnd,omitempty"`
	OfferedRate             float64       `json:"offeredRate,omitempty"`
	OfferedSpikeRate        float64       `json:"offeredSpikeRate,omitempty"`
	SmoothCorrelationOffers bool          `json:"smoothCorrelationOffers,omitempty"`
}

// Scenario is the evaluated campaign scenario the engine runs.
func (f File) Scenario() Scenario {
	s := Scenario{ID: f.ID, Version: f.Version, Custom: f.Custom, Seed: f.Seed, Phases: f.Phases, Limits: f.Limits, Precheck: f.Precheck}
	l := f.Lanes
	if l == nil {
		return s
	}
	s.Standing, s.Breaker, s.DeadTarget, s.Fingerprint = l.Standing, l.Breaker, l.DeadTarget, l.Fingerprint
	s.Tasks, s.Report, s.Maintenance, s.Receivers, s.NativeWorkload = l.Tasks, l.Report, l.Maintenance, l.Receivers, l.NativeWorkload
	if l.Baseline != nil {
		s.Baseline = *l.Baseline
	}
	if l.Correlation != nil {
		s.Correlation = *l.Correlation
	}
	if l.FrontOffice != nil {
		s.FrontOffice = *l.FrontOffice
	}
	if r := l.Resend; r != nil {
		s.Resend, s.Redelivery, s.ResendUntil = r.Policies, r.Redelivery, r.Until
	}
	if p := l.Pacing; p != nil {
		s.Paced, s.LoadEnd, s.OfferedRate, s.OfferedSpikeRate, s.SmoothCorrelationOffers = p.Paced, p.LoadEnd, p.OfferedRate, p.OfferedSpikeRate, p.SmoothCorrelationOffers
	}
	return s
}

// DecodeFile reads a campaign scenario file (YAML, or JSON), rejecting
// unknown fields and invalid values with the field's path.
func DecodeFile(r io.Reader) (File, error) {
	var raw, extra any
	yd := yaml.NewDecoder(r)
	if err := yd.Decode(&raw); err != nil {
		return File{}, fmt.Errorf("campaign scenario: %w", err)
	}
	if err := yd.Decode(&extra); !errors.Is(err, io.EOF) {
		return File{}, errors.New("campaign scenario: a file holds one YAML document")
	}
	norm, err := normalize(raw, reflect.TypeFor[File](), "")
	if err != nil {
		return File{}, fmt.Errorf("campaign scenario: %w", err)
	}
	b, err := json.Marshal(norm)
	if err != nil {
		return File{}, fmt.Errorf("campaign scenario: %w", err)
	}
	var f File
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&f); err != nil {
		return File{}, fmt.Errorf("campaign scenario: %w", err)
	}
	if err := f.Validate(); err != nil {
		return File{}, fmt.Errorf("campaign scenario: %w", err)
	}
	return f, nil
}

// fieldInfo is a struct field's wire name and constraints.
func fieldInfo(sf reflect.StructField) (name string, omitempty, required bool, enum []string) {
	tag := strings.Split(sf.Tag.Get("json"), ",")
	if e := sf.Tag.Get("enum"); e != "" {
		enum = strings.Split(e, ",")
	}
	return tag[0], slices.Contains(tag[1:], "omitempty"), sf.Tag.Get("required") == "true", enum
}

func join(path, name string) string {
	if path == "" {
		return name
	}
	return path + "." + name
}

// normalize checks a decoded YAML value against the Go type t (closed
// objects, enums, required fields, durations as Go duration strings) and
// converts durations to nanoseconds for encoding/json.
func normalize(v any, t reflect.Type, path string) (any, error) {
	where := path
	if where == "" {
		where = "document"
	}
	switch {
	case t == durType:
		s, ok := v.(string)
		if !ok {
			return nil, fmt.Errorf("%s: want a duration string such as \"90s\" or \"2m30s\"", where)
		}
		d, err := time.ParseDuration(s)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", where, err)
		}
		return int64(d), nil
	case t.Kind() == reflect.Pointer:
		return normalize(v, t.Elem(), path)
	case t.Kind() == reflect.Struct:
		m, ok := v.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("%s: want an object", where)
		}
		out := map[string]any{}
		known := map[string]bool{}
		for i := range t.NumField() {
			sf := t.Field(i)
			name, _, required, enum := fieldInfo(sf)
			known[name] = true
			val, present := m[name]
			if !present {
				if required {
					return nil, fmt.Errorf("%s: required", join(path, name))
				}
				continue
			}
			if err := checkEnum(val, enum, join(path, name)); err != nil {
				return nil, err
			}
			n, err := normalize(val, sf.Type, join(path, name))
			if err != nil {
				return nil, err
			}
			out[name] = n
		}
		for k := range m {
			if !known[k] {
				return nil, fmt.Errorf("%s: unknown field", join(path, k))
			}
		}
		return out, nil
	case t.Kind() == reflect.Slice:
		items, ok := v.([]any)
		if !ok {
			return nil, fmt.Errorf("%s: want a list", where)
		}
		out := make([]any, len(items))
		for i, item := range items {
			n, err := normalize(item, t.Elem(), fmt.Sprintf("%s[%d]", path, i))
			if err != nil {
				return nil, err
			}
			out[i] = n
		}
		return out, nil
	case t.Kind() == reflect.Map:
		m, ok := v.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("%s: want an object", where)
		}
		out := map[string]any{}
		for k, item := range m {
			n, err := normalize(item, t.Elem(), join(path, k))
			if err != nil {
				return nil, err
			}
			out[k] = n
		}
		return out, nil
	}
	return v, nil // scalars: encoding/json rejects a wrong type, naming the field
}

func checkEnum(v any, enum []string, path string) error {
	if enum == nil {
		return nil
	}
	values, list := v.([]any)
	if !list {
		values = []any{v}
	}
	for i, x := range values {
		if s, ok := x.(string); !ok || !slices.Contains(enum, s) {
			p := path
			if list {
				p = fmt.Sprintf("%s[%d]", path, i)
			}
			return fmt.Errorf("%s: %v is not one of %s", p, x, strings.Join(enum, ", "))
		}
	}
	return nil
}

// Validate checks the semantics a closed schema cannot express.
func (f File) Validate() error {
	var errs []error
	bad := func(path, format string, args ...any) {
		errs = append(errs, fmt.Errorf("%s: "+format, append([]any{path}, args...)...))
	}
	if f.ID == "" {
		bad("id", "must not be empty")
	}
	if f.Version == "" {
		bad("version", "must not be empty")
	}
	if len(f.Phases) == 0 {
		bad("phases", "needs at least one phase")
	}
	seen := map[string]bool{}
	drain := false
	for i, p := range f.Phases {
		path := fmt.Sprintf("phases[%d]", i)
		switch {
		case p.Name == "":
			bad(path+".name", "must not be empty")
		case seen[p.Name]:
			bad(path+".name", "duplicate phase %q", p.Name)
		}
		seen[p.Name], drain = true, drain || p.Name == "drain"
		if p.Start < 0 && p.Name != "preflight" {
			bad(path+".start", "must not be negative (only preflight runs before T0)")
		}
		if p.End < p.Start {
			bad(path+".end", "ends before it starts")
		}
	}
	if len(f.Phases) > 0 && !drain {
		bad("phases", "needs a drain phase")
	}
	steps := 0
	for _, sec := range []struct {
		name  string
		steps []Step
	}{{"setup", f.Setup}, {"checks", f.Checks}, {"teardown", f.Teardown}} {
		for i, st := range sec.steps {
			steps++
			if st.Name == "" {
				bad(fmt.Sprintf("%s[%d].name", sec.name, i), "must not be empty")
			}
			if st.Type == "" {
				bad(fmt.Sprintf("%s[%d].type", sec.name, i), "must not be empty")
			}
		}
	}
	if (f.Lanes == nil || *f.Lanes == Lanes{}) && steps == 0 {
		bad("lanes", "a scenario needs lanes or steps")
	}
	if l := f.Lanes; l != nil {
		if b := l.Baseline; b != nil {
			if b.Rate < 0 {
				bad("lanes.baseline.rate", "must not be negative")
			}
			if b.UniqueRatio < 0 || b.UniqueRatio > 1 {
				bad("lanes.baseline.uniqueRatio", "must be between 0 and 1")
			}
			for k, w := range b.Severity {
				if w < 0 {
					bad("lanes.baseline.severity."+k, "must not be negative")
				}
			}
		}
		if c := l.Correlation; c != nil {
			for set, refs := range map[string][]CaseRef{"setA": c.SetA, "setB": c.SetB} {
				for i, ref := range refs {
					if _, err := ref.Document(); err != nil {
						bad(fmt.Sprintf("lanes.correlation.%s[%d]", set, i), "%v", err)
					}
				}
			}
		}
		if r := l.Resend; r != nil {
			if r.Redelivery < 0 {
				bad("lanes.resend.redelivery", "must not be negative")
			}
			keys := map[string]bool{}
			for i, p := range r.Policies {
				path := fmt.Sprintf("lanes.resend.policies[%d]", i)
				if p.Key == "" || keys[p.Key] {
					bad(path+".key", "must be unique and not empty")
				}
				keys[p.Key] = true
				if p.Cohort < 0 {
					bad(path+".cohort", "must not be negative")
				}
				if p.Interval < 0 || (p.Interval == 0 && p.Mode != "occurrences") {
					bad(path+".interval", "must be positive for mode %s", p.Mode)
				}
				if p.MaxResends != nil && *p.MaxResends < 0 {
					bad(path+".maxResends", "must not be negative")
				}
			}
		}
	}
	return errors.Join(errs...)
}

// Document resolves the reference to its correlation scenario document.
func (c CaseRef) Document() (corr.Scenario, error) {
	if c.Level == "builtin" {
		for _, b := range corr.AllBuiltins() {
			if b.Pattern == c.Pattern {
				return corr.Builtin(c.Pattern), nil
			}
		}
		return corr.Scenario{}, fmt.Errorf("no built-in correlation pattern %q", c.Pattern)
	}
	ex, ok := corr.LookupExample(c.Pattern, c.Level)
	if !ok {
		return corr.Scenario{}, fmt.Errorf("no example %s:%s", c.Pattern, c.Level)
	}
	return ex.Scenario, nil
}

//go:embed builtin/*.yaml
var builtinFiles embed.FS

// BuiltinFile loads the shipped file of built-in "id@version".
func BuiltinFile(ref string) (Scenario, error) {
	raw, err := builtinFiles.ReadFile("builtin/" + ref + ".yaml")
	if err != nil {
		return Scenario{}, err
	}
	f, err := DecodeFile(bytes.NewReader(raw))
	if err != nil {
		return Scenario{}, fmt.Errorf("%s: %w", ref, err)
	}
	return f.Scenario(), nil
}

// BuiltinFileRefs lists the "id@version" of every shipped file.
func BuiltinFileRefs() []string {
	names, _ := fs.Glob(builtinFiles, "builtin/*.yaml")
	for i, n := range names {
		names[i] = strings.TrimSuffix(strings.TrimPrefix(n, "builtin/"), ".yaml")
	}
	return names
}

// ResolvedDocuments is the correlation document each lane reference resolves
// to, keyed "setA[0]"; a saved version stores it so later runs can prove the
// references still mean what they meant when saved.
func (f File) ResolvedDocuments() (map[string]corr.Scenario, error) {
	out := map[string]corr.Scenario{}
	if f.Lanes == nil || f.Lanes.Correlation == nil {
		return out, nil
	}
	for set, refs := range map[string][]CaseRef{"setA": f.Lanes.Correlation.SetA, "setB": f.Lanes.Correlation.SetB} {
		for i, ref := range refs {
			doc, err := ref.Document()
			if err != nil {
				return nil, err
			}
			out[fmt.Sprintf("%s[%d]", set, i)] = doc
		}
	}
	return out, nil
}
