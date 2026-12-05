package runtime

import (
	"bytes"
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cmetech/oscar-corrtest/internal/domain"
	"github.com/cmetech/oscar-corrtest/internal/notify"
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
	var logs bytes.Buffer
	run := finishedRun()
	notifyRuntime(server.URL+"/services/secret", &logs).notifyFinished(context.Background(), run, "builtin:flood")
	if !strings.Contains(logs.String(), "slack notification failed") || strings.Contains(logs.String(), "secret") || strings.Contains(logs.String(), server.URL) {
		t.Fatalf("logs=%s", logs.String())
	}
	if run.Verdict != domain.VerdictPass {
		t.Fatal("verdict changed")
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
