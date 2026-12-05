package runtime

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/cmetech/oscar-corrtest/internal/domain"
	"github.com/cmetech/oscar-corrtest/internal/oscar"
	"github.com/cmetech/oscar-corrtest/internal/scenario"
)

func notifierTarget(t *testing.T, records string) (*Runtime, domain.Target, func() []string) {
	t.Helper()
	var mu sync.Mutex
	var seen []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		seen = append(seen, r.Method+" "+r.URL.Path)
		mu.Unlock()
		if r.URL.Path == "/api/v1/notifiers" {
			fmt.Fprintf(w, `{"total_records":1,"records":[%s]}`, records)
			return
		}
		w.WriteHeader(http.StatusInternalServerError)
	}))
	t.Cleanup(server.Close)
	t.Setenv("OSC479_KEY", "secret")
	r := openCampaignRuntime(t, t.TempDir(), nil)
	t.Cleanup(func() { _ = r.Close() })
	target, err := r.CreateTarget(context.Background(), domain.TargetInput{DisplayName: "Fake", BaseURL: server.URL, APIProfile: "public-v1",
		Credential: domain.CredentialRef{Kind: domain.CredentialEnvironment, Reference: "OSC479_KEY"}})
	if err != nil {
		t.Fatal(err)
	}
	return r, target, func() []string { mu.Lock(); defer mu.Unlock(); return append([]string{}, seen...) }
}

func TestScenarioNamingMissingNotifierIsRefusedBeforeMutation(t *testing.T) {
	r, target, seen := notifierTarget(t, `{"name":"ops-webhook"}`)
	_, err := r.ExecuteScenario(context.Background(), target.ID, scenario.Builtin("parent_child"), "phase_b_dispatch")
	if err == nil || !strings.Contains(err.Error(), `"email"`) {
		t.Fatalf("err = %v", err)
	}
	if got := seen(); len(got) != 1 || got[0] != "GET /api/v1/notifiers" {
		t.Fatalf("requests = %v", got)
	}
}

func TestBuiltinUsesTargetNotifier(t *testing.T) {
	r, target, _ := notifierTarget(t, `{"name":"ops-webhook"}`)
	document, capabilities, _ := r.builtinForTarget(context.Background(), target, "parent_child", "phase_b_dispatch")
	if document.Cases[0].TagForNotifiers[0] != "ops-webhook" || len(capabilities.Notifiers) != 1 {
		t.Fatalf("document = %+v capabilities = %+v", document.Cases[0], capabilities)
	}
}

func TestScenarioWithoutNotifiersSkipsLookup(t *testing.T) {
	r, target, seen := notifierTarget(t, `{"name":"ops-webhook"}`)
	if names, _ := r.targetNotifiers(context.Background(), target, scenario.Builtin("flood")); names != nil || len(seen()) != 0 {
		t.Fatalf("names = %v requests = %v", names, seen())
	}
}

func TestSnapshotRecordsOSCARVersion(t *testing.T) {
	if got := (Diagnostic{OSCARVersion: oscar.UnknownVersion}).snapshot().OSCARVersion; got != oscar.UnknownVersion {
		t.Fatalf("version = %q", got)
	}
}

func TestPreviewUsesTargetNotifierAndRefusal(t *testing.T) {
	r, target, _ := notifierTarget(t, `{"name":"ops-webhook"}`)
	plan, err := r.PreviewBuiltin(context.Background(), target.ID, "parent_child", "phase_b_dispatch")
	if err != nil {
		t.Fatal(err)
	}
	if got := fmt.Sprint(plan.Cases[0].Rule); !strings.Contains(got, "ops-webhook") || strings.Contains(got, "email") {
		t.Fatalf("rule = %s", got)
	}
	if _, err := r.PreviewScenario(context.Background(), target.ID, scenario.Builtin("parent_child"), "phase_b_dispatch"); err == nil || !strings.Contains(err.Error(), `"email"`) {
		t.Fatalf("err = %v", err)
	}
}

func TestUnreadableNotifierListWarningReachesSnapshot(t *testing.T) {
	r, target, _ := notifierTarget(t, `not-json`)
	_, _, warning := r.builtinForTarget(context.Background(), target, "parent_child", "phase_b_dispatch")
	if warning == "" {
		t.Fatal("no warning")
	}
	if got := (Diagnostic{NotifierWarning: warning}).snapshot().NotifierWarning; got != warning {
		t.Fatalf("snapshot warning = %q", got)
	}
}
