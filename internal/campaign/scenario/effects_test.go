package scenario

import (
	"errors"
	"testing"
)

// TestClassifyEffects covers OSC-494 AC-3/AC-4/AC-5: lanes and global steps
// make a run exclusive; global step effects need a disposable target, while
// lane campaigns are admitted anywhere (Corey, 2026-12-06).
func TestClassifyEffects(t *testing.T) {
	owned := Step{Name: "rule", Type: "create-rule", Effect: EffectOwned}
	global := Step{Name: "policy", Type: "set-resend-policy", Effect: EffectGlobal}
	apiNoScope := Step{Name: "raw", Type: "api-call"}
	for _, tc := range []struct {
		name      string
		f         File
		exclusive bool
		global    int
	}{
		{"step-only owned shares", File{Setup: []Step{owned}, Checks: []Step{owned}}, false, 0},
		{"lanes are exclusive", File{Lanes: &Lanes{Baseline: &BaselineSpec{Rate: 1}}, Setup: []Step{owned}}, true, 0},
		{"global step is exclusive", File{Setup: []Step{owned}, Teardown: []Step{global}}, true, 1},
		{"api-call without scope is global", File{Checks: []Step{apiNoScope}}, true, 1},
	} {
		c := ClassifyEffects(tc.f)
		if c.Exclusive != tc.exclusive || len(c.Global) != tc.global {
			t.Errorf("%s: %+v", tc.name, c)
		}
		err := c.Admit(false)
		if (tc.global > 0) != errors.Is(err, ErrGlobalOnSharedTarget) {
			t.Errorf("%s: non-disposable admit: %v", tc.name, err)
		}
		if err := c.Admit(true); err != nil {
			t.Errorf("%s: disposable admit: %v", tc.name, err)
		}
		if c.Path[0] != PathPrechecks || c.Path[len(c.Path)-1] != PathRecovery {
			t.Errorf("%s: prechecks and recovery unclassified: %v", tc.name, c.Path)
		}
	}
}

func TestScenarioEffectsDefaultsExclusive(t *testing.T) {
	if e := ScenarioEffects(AlertingDayV1()); !e.Exclusive || e.Admit(false) != nil {
		t.Fatalf("built-in: %+v", e)
	}
	owned := ClassifyEffects(File{Setup: []Step{{Name: "r", Type: "create-rule", Effect: EffectOwned}}})
	if e := ScenarioEffects(Scenario{Effects: &owned}); e.Exclusive {
		t.Fatalf("file effects ignored: %+v", e)
	}
}
