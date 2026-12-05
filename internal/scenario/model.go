// Package scenario defines declarative, network-free correlation test inputs.
package scenario

import (
	"regexp"
	"time"
)

// Scenario is a closed, typed correlation scenario compiled before target mutation.
type Scenario struct {
	APIVersion  string        `json:"apiVersion" yaml:"apiVersion"`
	Kind        string        `json:"kind" yaml:"kind"`
	Name        string        `json:"name" yaml:"name"`
	Suite       string        `json:"suite" yaml:"suite"`
	InputPath   string        `json:"inputPath,omitempty" yaml:"inputPath,omitempty"`
	Pattern     string        `json:"pattern" yaml:"pattern"`
	MaxDuration time.Duration `json:"maxDuration" yaml:"maxDuration"`
	Cases       []Case        `json:"cases" yaml:"cases"`
}

// Case declares stimuli and a typed expected outcome.
type Case struct {
	Control              string            `json:"control,omitempty" yaml:"control,omitempty"`
	Name                 string            `json:"name" yaml:"name"`
	Code                 string            `json:"code" yaml:"code"`
	Polarity             string            `json:"polarity" yaml:"polarity"`
	Role                 string            `json:"role" yaml:"role"`
	Repeat               int               `json:"repeat" yaml:"repeat"`
	Window               time.Duration     `json:"window" yaml:"window"`
	GroupBy              []string          `json:"groupBy" yaml:"groupBy"`
	Labels               map[string]string `json:"labels,omitempty" yaml:"labels,omitempty"`
	SuppressForNotifiers []string          `json:"suppressForNotifiers,omitempty" yaml:"suppressForNotifiers,omitempty"`
	TagForNotifiers      []string          `json:"tagForNotifiers,omitempty" yaml:"tagForNotifiers,omitempty"`
	Assertions           []Assertion       `json:"assertions" yaml:"assertions"`
	Checkpoints          []Checkpoint      `json:"checkpoints,omitempty" yaml:"checkpoints,omitempty"`
	Events               []Event           `json:"events,omitempty" yaml:"events,omitempty"`
	// ObservationWindow is a campaign-only minimum observation (not part of the
	// document schema): ticketed set B cases wait out OSCAR's ticket hold.
	ObservationWindow time.Duration `json:"-" yaml:"-"`
	// Campaign-only controlled PDI ticket on the synthetic parent.
	ParentTicket bool `json:"-" yaml:"-"`
}

// Event is one deterministic alert occurrence. Varying labels are explicit
// because they intentionally affect OSCAR fingerprints.
type Event struct {
	Role   string            `json:"role" yaml:"role"`
	Source string            `json:"source,omitempty" yaml:"source,omitempty"`
	Status string            `json:"status" yaml:"status"`
	Labels map[string]string `json:"labels,omitempty" yaml:"labels,omitempty"`
	Delay  time.Duration     `json:"delay,omitempty" yaml:"delay,omitempty"`
}

// Assertion is intentionally non-executable and closed by kind.
type Assertion struct {
	Kind    string `json:"kind" yaml:"kind"`
	Outcome string `json:"outcome,omitempty" yaml:"outcome,omitempty"`
	Equals  int    `json:"equals" yaml:"equals"`
	// Min and Max replace Equals with an inclusive count range; either may be omitted.
	Min *int `json:"min,omitempty" yaml:"min,omitempty"`
	Max *int `json:"max,omitempty" yaml:"max,omitempty"`
	// Within limits the latency from the first injected stimulus to the earliest counted record.
	Within time.Duration `json:"within,omitempty" yaml:"within,omitempty"`
	// Match requires every counted record to carry a matching field value.
	Match *FieldMatch `json:"match,omitempty" yaml:"match,omitempty"`
}

// FieldMatch compares one field of each counted record by equality or regex.
type FieldMatch struct {
	Field  string `json:"field" yaml:"field"`
	Equals string `json:"equals,omitempty" yaml:"equals,omitempty"`
	Regex  string `json:"regex,omitempty" yaml:"regex,omitempty"`
	// Pattern caches the compiled Regex; the decoder sets it.
	Pattern *regexp.Regexp `json:"-" yaml:"-"`
}

// Matches compares one actual value. An invalid regex never matches.
func (m FieldMatch) Matches(actual string) bool {
	if m.Regex == "" {
		return actual == m.Equals
	}
	pattern := m.Pattern
	if pattern == nil {
		var err error
		if pattern, err = regexp.Compile(m.Regex); err != nil {
			return false
		}
	}
	return pattern.MatchString(actual)
}

// Ranged reports whether the assertion uses min/max instead of an exact count.
func (a Assertion) Ranged() bool { return a.Min != nil || a.Max != nil }

// Bounds returns the inclusive count range; an omitted max is unbounded (-1).
func (a Assertion) Bounds() (int, int) {
	if !a.Ranged() {
		return a.Equals, a.Equals
	}
	low, high := 0, -1
	if a.Min != nil {
		low = *a.Min
	}
	if a.Max != nil {
		high = *a.Max
	}
	return low, high
}

// IdentityKey distinguishes named children without changing legacy role-based resolution.
func (e Event) IdentityKey() string { return e.Role + "\x00" + e.Source }

// Checkpoint observes only the accepted prefix before subsequent stimuli.
type Checkpoint struct {
	Name       string        `json:"name" yaml:"name"`
	AfterEvent int           `json:"afterEvent" yaml:"afterEvent"`
	Window     time.Duration `json:"window" yaml:"window"`
	Assertions []Assertion   `json:"assertions" yaml:"assertions"`
}
