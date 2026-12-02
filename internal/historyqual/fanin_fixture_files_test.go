package historyqual

import (
	"os"
	"path/filepath"
	"testing"
)

func TestFixturePrivateFileAndExclusiveConsumption(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "completion.json")
	raw := `{"format":"corrtest-fanin-fixture-completion-v1"}`
	if err := os.WriteFile(path, []byte(raw), 0600); err != nil {
		t.Fatal(err)
	}
	_, document, _, err := readFixtureCompletion(path)
	if err != nil || document != raw {
		t.Fatal(document, err)
	}
	if err := consumeFixtureCompletion(path, document); err != nil {
		t.Fatal(err)
	}
	if consumeFixtureCompletion(path, document) == nil {
		t.Fatal("completion reused")
	}
	if err := os.Chmod(path, 0644); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := readFixtureCompletion(path); err == nil {
		t.Fatal("public completion accepted")
	}
	link := filepath.Join(dir, "link")
	if err := os.Symlink(path, link); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := readFixtureCompletion(link); err == nil {
		t.Fatal("symlink accepted")
	}
	if err := os.Chmod(path, 0600); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{`{"unknown":true}`, string(make([]byte, (1<<20)+1))} {
		if err := os.WriteFile(path, []byte(bad), 0600); err != nil {
			t.Fatal(err)
		}
		if _, _, _, err := readFixtureCompletion(path); err == nil {
			t.Fatal("invalid completion accepted")
		}
	}
}

func TestFixtureCompletionRejectsDuplicateObjectFields(t *testing.T) {
	for _, raw := range []string{`{"writersRunning":false,"writersRunning":true}`, `{"WritersRunning":false,"writersRunning":true}`, `{"writerſRunning":false,"writersRunning":true}`, `{"rows":[{"fixtureReceipts":1,"fixtureReceipts":55000}]}`, `{"database":{"host":"foreign","host":"db"}}`} {
		path := filepath.Join(t.TempDir(), "completion.json")
		if err := os.WriteFile(path, []byte(raw), 0600); err != nil {
			t.Fatal(err)
		}
		if _, _, _, err := readFixtureCompletion(path); err == nil {
			t.Fatalf("duplicate object key accepted: %s", raw)
		}
	}
}
