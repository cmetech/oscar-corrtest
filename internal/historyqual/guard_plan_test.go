package historyqual_test

import (
	"github.com/cmetech/oscar-corrtest/internal/historyqual"
	"testing"
	"time"
)

// AC-1/3/4: closed phase sources retain old clocks without changing consolidation identity.
func TestGuardPlanClosedVariantsPreserveIntendedHistoryBoundaries(t *testing.T) {
	start := time.Date(2026, 12, 2, 0, 0, 0, 123, time.UTC)
	p, err := historyqual.CompileGuards("guard_test", "isolated", start)
	if err != nil || p.Validate() != nil {
		t.Fatalf("plan: %v", err)
	}
	if len(p.Events) != 7 {
		t.Fatalf("events=%d, want7", len(p.Events))
	}
	first := p.Events[0].Request(p)
	echo := p.Events[1].Request(p)
	if first.Labels["severity"] != "info" || echo.Labels["severity"] != "warning" || !first.StartsAt.Equal(echo.StartsAt) {
		t.Fatal("receipt variants lost original start")
	}
	oldFirst := p.Events[5].Request(p)
	older := p.Events[6].Request(p)
	for _, r := range []historyqual.Request{oldFirst, older} {
		if r.Labels["severity"] != "info" || r.Labels["alert_type"] != "snmp" {
			t.Fatal("older clear changed stable identity")
		}
	}
	if oldFirst.Labels["sysuptimeinstance"] != "1000" || older.Labels["sysuptimeinstance"] != "900" || oldFirst.StartsAt.Sub(older.StartsAt) != 5*time.Second {
		t.Fatal("older boundary missing")
	}
	p.Events[6].Severity = "warning"
	if p.Validate() == nil {
		t.Fatal("hand-edited identity accepted")
	}
}

// AC-1/5: offer clocks follow the observed prerequisite while source clocks stay old.
func TestGuardPhaseOfferTimingKeepsOldSourceClockAndBound(t *testing.T) {
	p, _ := historyqual.CompileGuards("phase", "isolated", time.Date(2026, 12, 2, 0, 0, 0, 0, time.UTC))
	e := p.Events[1]
	observed := p.Start.Add(12700 * time.Millisecond)
	phase, err := historyqual.PrepareGuardOffer(p, e, observed)
	if err != nil {
		t.Fatal(err)
	}
	if !phase.OfferAt.Equal(p.Start.Add(15*time.Second)) || !phase.ExpiresAt.Equal(p.Start.Add(25*time.Second)) {
		t.Fatalf("wrong phase: %+v", phase)
	}
	r, err := historyqual.GuardRequest(p, e, phase)
	if err != nil || !r.StartsAt.Equal(p.Start) || !r.EndsAt.Equal(phase.ExpiresAt) {
		t.Fatalf("source boundary moved: %+v %v", r, err)
	}
	if _, err := historyqual.PrepareGuardOffer(p, e, p.Start.Add(140*time.Second)); err == nil {
		t.Fatal("late phase without observation reserve accepted")
	}
	phase.OfferAt = phase.OfferAt.Add(-time.Second)
	if _, err := historyqual.GuardRequest(p, e, phase); err == nil {
		t.Fatal("edited phase accepted")
	}
	clear := p.Events[3]
	fast, err := historyqual.PrepareGuardOffer(p, clear, p.Start.Add(181*time.Second))
	if err != nil || !fast.OfferAt.Equal(p.Start.Add(190*time.Second)) || !fast.ExpiresAt.Equal(p.Start.Add(200*time.Second)) {
		t.Fatalf("future source offered early: %+v %v", fast, err)
	}
}
