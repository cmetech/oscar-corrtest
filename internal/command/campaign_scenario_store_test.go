package command

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cmetech/oscar-corrtest/internal/config"
	appruntime "github.com/cmetech/oscar-corrtest/internal/runtime"
	"github.com/cmetech/oscar-corrtest/internal/version"
)

// OSC-491 AC-5/AC-6: import adds a version only for new content; export
// writes the stored file byte for byte.
func TestScenarioImportExportCampaignVersions(t *testing.T) {
	dir := t.TempDir()
	var stdout, stderr bytes.Buffer
	app := NewApplication(&stdout, &stderr, version.Info{}, Dependencies{
		Open: func(ctx context.Context, s config.Settings) (ApplicationRuntime, error) {
			return appruntime.Open(ctx, config.Settings{DataDir: dir, ListenAddress: "127.0.0.1:0"}, version.Info{Version: "test"})
		},
	})
	run := func(args ...string) (int, string) {
		stdout.Reset()
		stderr.Reset()
		code := app.Run(context.Background(), args)
		return code, stdout.String() + stderr.String()
	}
	original, err := os.ReadFile("../campaign/scenario/builtin/functional@v1.yaml")
	if err != nil {
		t.Fatal(err)
	}
	original = append([]byte("# my notes keep their spacing   \n"), original...)
	path := filepath.Join(t.TempDir(), "s.yaml")
	if err := os.WriteFile(path, original, 0o600); err != nil {
		t.Fatal(err)
	}
	if code, out := run("scenario", "import", path); code != 0 || !strings.Contains(out, "functional@1") {
		t.Fatalf("import: %d %s", code, out)
	}
	if code, out := run("scenario", "import", path); code != 0 || !strings.Contains(out, "Unchanged") || !strings.Contains(out, "functional@1") {
		t.Fatalf("identical import: %d %s", code, out)
	}
	edited := bytes.Replace(original, []byte("my notes"), []byte("new notes"), 1)
	if err := os.WriteFile(path, edited, 0o600); err != nil {
		t.Fatal(err)
	}
	if code, out := run("scenario", "import", path); code != 0 || !strings.Contains(out, "functional@2") {
		t.Fatalf("new content: %d %s", code, out)
	}
	for ref, want := range map[string][]byte{"functional@1": original, "functional@2": edited, "functional": edited} {
		if code, _ := run("scenario", "export", ref); code != 0 || !bytes.Equal(stdout.Bytes(), want) {
			t.Fatalf("export %s: code %d, bytes differ", ref, code)
		}
	}
	if code, _ := run("scenario", "export", "functional@3"); code != 3 {
		t.Fatalf("missing version exit=%d", code)
	}
}
