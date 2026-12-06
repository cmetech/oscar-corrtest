package kitpack

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// Built by test-packs/build-kit.sh with OSCAR's project-pack builder; the content
// hash was computed independently by Taskmanager's pack_content algorithm in Python.
const (
	fixture        = "testdata/corrtest_operational-0.2.0.tar.gz"
	fixtureSHA     = "18e813f7eefc6ebcac4a547c3dd926c0cd5780da6a477385eaf6a3ed3358351c"
	fixtureContent = "sha256:1f5fca11e3ddf122ac709f939f23240299431b1a229dc1dff6e1866541f1cfc9"
)

func TestReadArchiveMatchesTaskmanagerContentHash(t *testing.T) {
	lock, err := ReadArchive(fixture, fixtureSHA)
	if err != nil {
		t.Fatal(err)
	}
	if lock.PackID != "corrtest_operational" || lock.Version != "0.2.0" || lock.Schema != 9 || lock.ContentHash != fixtureContent {
		t.Fatalf("lock = %+v", lock)
	}
	if len(lock.Artifacts) != 2 {
		t.Fatalf("artifacts = %+v", lock.Artifacts)
	}
}

func TestReadArchiveRefusesWrongDigest(t *testing.T) {
	if _, err := ReadArchive(fixture, strings.Repeat("0", 64)); err == nil {
		t.Fatal("wrong digest accepted")
	}
}

// AC-1/AC-3: every kit source is schema >= 9 with prefixed, disabled correlation rules.
func TestKitSourcesAreSchema9WithDisabledPrefixedRules(t *testing.T) {
	sources, _ := filepath.Glob("../../test-packs/*/pack/pack.source.yml")
	if len(sources) < 2 {
		t.Fatalf("kit sources = %v", sources)
	}
	for _, source := range sources {
		root := filepath.Dir(source)
		raw, err := os.ReadFile(source)
		if err != nil {
			t.Fatal(err)
		}
		var src map[string]any
		if err := yaml.Unmarshal(raw, &src); err != nil {
			t.Fatal(err)
		}
		manifest, _ := yaml.Marshal(map[string]any{"schema_version": src["schema_version"], "id": src["id"], "version": src["version"]})
		files := map[string][]byte{"pack.yml": manifest}
		_ = filepath.WalkDir(filepath.Join(root, "conf"), func(p string, d os.DirEntry, err error) error {
			if err == nil && !d.IsDir() {
				rel, _ := filepath.Rel(root, p)
				files[filepath.ToSlash(rel)], _ = os.ReadFile(p)
			}
			return err
		})
		lock, err := FromFiles(files)
		if err != nil {
			t.Fatalf("%s: %v", root, err)
		}
		rules := 0
		for _, a := range lock.Artifacts {
			if a.Type == "correlation_rule" {
				rules++
			}
		}
		if rules == 0 {
			t.Fatalf("%s ships no correlation rule", root)
		}
	}
}

func TestFromFilesRefusesEnabledOrUnprefixedRules(t *testing.T) {
	manifest := []byte("schema_version: 9\nid: k\nversion: '1'\n")
	for name, rule := range map[string]string{
		"enabled":    `[{"name":"corrtest-x","enabled":true}]`,
		"no-flag":    `[{"name":"corrtest-x"}]`,
		"unprefixed": `[{"name":"x","enabled":false}]`,
	} {
		_, err := FromFiles(map[string][]byte{"pack.yml": manifest, "conf/correlation-rules/r.json": []byte(rule)})
		if err == nil {
			t.Errorf("%s accepted", name)
		}
	}
	if _, err := FromFiles(map[string][]byte{"pack.yml": []byte("schema_version: 8\nid: k\nversion: '1'\n")}); err == nil {
		t.Error("schema 8 accepted")
	}
}

type fakeAPI struct {
	pack  string
	load  string
	calls []string
	fail  map[string]error
}

func (f *fakeAPI) DoJSON(_ context.Context, method, path string, _ url.Values, in, out any) error {
	body, _ := json.Marshal(in)
	f.calls = append(f.calls, method+" "+path+" "+string(body))
	if err := f.fail[method+" "+path]; err != nil {
		return err
	}
	switch {
	case method == "GET" && strings.Contains(path, "/configuration/loads/"):
		return json.Unmarshal([]byte(f.load), out)
	case method == "GET":
		if f.pack == "" {
			return errors.New("404 Pack not found")
		}
		return json.Unmarshal([]byte(f.pack), out)
	case strings.HasSuffix(path, "/preview"):
		return json.Unmarshal([]byte(`{"items":[{"artifact_type":"correlation_rule","identity":{"name":"corrtest-operational-v1-flood"},"expected_live_hash":"sha256:live"}]}`), out)
	}
	return nil
}

func matching(t *testing.T) (Lock, *fakeAPI) {
	lock, err := ReadArchive(fixture, fixtureSHA)
	if err != nil {
		t.Fatal(err)
	}
	return lock, &fakeAPI{
		pack: `{"pack_version":"0.2.0","manifest_status":"valid","pack_content_hash":"` + fixtureContent + `",
			"latest_load":{"load_id":"L1","pack_version":"0.2.0","pack_content_hash":"` + fixtureContent + `","status":"completed","failed_count":0}}`,
		load: `{"status":"completed","total":2,"items":[
			{"id":7,"artifact_type":"correlation_rule","identity":{"name":"corrtest-operational-v1-flood"},"result":"created","external_id":"42","applied_hash":"sha256:a"},
			{"id":8,"artifact_type":"mapping","identity":{"namespace":"webhook_profiles","name":"corrtest_operational_v1"},"result":"unchanged","external_id":"9","applied_hash":"sha256:b"}]}`,
	}
}

// AC-4: matching receipt verifies; mismatched or missing load refuses.
func TestVerifyReceipt(t *testing.T) {
	lock, api := matching(t)
	receipt, err := Verify(context.Background(), api, lock)
	if err != nil {
		t.Fatal(err)
	}
	if rule, ok := receipt.Rule("corrtest-operational-v1-flood"); !ok || rule.ExternalID != "42" || receipt.LoadID != "L1" {
		t.Fatalf("receipt = %+v", receipt)
	}

	for name, mutate := range map[string]func(*fakeAPI){
		"missing pack": func(f *fakeAPI) { f.pack = "" },
		"no load":      func(f *fakeAPI) { f.pack = strings.Replace(f.pack, `"latest_load":{`, `"latest_load":null,"x":{`, 1) },
		"other version": func(f *fakeAPI) {
			f.pack = strings.Replace(f.pack, `"pack_version":"0.2.0","manifest`, `"pack_version":"0.1.0","manifest`, 1)
		},
		"other content": func(f *fakeAPI) {
			f.pack = strings.Replace(f.pack, fixtureContent, "sha256:"+strings.Repeat("1", 64), 1)
		},
		"failed load":   func(f *fakeAPI) { f.pack = strings.Replace(f.pack, `"completed"`, `"completed_with_errors"`, 1) },
		"files removed": func(f *fakeAPI) { f.pack = strings.Replace(f.pack, `"valid"`, `"missing"`, 1) },
		"missing item": func(f *fakeAPI) {
			f.load = `{"status":"completed","total":1,"items":[{"id":7,"artifact_type":"correlation_rule","identity":{"name":"corrtest-operational-v1-flood"},"result":"created","external_id":"42","applied_hash":"sha256:a"}]}`
		},
		"failed item":     func(f *fakeAPI) { f.load = strings.Replace(f.load, `"created"`, `"failed"`, 1) },
		"no applied hash": func(f *fakeAPI) { f.load = strings.Replace(f.load, `"sha256:a"`, `null`, 1) },
		"foreign item":    func(f *fakeAPI) { f.load = strings.Replace(f.load, `corrtest_operational_v1`, `other`, 1) },
	} {
		_, api := matching(t)
		mutate(api)
		if _, err := Verify(context.Background(), api, lock); err == nil {
			t.Errorf("%s: verified", name)
		}
	}
}

// AC-5: enable/disable and unload use the declared OSCAR APIs; failures surface.
func TestEnableDisableAndUnload(t *testing.T) {
	lock, api := matching(t)
	receipt, err := Verify(context.Background(), api, lock)
	if err != nil {
		t.Fatal(err)
	}
	rule, _ := receipt.Rule("corrtest-operational-v1-flood")
	if err := SetRuleEnabled(context.Background(), api, rule, false); err != nil {
		t.Fatal(err)
	}
	if err := UnloadRules(context.Background(), api, receipt); err != nil {
		t.Fatal(err)
	}
	got := strings.Join(api.calls[len(api.calls)-3:], "\n")
	for _, want := range []string{`PUT /api/v1/correlation_rules/42 {"enabled":false}`,
		`POST /api/v1/correlation_rules/pack/unload {"expected_live_hash":"sha256:live","item_id":7,"load_id":"L1","pack_content_hash":"` + fixtureContent + `","pack_id":"corrtest_operational","pack_version":"0.2.0","rule_id":42}`} {
		if !strings.Contains(got, want) {
			t.Errorf("missing call %s in\n%s", want, got)
		}
	}
	api.fail = map[string]error{"POST /api/v1/correlation_rules/pack/unload": errors.New("409")}
	if err := UnloadRules(context.Background(), api, receipt); err == nil {
		t.Fatal("unload failure hidden")
	}
}
