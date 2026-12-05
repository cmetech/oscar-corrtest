package lane

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cmetech/oscar-corrtest/internal/campaign/scenario"
)

const traceGolden = "testdata/controller_traces.golden"

// controllerTraces digests, per built-in campaign, the phase schedule and the
// baseline lane plan the controller asks the worker to run (fixed run id, the
// scenario seed, the drain start as duration).
func controllerTraces() string {
	var b strings.Builder
	for _, s := range scenario.Builtins() {
		p := Compile("camp_trace-baseline", s.Seed, s.Baseline, s.Phase("drain").Start)
		raw, _ := json.Marshal(struct {
			Phases []scenario.Phase
			Events []Event
		}{s.Phases, p.Events})
		sum := sha256.Sum256(raw)
		fmt.Fprintf(&b, "%s@%s %d %s\n", s.ID, s.Version, len(p.Events), hex.EncodeToString(sum[:]))
	}
	return b.String()
}

// TestControllerTracesMatchFrozenOracle is AC-4d (OSC-493): the oracle was
// recorded from the engine before OSC-493 changed dispatch and recovery, so a
// pacing or scheduling change alone fails here. Regenerate only for an
// intended workload change: UPDATE_CONTROLLER_TRACES=1 go test ./internal/campaign/lane/
func TestControllerTracesMatchFrozenOracle(t *testing.T) {
	got := controllerTraces()
	if os.Getenv("UPDATE_CONTROLLER_TRACES") == "1" {
		if err := os.WriteFile(filepath.FromSlash(traceGolden), []byte(got), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(filepath.FromSlash(traceGolden))
	if err != nil {
		t.Fatal(err)
	}
	if got != string(want) {
		t.Fatalf("controller traces drifted from the frozen oracle:\ngot:\n%s\nwant:\n%s", got, want)
	}
}
