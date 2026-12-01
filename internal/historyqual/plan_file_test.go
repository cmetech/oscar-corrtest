package historyqual

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestPrivatePlanRoundTripAndRefuseOverwrite(t *testing.T) {
	p, err := Compile("planfile", "isolated", time.Now(), 3, 90, 60)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "plan.json")
	if err := WritePlan(path, p); err != nil {
		t.Fatal(err)
	}
	got, err := ReadPlan(path)
	if err != nil || got.Validate() != nil || got.RunID != p.RunID {
		t.Fatalf("round trip: %v", err)
	}
	if err := WritePlan(path, p); err == nil {
		t.Fatal("overwrote existing plan")
	}
	if err := os.Chmod(path, 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadPlan(path); err == nil {
		t.Fatal("accepted public plan")
	}
}
