package scripts

import (
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"
)

func TestRuntimeGatesPreservePackagesAndIsolateWallClockTests(t *testing.T) {
	gates := map[string][]string{
		"test":                     {"example/other", "github.com/cmetech/oscar-corrtest/internal/runtime"},
		"test-race":                {"example/other", "github.com/cmetech/oscar-corrtest/internal/runtime"},
		"plan2-gate":               {"config", "domain", "persistence/sqlite", "artifact", "report", "runtime", "web"},
		"plan3-gate":               {"compiler", "oscar", "runner", "runtime", "evidence", "web"},
		"plan7-gate":               {"scenario", "evidence", "artifact", "runtime", "command", "web"},
		"operator-experience-gate": {"platformpaths", "envfile", "service", "applog", "operations", "scenario", "runtime", "web", "command", "integration", "../scripts", "docs"},
	}
	for gate, expected := range gates {
		t.Run(gate, func(t *testing.T) {
			calls, err := invokeGate(t, gate, false)
			if err != nil {
				t.Fatal(err)
			}
			var packages []string
			runtimeCalls := 0
			for _, call := range strings.Split(strings.TrimSpace(calls), "\n") {
				args := strings.Fields(call)
				if len(args) == 0 || args[0] != "test" {
					continue
				}
				var selected []string
				for _, arg := range args[1:] {
					if !strings.HasPrefix(arg, "-") {
						selected = append(selected, arg)
					}
				}
				if strings.Contains(call, "/internal/runtime") {
					runtimeCalls++
					if len(selected) != 1 {
						t.Fatalf("runtime competes with packages: %s", call)
					}
				}
				if !strings.Contains(call, "-count=1") {
					t.Fatalf("uncached gate lost: %s", call)
				}
				if gate == "test-race" && (!strings.Contains(call, "-race") || !strings.Contains(call, "-timeout=30m")) {
					t.Fatalf("race flags lost: %s", call)
				}
				for _, p := range selected {
					if gate != "test" && gate != "test-race" {
						p = strings.TrimPrefix(p, "./internal/")
						if p == "./scripts" {
							p = "../scripts"
						}
					}
					if p == "./internal/runtime" {
						p = "github.com/cmetech/oscar-corrtest/internal/runtime"
					}
					packages = append(packages, p)
				}
			}
			if runtimeCalls != 1 {
				t.Fatalf("runtime calls=%d: %s", runtimeCalls, calls)
			}
			sort.Strings(packages)
			sort.Strings(expected)
			if !reflect.DeepEqual(packages, expected) {
				t.Fatalf("package union changed: got %v want %v", packages, expected)
			}
		})
	}
}

func TestRuntimeIsolationPackageEnumerationFailureStopsGate(t *testing.T) {
	for _, gate := range []string{"test", "test-race"} {
		t.Run(gate, func(t *testing.T) {
			calls, err := invokeGate(t, gate, true)
			if err == nil || strings.Contains(calls, "test ") {
				t.Fatalf("enumeration failure ignored: err=%v calls=%s", err, calls)
			}
		})
	}
}

func invokeGate(t *testing.T, gate string, fail bool) (string, error) {
	t.Helper()
	dir := t.TempDir()
	log := filepath.Join(dir, "calls")
	script := `#!/bin/sh
printf '%s\n' "$*" >> "$CALL_LOG"
if [ "$1" = list ]; then
 if [ "$FAIL_LIST" = yes ]; then exit 23; fi
 printf '%s\n' example/other github.com/cmetech/oscar-corrtest/internal/runtime
fi
`
	if err := os.WriteFile(filepath.Join(dir, "go"), []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("make", gate)
	cmd.Dir = ".."
	cmd.Env = append(os.Environ(), "PATH="+dir+string(os.PathListSeparator)+os.Getenv("PATH"), "CALL_LOG="+log)
	if fail {
		cmd.Env = append(cmd.Env, "FAIL_LIST=yes")
	}
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Log(string(out))
	}
	data, _ := os.ReadFile(log)
	return string(data), err
}
