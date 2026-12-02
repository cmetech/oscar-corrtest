package command

import (
	"bytes"
	"context"
	"github.com/cmetech/oscar-corrtest/internal/historyqual"
	"github.com/cmetech/oscar-corrtest/internal/version"
	"path/filepath"
	"testing"
)

func TestHistoryQualificationPlanOffline(t *testing.T) {
	var out, errs bytes.Buffer
	a := New(&out, &errs, version.Info{}, nil)
	path := filepath.Join(t.TempDir(), "plan.json")
	args := []string{"history-qualify", "plan", "--run-id", "offline", "--target", "isolated", "--output", path}
	if code := a.Run(context.Background(), args); code != 0 {
		t.Fatalf("exit %d: %s", code, errs.String())
	}
	if _, err := historyqual.ReadPlan(path); err != nil {
		t.Fatal(err)
	}
	if code := a.Run(context.Background(), args); code == 0 {
		t.Fatal("overwrote plan")
	}
}
func TestHistoryQualificationRequiresCleanupAcknowledgement(t *testing.T) {
	var out, errs bytes.Buffer
	a := New(&out, &errs, version.Info{}, nil)
	if code := a.Run(context.Background(), []string{"history-qualify", "run"}); code != 2 {
		t.Fatalf("expected usage failure, got %d", code)
	}
}

func TestHistoryFanInPlanOfflineClosedBounds(t *testing.T) {
	var out, errs bytes.Buffer
	a := New(&out, &errs, version.Info{}, nil)
	path := filepath.Join(t.TempDir(), "plan.json")
	if code := a.Run(context.Background(), []string{"history-qualify", "fanin-plan", "--run-id", "fanin", "--target", "isolated", "--hot-keys", "16", "--repeats", "32", "--output", path}); code != 0 {
		t.Fatalf("%d: %s", code, errs.String())
	}
	p, err := historyqual.ReadPlan(path)
	if err != nil || p.Format != historyqual.FanInFormat || p.FanInKeys != 16 || p.Repeats != 32 {
		t.Fatal(p, err)
	}
}

func TestHistoryFanInAgedPlanOffline(t *testing.T) {
	var out, errs bytes.Buffer
	a := New(&out, &errs, version.Info{}, nil)
	path := filepath.Join(t.TempDir(), "plan.json")
	if code := a.Run(context.Background(), []string{"history-qualify", "fanin-plan", "--run-id", "aged", "--target", "isolated", "--age-hot-receipts", "--output", path}); code != 0 {
		t.Fatalf("%d: %s", code, errs.String())
	}
	p, err := historyqual.ReadPlan(path)
	if err != nil || p.FixtureHoldSeconds != 900 {
		t.Fatal(p, err)
	}
}

func TestHistoryGuardPlanOfflineClosedCases(t *testing.T) {
	var out, errs bytes.Buffer
	a := New(&out, &errs, version.Info{}, nil)
	path := filepath.Join(t.TempDir(), "plan.json")
	args := []string{"history-qualify", "guard-plan", "--run-id", "guards", "--target", "isolated", "--output", path}
	if code := a.Run(context.Background(), args); code != 0 {
		t.Fatalf("%d: %s", code, errs.String())
	}
	p, err := historyqual.ReadPlan(path)
	if err != nil || p.Format != historyqual.GuardFormat || len(p.Events) != 7 {
		t.Fatal(p, err)
	}
	if code := a.Run(context.Background(), append(args, "--repeats", "9")); code != 2 {
		t.Fatal("guard schedule override accepted", code)
	}
}
