// Package historyqual qualifies ordinary History lifecycles through recorded ingress.
// It does not grant native admission authority or database write access.
package historyqual

import (
	"encoding/json"
	"fmt"
	"reflect"
	"regexp"
	"strconv"
	"time"
)

const Format = "corrtest-history-lifecycle-v1"

// Plan is a closed generated schedule; Validate rejects hand-edited requests.
type Plan struct {
	FixtureHoldSeconds int       `json:"fixtureHoldSeconds,omitempty"`
	FanInKeys          int       `json:"fanInKeys,omitempty"`
	Format             string    `json:"format"`
	RunID              string    `json:"runId"`
	Target             string    `json:"target"`
	Start              time.Time `json:"start"`
	Repeats            int       `json:"repeats"`
	Spacing            int       `json:"spacingSeconds"`
	Validity           int       `json:"validitySeconds"`
	Events             []Event   `json:"events"`
}

type Event struct {
	Severity string `json:"severity,omitempty"`
	ID       string `json:"id"`
	Case     string `json:"case"`
	Source   string `json:"source"`
	Mode     string `json:"mode"`
	Clear    bool   `json:"clear"`
	Send     int    `json:"sendOffsetSeconds"`
	At       int    `json:"eventOffsetSeconds"`
	End      int    `json:"endOffsetSeconds"`
	Uptime   *int64 `json:"uptime"`
}

type Request struct {
	Labels      map[string]string `json:"labels"`
	Annotations map[string]string `json:"annotations"`
	StartsAt    time.Time         `json:"startsAt"`
	EndsAt      time.Time         `json:"endsAt"`
}

var safeID = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

func Compile(runID, target string, start time.Time, repeats, spacing, validity int) (Plan, error) {
	p := Plan{Format: Format, RunID: runID, Target: target, Start: start.UTC().Truncate(time.Second), Repeats: repeats, Spacing: spacing, Validity: validity}
	if !safeID.MatchString(runID) || !safeID.MatchString(target) || start.Year() < 2000 || start.Year() > 2100 || repeats < 2 || repeats > 100 || spacing < 3 || spacing > 120 || validity < 1 || validity > spacing-2 {
		return Plan{}, fmt.Errorf("invalid bounded History qualification plan")
	}
	for i := 0; i < repeats; i++ {
		up := int64(1000 + i*spacing*100)
		p.Events = append(p.Events, Event{ID: fmt.Sprintf("compatible-%03d", i), Case: "compatible", Source: "clear", Mode: "trap_clear", Clear: true, Send: i * spacing, At: i * spacing, End: i*spacing + validity, Uptime: &up})
	}

	base := repeats*spacing + spacing
	addCase := func(name string, events []Event) {
		last := 0
		for i, event := range events {
			event.ID = fmt.Sprintf("%s-%03d", name, i)
			event.Case = name
			if event.Mode == "" {
				event.Mode = "trap_clear"
			}
			if event.End == 0 {
				event.End = event.Send + validity
			}
			last = max(last, event.Send, event.End)
			event.Send += base
			event.At += base
			event.End += base
			p.Events = append(p.Events, event)
		}
		base += last + spacing
	}
	uptime := func(value int64) *int64 { return &value }
	addCase("reboot", []Event{
		{Source: "clear", Clear: true, At: 10, Send: 10, Uptime: uptime(1000)},
		{Source: "clear", Clear: true, At: 10 + spacing, Send: 10 + spacing, Uptime: uptime(10)},
		{Source: "problem", At: 5, Send: 10 + 2*spacing, Uptime: uptime(900)},
		{Source: "problem", At: 10 + 3*spacing, Send: 10 + 3*spacing, Uptime: uptime(20)},
	})
	addCase("delayed", []Event{
		{Source: "clear", Clear: true, At: 10, Send: 10, Uptime: uptime(1000)},
		{Source: "problem", At: 5, Send: 10 + spacing, Uptime: uptime(900)},
		{Source: "problem", At: 10 + 2*spacing, Send: 10 + 2*spacing, Uptime: uptime(1100)},
	})
	for _, mode := range []string{"trap_clear", "manual"} {
		name := "guarded-trap"
		if mode == "manual" {
			name = "guarded-manual"
		}
		events := make([]Event, 0, repeats)
		for i := 0; i < repeats; i++ {
			events = append(events, Event{Source: "problem", Mode: mode, At: i * spacing, Send: i * spacing, Uptime: uptime(int64(1000 + i))})
		}
		addCase(name, events)
	}
	addCase("receipt-echo", []Event{
		{Source: "clear", Clear: true, At: 0, Send: 0, End: 2 * spacing, Uptime: uptime(1000)},
		{Source: "clear", Clear: true, At: 0, Send: spacing, End: 2 * spacing, Uptime: uptime(1000)},
	})
	addCase("stale-echo", []Event{
		{Source: "problem", At: 0, Send: 0, End: 3 * spacing, Uptime: uptime(900)},
		{Source: "clear", Clear: true, At: spacing, Send: spacing, Uptime: uptime(1000)},
		{Source: "problem", At: 0, Send: 2 * spacing, End: 3 * spacing, Uptime: uptime(900)},
	})
	addCase("interrupted", []Event{
		{Source: "clear", Clear: true, At: 0, Send: 0, Uptime: uptime(1000)},
		{Source: "problem", At: spacing, Send: spacing, End: 3 * spacing, Uptime: uptime(1100)},
		{Source: "clear", Clear: true, At: 2 * spacing, Send: 2 * spacing, Uptime: uptime(1200)},
	})
	addCase("older-clear", []Event{
		{Source: "clear", Clear: true, At: 10, Send: 10, Uptime: uptime(1000)},
		{Source: "clear", Clear: true, At: 5, Send: 10 + spacing, Uptime: uptime(900)},
	})
	addCase("equal-clock", []Event{
		{Source: "clear", Clear: true, At: 0, Send: 0, Uptime: uptime(1000)},
		{Source: "clear", Clear: true, At: spacing, Send: spacing, Uptime: uptime(1000)},
	})
	addCase("unknown-clock", []Event{
		{Source: "clear", Clear: true, At: 0, Send: 0},
		{Source: "clear", Clear: true, At: spacing, Send: spacing},
		{Source: "clear", Clear: true, At: 2 * spacing, Send: 2 * spacing, Uptime: uptime(1000)},
	})
	if base > 21600 {
		return Plan{}, fmt.Errorf("qualification exceeds six-hour bound")
	}
	return p, nil
}

func (p Plan) Validate() error {
	expected, err := Compile(p.RunID, p.Target, p.Start, p.Repeats, p.Spacing, p.Validity)
	if p.Format == FanInFormat {
		expected, err = compileFanIn(p.RunID, p.Target, p.Start, p.FanInKeys, p.Repeats, p.FixtureHoldSeconds)
	}
	if p.Format == GuardFormat {
		expected, err = CompileGuards(p.RunID, p.Target, p.Start)
	}
	if err != nil {
		return err
	}
	if !reflect.DeepEqual(p, expected) {
		return fmt.Errorf("qualification manifest differs from generated schedule")
	}
	return nil
}

func (e Event) Request(p Plan) Request {
	labels := map[string]string{"alertname": "CORRTEST_HISTORY_" + p.RunID + "_" + e.Case, "oscar_test_run_id": p.RunID, "oscar_test_harness": "history-qualify", "oscar_test_event_id": p.RunID + "-" + e.Case + "-" + e.Source, "correlation_key": "ct-history:" + p.RunID + ":" + e.Case, "resolution_mode": e.Mode, "severity": "major"}
	if p.Format == FanInFormat {
		labels["severity"] = e.Severity
	}
	if e.Clear {
		labels["is_resolution"] = "true"
		labels["severity"] = "info"
	}
	if p.Format == GuardFormat {
		labels["severity"] = e.Severity
		if e.Case == "older-clear" && e.Uptime != nil {
			labels["alert_type"] = "snmp"
			labels["sysuptimeinstance"] = strconv.FormatInt(*e.Uptime, 10)
		}
	}
	annotations := map[string]string{"summary": "CorrTest owned History lifecycle qualification"}
	if e.Uptime != nil {
		raw, _ := json.Marshal(map[string]string{"sysuptimeinstance": strconv.FormatInt(*e.Uptime, 10)})
		annotations["oscar_trap_dynamic_labels"] = string(raw)
	}
	return Request{Labels: labels, Annotations: annotations, StartsAt: p.Start.Add(time.Duration(e.At) * time.Second), EndsAt: p.Start.Add(time.Duration(e.End) * time.Second)}
}
