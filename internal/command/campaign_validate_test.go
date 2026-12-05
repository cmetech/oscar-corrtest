package command

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cmetech/oscar-corrtest/internal/version"
)

// TestScenarioValidateCampaignFile (OSC-490 AC-1): scenario validate accepts
// a valid campaign scenario file and rejects an unknown field, naming it.
func TestScenarioValidateCampaignFile(t *testing.T) {
	raw, err := os.ReadFile("../campaign/scenario/builtin/alerting-day@v4.yaml")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	valid, invalid := filepath.Join(dir, "valid.yaml"), filepath.Join(dir, "invalid.yaml")
	if err := os.WriteFile(valid, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(invalid, bytes.Replace(raw, []byte("  baseline:\n"), []byte("  baseline:\n    burstiness: 2\n"), 1), 0o600); err != nil {
		t.Fatal(err)
	}
	var stdout, stderr bytes.Buffer
	app := New(&stdout, &stderr, version.Info{}, nil)
	if code := app.Run(context.Background(), []string{"scenario", "validate", valid, "--output", "json"}); code != 0 {
		t.Fatalf("exit=%d stderr=%q", code, stderr.String())
	}
	if out := stdout.String(); !strings.Contains(out, `"valid":true`) || !strings.Contains(out, `"kind":"CampaignScenario"`) || !strings.Contains(out, `"id":"alerting-day"`) {
		t.Fatalf("stdout=%q", out)
	}
	stdout.Reset()
	if code := app.Run(context.Background(), []string{"scenario", "validate", invalid}); code != 3 {
		t.Fatalf("exit=%d, want 3", code)
	}
	if !strings.Contains(stderr.String(), "lanes.baseline.burstiness: unknown field") {
		t.Fatalf("stderr=%q", stderr.String())
	}
}
