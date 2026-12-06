package scenario

import (
	"errors"
	"fmt"
	"strings"
)

// Step effect scopes (OSC-494, design D6).
const (
	EffectOwned  = "owned"
	EffectGlobal = "global"
)

// ErrGlobalOnSharedTarget refuses a run with a global effect on an OSCAR not
// marked disposable.
var ErrGlobalOnSharedTarget = errors.New("global effect on a target not marked disposable")

// Effects classifies a scenario's whole execution path for admission.
type Effects struct {
	// Exclusive runs take the target alone: lanes or any global effect.
	Exclusive bool
	// Global names each global-setting effect and its origin; Admit refuses
	// them on a target not marked disposable.
	Global []string
	// Path lists every execution-path origin with its classification, for
	// the admission record.
	Path []string
}

// Classifications of the execution paths that are not authored steps.
const (
	// Lane preparation (notifier isolation) changes OSCAR settings, so it takes
	// the target alone; it is journaled and restored by every teardown, so it
	// is admitted on any target (Corey, 2026-12-06: lane campaigns on
	// oscar.home.arpa stay exclusive and admitted).
	PathLanes = "lanes: notifier isolation (exclusive, journaled)"
	// Prechecks read the target; a precheck that enables the campaign sink
	// journals it and restores it at completion, as lane preparation does.
	PathPrechecks = "prechecks: reads, journaled sink enable"
	// Recovery restores mutations already in the journal, always allowed
	// whatever the target's disposable flag (AC-5a).
	PathRecovery = "recovery: restore journaled mutations (always allowed)"
)

// ClassifyEffects derives the effects of the whole execution path: lane
// preparation, prechecks, authored steps and recovery actions.
func ClassifyEffects(f File) Effects {
	e := Effects{Path: []string{PathPrechecks}}
	if f.Lanes != nil && *f.Lanes != (Lanes{}) {
		e.Exclusive = true
		e.Path = append(e.Path, PathLanes)
	}
	for _, sec := range []struct {
		name  string
		steps []Step
	}{{"setup", f.Setup}, {"checks", f.Checks}, {"teardown", f.Teardown}} {
		for _, st := range sec.steps {
			origin := sec.name + " step " + st.Name
			if st.Effect == EffectGlobal || (st.Type == "api-call" && st.Effect == "") {
				e.Exclusive = true
				e.Global = append(e.Global, origin)
				e.Path = append(e.Path, origin+": global")
			} else {
				e.Path = append(e.Path, origin+": owned")
			}
		}
	}
	e.Path = append(e.Path, PathRecovery)
	return e
}

// ScenarioEffects classifies an evaluated scenario. One decoded from a file
// carries its file's effects; a built-in (always lanes) is exclusive.
func ScenarioEffects(s Scenario) Effects {
	if s.Effects != nil {
		return *s.Effects
	}
	return Effects{Exclusive: true, Path: []string{PathPrechecks, PathLanes, PathRecovery}}
}

// Admit refuses global effects unless the target is disposable. Callers run it
// before the first mutation, so a refusal writes nothing.
func (e Effects) Admit(disposable bool) error {
	if len(e.Global) == 0 || disposable {
		return nil
	}
	return fmt.Errorf("%w: %s", ErrGlobalOnSharedTarget, strings.Join(e.Global, ", "))
}
