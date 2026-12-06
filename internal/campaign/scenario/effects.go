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
	// Global names each global effect and its origin.
	Global []string
}

// ClassifyEffects derives the effects of lane preparation and authored steps.
// shortcut: prechecks and recovery actions have no step form yet; they join
// here with the step executor (OSC-492).
func ClassifyEffects(f File) Effects {
	var e Effects
	if f.Lanes != nil && *f.Lanes != (Lanes{}) {
		// Lane preparation isolates notifiers (disables external ones), a global setting.
		e.Exclusive = true
		e.Global = append(e.Global, "lanes: notifier isolation")
	}
	for _, sec := range []struct {
		name  string
		steps []Step
	}{{"setup", f.Setup}, {"checks", f.Checks}, {"teardown", f.Teardown}} {
		for _, st := range sec.steps {
			if st.Effect == EffectGlobal || (st.Type == "api-call" && st.Effect == "") {
				e.Exclusive = true
				e.Global = append(e.Global, sec.name+" step "+st.Name)
			}
		}
	}
	return e
}

// Admit refuses global effects unless the target is disposable. Callers run it
// before the first mutation, so a refusal writes nothing.
func (e Effects) Admit(disposable bool) error {
	if len(e.Global) == 0 || disposable {
		return nil
	}
	return fmt.Errorf("%w: %s", ErrGlobalOnSharedTarget, strings.Join(e.Global, ", "))
}
