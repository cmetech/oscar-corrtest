package scripts

import (
	"os/exec"
	"testing"
)

func TestHotReceiptFixtureOperatorGuards(t *testing.T) {
	python, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("Python 3 required for operator fixture tests")
	}
	cmd := exec.Command(python, "-m", "unittest", "discover", "-s", "tests", "-p", "test_hot_receipt_fixture.py")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("fixture tests: %v\n%s", err, out)
	}
}
