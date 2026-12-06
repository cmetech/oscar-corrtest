package scripts

import (
	"os"
	"os/exec"
	"regexp"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

type gitlabJob struct {
	Stage         string           `yaml:"stage"`
	Script        []string         `yaml:"script"`
	Rules         []map[string]any `yaml:"rules"`
	Interruptible *bool            `yaml:"interruptible"`
	Needs         []any            `yaml:"needs"`
}

func loadGitLabJobs(t *testing.T) (map[string]gitlabJob, map[string]any) {
	t.Helper()
	data, err := os.ReadFile("../.gitlab-ci.yml")
	if err != nil {
		t.Fatal(err)
	}
	var raw map[string]any
	if err := yaml.Unmarshal(data, &raw); err != nil {
		t.Fatal(err)
	}
	var all map[string]yaml.Node
	if err := yaml.Unmarshal(data, &all); err != nil {
		t.Fatal(err)
	}
	jobs := map[string]gitlabJob{}
	for name, node := range all {
		if strings.HasPrefix(name, ".") || node.Kind != yaml.MappingNode {
			continue
		}
		var job gitlabJob
		if err := node.Decode(&job); err != nil || job.Stage == "" {
			continue
		}
		jobs[name] = job
	}
	return jobs, raw
}

var makeTargets = regexp.MustCompile(`(?:^|[;&|]\s*)make\s+([^;&|]+)`)

// The split pipeline must still prove every leaf of the release gate.
func TestGitLabPipelineCoversReleaseGate(t *testing.T) {
	jobs, _ := loadGitLabJobs(t)
	ran := map[string]int{}
	for _, job := range jobs {
		for _, line := range job.Script {
			for _, m := range makeTargets.FindAllStringSubmatch(line, -1) {
				for _, f := range strings.Fields(m[1]) {
					if !strings.Contains(f, "=") && !strings.HasPrefix(f, "-") {
						ran[f]++
					}
				}
			}
		}
	}
	for _, target := range []string{"tools", "fmt-check", "mod-check", "vet", "security", "operator-experience-layout", "container-check", "test-others", "test-race-others", "build", "standalone-check", "installer-posix-check", "release-script-check", "package", "checksums", "package-content-check", "reproducible-check"} {
		if ran[target] == 0 {
			t.Errorf("GitLab pipeline never runs make %s", target)
		}
	}
	// AC-4: runtime once per pipeline in each of the race/non-race pair.
	for _, target := range []string{"test-runtime", "test-race-runtime"} {
		if ran[target] != 1 {
			t.Errorf("make %s runs %d times, want 1", target, ran[target])
		}
	}
	for target := range ran {
		if strings.HasSuffix(target, "-gate") || target == "test" || target == "test-race" || target == "ci" || target == "ci-core" {
			t.Errorf("GitLab pipeline runs aggregate target %s that duplicates split jobs", target)
		}
	}
}

func TestGitLabTestJobsRunFullOnMainAndTagsAndAreInterruptible(t *testing.T) {
	jobs, raw := loadGitLabJobs(t)
	def, _ := raw["default"].(map[string]any)
	if def["interruptible"] != true {
		t.Fatal("default interruptible must be true so newer pushes cancel older pipelines")
	}
	verify := 0
	for name, job := range jobs {
		if job.Stage != "verify" {
			continue
		}
		verify++
		if job.Interruptible != nil && !*job.Interruptible {
			t.Errorf("%s is not interruptible", name)
		}
		if len(job.Rules) == 0 {
			continue
		}
		var main, tag, changes bool
		for i, rule := range job.Rules {
			cond, _ := rule["if"].(string)
			switch {
			case strings.Contains(cond, "$CI_DEFAULT_BRANCH"):
				main = true
			case strings.Contains(cond, "$CI_COMMIT_TAG"):
				tag = true
			case rule["changes"] != nil:
				changes = true
				if !main || !tag {
					t.Errorf("%s rule %d: changes rule precedes full-suite rules", name, i)
				}
				c, _ := rule["changes"].(map[string]any)
				if c["compare_to"] != "refs/heads/main" {
					t.Errorf("%s: changes must compare_to refs/heads/main", name)
				}
				paths, _ := c["paths"].([]any)
				joined := ""
				for _, p := range paths {
					joined += " " + p.(string)
				}
				for _, shared := range []string{"go.mod", "go.sum", "Makefile", ".gitlab-ci.yml"} {
					if !strings.Contains(joined, " "+shared) {
						t.Errorf("%s: changes paths omit shared %s", name, shared)
					}
				}
			}
		}
		if !main || !tag || !changes {
			t.Errorf("%s: rules need main, v* tag and changes entries (main=%v tag=%v changes=%v)", name, main, tag, changes)
		}
	}
	if verify < 5 {
		t.Fatalf("verify split into %d jobs, want at least 5", verify)
	}
	if pkg, ok := jobs["package"]; !ok || len(pkg.Needs) == 0 {
		t.Fatal("package job must use needs: on the packaging verify job")
	}
}

func TestReleaseGateRunsEachPackageOnceExceptRacePairs(t *testing.T) {
	makefile, err := os.ReadFile("../Makefile")
	if err != nil {
		t.Fatal(err)
	}
	gate := regexp.MustCompile(`(?ms)^(ci-core|ci|release-gate):.*?\n\n`).FindAllString(string(makefile), -1)
	if len(gate) != 3 {
		t.Fatalf("release-gate recipes not found: %d", len(gate))
	}
	text := strings.Join(gate, "\n")
	for _, dup := range []string{"plan2-gate", "plan3-gate", "plan4-gate", "plan5-gate", "plan6-gate", "plan7-gate", "operator-experience-gate"} {
		if strings.Contains(text, dup) {
			t.Errorf("release gate reruns %s, already covered by make test", dup)
		}
	}
	for _, need := range []string{"$(MAKE) test\n", "$(MAKE) test-race\n", "operator-experience-layout", "container-check"} {
		if !strings.Contains(text, need) {
			t.Errorf("release gate lost %q", need)
		}
	}
}

// A change to anything internal/runtime imports must trigger the runtime jobs.
func TestGitLabRuntimePathsCoverRuntimeImports(t *testing.T) {
	_, raw := loadGitLabJobs(t)
	paths, _ := raw[".runtime-paths"].([]any)
	listed := map[string]bool{}
	for _, p := range paths {
		listed[p.(string)] = true
	}
	out, err := exec.Command("go", "list", "-deps", "-f", "{{.ImportPath}}", "../internal/runtime").Output()
	if err != nil {
		t.Fatal(err)
	}
	const module = "github.com/cmetech/oscar-corrtest/"
	for _, dep := range strings.Fields(string(out)) {
		if !strings.HasPrefix(dep, module) {
			continue
		}
		dir := strings.TrimPrefix(dep, module)
		covered := false
		for p := range listed {
			if prefix, ok := strings.CutSuffix(p, "/**/*"); ok && (dir == prefix || strings.HasPrefix(dir, prefix+"/")) {
				covered = true
			}
		}
		if !covered {
			t.Errorf(".runtime-paths omit %s", dir)
		}
	}
}
