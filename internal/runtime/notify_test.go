package runtime

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cmetech/oscar-corrtest/internal/config"
	"github.com/cmetech/oscar-corrtest/internal/domain"
	"github.com/cmetech/oscar-corrtest/internal/notify"
	"github.com/cmetech/oscar-corrtest/internal/version"
)

func notifyRuntime(webhook string, logs *bytes.Buffer) *Runtime {
	env := map[string]string{notify.WebhookEnv: "env:TEST_SLACK_URL", "TEST_SLACK_URL": webhook}
	return &Runtime{getenv: func(k string) string { return env[k] }, logger: slog.New(slog.NewJSONHandler(logs, nil))}
}

func finishedRun() domain.Run {
	start := time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)
	end := start.Add(time.Minute)
	return domain.Run{ID: "crt_01", Status: domain.RunCompleted, Verdict: domain.VerdictPass, StartedAt: &start, EndedAt: &end}
}

func TestNotifyFinishedPostsOneLine_AC2(t *testing.T) {
	var posts atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { posts.Add(1) }))
	defer server.Close()
	var logs bytes.Buffer
	notifyRuntime(server.URL+"/services/secret", &logs).notifyFinished(context.Background(), finishedRun(), "builtin:flood")
	if posts.Load() != 1 || strings.Contains(logs.String(), "secret") {
		t.Fatalf("posts=%d logs=%s", posts.Load(), logs.String())
	}
}

func TestNotifyFinishedLogsFailureWithoutWebhook_AC3_AC4(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusInternalServerError) }))
	defer server.Close()
	ctx := context.Background()
	var logs bytes.Buffer
	env := map[string]string{notify.WebhookEnv: "env:TEST_SLACK_URL", "TEST_SLACK_URL": server.URL + "/services/secret"}
	r, err := OpenWithOptions(ctx, config.Settings{DataDir: t.TempDir()}, version.Info{Version: "test"},
		Options{Logger: slog.New(slog.NewJSONHandler(&logs, nil))})
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	r.getenv = func(k string) string { return env[k] }
	target, err := r.CreateTarget(ctx, domain.TargetInput{DisplayName: "Lab", BaseURL: "https://oscar.example", APIProfile: "public-v1"})
	if err != nil {
		t.Fatal(err)
	}
	created, err := r.history.CreateRun(ctx, target.ID, "", "test")
	if err != nil {
		t.Fatal(err)
	}
	for _, next := range []domain.RunStatus{domain.RunCancelling, domain.RunCleaningUp} {
		if err := r.database.TransitionRun(ctx, created.ID, next, time.Now().UTC(), "test"); err != nil {
			t.Fatal(err)
		}
	}
	if err := r.database.CompleteRun(ctx, created.ID, domain.VerdictPass, domain.CleanupClean, []byte(`{}`), "", time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	before, err := r.GetRun(ctx, created.ID)
	if err != nil {
		t.Fatal(err)
	}
	logs.Reset()
	r.notifyFinished(ctx, before, "builtin:flood")
	if !strings.Contains(logs.String(), "slack notification failed") || strings.Contains(logs.String(), "secret") || strings.Contains(logs.String(), server.URL) {
		t.Fatalf("logs=%s", logs.String())
	}
	after, err := r.GetRun(ctx, created.ID)
	if err != nil || after.Verdict != domain.VerdictPass || after.CleanupStatus != domain.CleanupClean || after.Status != before.Status {
		t.Fatalf("stored run changed: %+v %v", after, err)
	}
}

func TestNotifyCampaignPostsOneLineAndOnlyLogsFailure(t *testing.T) {
	var bodies []string
	status := http.StatusOK
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		bodies = append(bodies, string(b))
		w.WriteHeader(status)
	}))
	defer server.Close()
	start := time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)
	c := domain.Campaign{ID: "camp_01", ScenarioID: "alerting-day@v4", Status: domain.CampaignCompleted, Verdict: domain.VerdictFail, StartedAt: start, EndedAt: start.Add(time.Hour)}
	var logs bytes.Buffer
	r := notifyRuntime(server.URL+"/services/secret", &logs)
	r.NotifyCampaign(context.Background(), c)
	if len(bodies) != 1 || !strings.Contains(bodies[0], "CorrTest campaign camp_01 (alerting-day@v4): FAIL in 1h0m0s") || logs.Len() != 0 {
		t.Fatalf("bodies=%v logs=%s", bodies, logs.String())
	}
	status = http.StatusBadGateway
	r.NotifyCampaign(context.Background(), c)
	if !strings.Contains(logs.String(), "slack notification failed") || !strings.Contains(logs.String(), "camp_01") || strings.Contains(logs.String(), "secret") {
		t.Fatalf("logs=%s", logs.String())
	}
}

func TestNotifyFinishedSkipsWithoutReference_AC2(t *testing.T) {
	var logs bytes.Buffer
	r := &Runtime{getenv: func(string) string { return "" }, logger: slog.New(slog.NewJSONHandler(&logs, nil))}
	r.notifyFinished(context.Background(), finishedRun(), "x")
	if logs.Len() != 0 {
		t.Fatalf("logs=%s", logs.String())
	}
}
