package historyqual_test

import (
	"encoding/json"
	"github.com/cmetech/oscar-corrtest/internal/historyqual"
	"reflect"
	"testing"
	"time"
)

// AC-1/2: fresh repeats preserve identity, independently carry device time,
// and do not overlap native activity intervals.
func TestCompatibleClearPlanPreservesIdentityWithFreshIntervals(t *testing.T) {
	start := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	p, err := historyqual.Compile("run_419", "lab", start, 3, 15, 10)
	if err != nil {
		t.Fatal(err)
	}
	var prior historyqual.Event
	found := 0
	for _, e := range p.Events {
		if e.Case != "compatible" {
			continue
		}
		request := e.Request(p)
		if found > 0 {
			if !reflect.DeepEqual(prior.Request(p).Labels, request.Labels) {
				t.Fatal("repeat changed native identity")
			}
			if !request.StartsAt.After(prior.Request(p).EndsAt) {
				t.Fatal("native intervals overlap")
			}
		}
		var metadata map[string]string
		if err := json.Unmarshal([]byte(request.Annotations["oscar_trap_dynamic_labels"]), &metadata); err != nil || metadata["sysuptimeinstance"] == "" {
			t.Fatal("missing recognized device-clock annotation")
		}
		if _, ok := request.Labels["sysuptimeinstance"]; ok {
			t.Fatal("uptime leaked into native identity")
		}
		prior = e
		found++
	}
	if found != 3 {
		t.Fatalf("got %d fresh clears", found)
	}
	if err := p.Validate(); err != nil {
		t.Fatal(err)
	}
	p.Events[0].Source = "foreign"
	if p.Validate() == nil {
		t.Fatal("tampered generated plan accepted")
	}
}

// AC-1/3: source time can precede arrival without changing a problem's identity.
func TestLateProblemAndRebootPlansRetainIndependentClockEvidence(t *testing.T) {
	p, err := historyqual.Compile("run_419", "lab", time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC), 3, 15, 10)
	if err != nil {
		t.Fatal(err)
	}
	groups := map[string][]historyqual.Event{}
	for _, e := range p.Events {
		groups[e.Case] = append(groups[e.Case], e)
	}
	reboot := groups["reboot"]
	if len(reboot) != 4 {
		t.Fatalf("reboot scenario needs old clear, reboot clear, delayed problem, genuine refire: %#v", reboot)
	}
	if *reboot[0].Uptime != 1000 || *reboot[1].Uptime != 10 || *reboot[2].Uptime != 900 {
		t.Fatal("changed reboot counterexample")
	}
	if reboot[2].At >= reboot[0].At || reboot[2].Send <= reboot[1].Send {
		t.Fatal("delayed problem did not arrive after both clears with older event time")
	}
	if reboot[3].At <= reboot[1].At+1 {
		t.Fatal("refire falls inside one-second slack")
	}
	if reflect.DeepEqual(reboot[0].Request(p).Labels, reboot[2].Request(p).Labels) {
		t.Fatal("problem reused clear native identity")
	}
	for _, name := range []string{"guarded-trap", "guarded-manual", "receipt-echo", "stale-echo", "interrupted", "older-clear", "unknown-clock"} {
		if len(groups[name]) == 0 {
			t.Fatalf("missing required case %s", name)
		}
	}
}

func TestCompileNormalizesAnchorToDatabaseRepresentableWholeSecond(t *testing.T) {
	start := time.Date(2026, 12, 1, 12, 0, 0, 123456789, time.UTC)
	p, err := historyqual.Compile("run419", "lab", start, 2, 15, 10)
	if err != nil {
		t.Fatal(err)
	}
	if p.Start.Nanosecond() != 0 {
		t.Fatal("subsecond identity cannot round-trip through History", p.Start)
	}
	if err := p.Validate(); err != nil {
		t.Fatal(err)
	}
}

func TestEqualUptimeCaseHasFreshWallTimesAndStableDeviceClock(t *testing.T) {
	p, _ := historyqual.Compile("run419", "lab", time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC), 2, 15, 10)
	var events []historyqual.Event
	for _, e := range p.Events {
		if e.Case == "equal-clock" {
			events = append(events, e)
		}
	}
	if len(events) != 2 {
		t.Fatal("missing equal uptime control")
	}
	if *events[0].Uptime != *events[1].Uptime || events[1].At <= events[0].End {
		t.Fatal(events)
	}
}
