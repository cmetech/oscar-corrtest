package scripts

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestHotReceiptFixtureOperatorGuards(t *testing.T) {
	python, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("Python 3 required for operator fixture tests")
	}
	directory := t.TempDir()
	if err := os.Mkdir(filepath.Join(directory, "tests"), 0700); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{
		"hot_receipt_fixture.py", "hot_receipt_sampler.py", "submit_receipt_samples.py",
		"tests/test_hot_receipt_fixture.py", "tests/test_hot_receipt_sampler.py", "tests/test_submit_receipt_samples.py",
	} {
		raw, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(directory, name), raw, 0600); err != nil {
			t.Fatal(err)
		}
	}
	// #nosec G204 -- Fixed unittest arguments to the Python interpreter discovered on the test host.
	cmd := exec.Command(python, "-B", "-X", "pycache_prefix=", "-m", "unittest", "discover", "-s", "tests", "-p", "test_*receipt*.py")
	cmd.Dir = directory
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("fixture tests: %v\n%s", err, out)
	}
	for _, relative := range []string{"__pycache__", "tests/__pycache__"} {
		if _, err := os.Stat(filepath.Join(directory, relative)); !os.IsNotExist(err) {
			t.Fatal("operator tests wrote Python bytecode into source inputs", err)
		}
	}
}
