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
