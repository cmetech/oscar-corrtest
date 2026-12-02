package scripts

import (
	"os/exec"
	"testing"
)

func TestFanInOperatorFixture(t *testing.T) {
	python, err := exec.LookPath("python3")
	if err != nil {
		t.Fatal("Python 3 is required for operator fixture contract tests")
	}
	// #nosec G204 -- Fixed unittest arguments to the required Python interpreter discovered on the test host.
	command := exec.Command(python, "-m", "unittest", "discover", "-s", ".", "-p", "test_seed_fanin*.py")
	if output, err := command.CombinedOutput(); err != nil {
		t.Fatalf("operator fixture contracts: %v\n%s", err, output)
	}
}
