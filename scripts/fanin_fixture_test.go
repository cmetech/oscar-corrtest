package scripts

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestFanInOperatorFixture(t *testing.T) {
	python, err := exec.LookPath("python3")
	if err != nil {
		t.Fatal("Python 3 is required for operator fixture contract tests")
	}
	directory := t.TempDir()
	for _, name := range []string{"seed_fanin_receipts.py", "test_seed_fanin_receipts.py", "test_seed_fanin_mysql.py"} {
		raw, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(directory, name), raw, 0600); err != nil {
			t.Fatal(err)
		}
	}
	// #nosec G204 -- Fixed unittest arguments to the required Python interpreter discovered on the test host.
	command := exec.Command(python, "-B", "-X", "pycache_prefix=", "-m", "unittest", "discover", "-s", ".", "-p", "test_seed_fanin*.py")
	command.Dir = directory
	if output, err := command.CombinedOutput(); err != nil {
		t.Fatalf("operator fixture contracts: %v\n%s", err, output)
	}
	if _, err := os.Stat(filepath.Join(directory, "__pycache__")); !os.IsNotExist(err) {
		t.Fatal("operator tests wrote Python bytecode into source inputs", err)
	}
}
