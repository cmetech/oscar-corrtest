package command

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cmetech/oscar-corrtest/internal/domain"
	"github.com/cmetech/oscar-corrtest/internal/web"
)

// TestDetachedRunAndWatch is AC-1, AC-2 and AC-3 against the real server: a
// detached start prints the run ID as JSON, a retry with the same client
// request ID returns that run without a second start, and runs watch follows
// it to PASS with exit 0.
func TestDetachedRunAndWatch(t *testing.T) {
	runPollInterval = time.Millisecond
	dir := t.TempDir()
	holdLock(t, dir)
	svc := &testService{runs: map[string]domain.Run{}}
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := l.Addr().(*net.TCPAddr).Port
	_ = l.Close()
	sctx, stop := context.WithCancel(context.Background())
	defer stop()
	go func() { _ = web.Run(sctx, web.Options{ListenAddress: fmt.Sprintf("127.0.0.1:%d", port), Data: svc}) }()
	for i := 0; i < 200; i++ {
		if c, err := net.Dial("tcp", fmt.Sprintf("127.0.0.1:%d", port)); err == nil {
			_ = c.Close()
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	ctx := context.Background()
	app, stdout, stderr, opened := routingApp(t, dir, fmt.Sprintf("127.0.0.1:%d", port))
	start := []string{"run", "builtin:flood", "--target", "tgt_1", "--pipeline-mode", "phase_b_dispatch", "--detach", "--client-request-id", "req-1", "--output", "json"}
	for try := 0; try < 2; try++ {
		stdout.Reset()
		if code := app.Run(ctx, start); code != 0 {
			t.Fatalf("detach exit %d: %s", code, stderr)
		}
		var out struct{ Data struct{ ID, Status string } }
		if err := json.Unmarshal(stdout.Bytes(), &out); err != nil || out.Data.ID != "run_svc" {
			t.Fatalf("detach output %q: %v", stdout, err)
		}
	}
	if len(svc.started) != 1 {
		t.Fatalf("a retried start created a second run: %v", svc.started)
	}
	stdout.Reset()
	if code := app.Run(ctx, []string{"runs", "watch", "run_svc", "--output", "json"}); code != 0 {
		t.Fatalf("watch exit %d: %s", code, stderr)
	}
	if !strings.Contains(stdout.String(), `"status":"COMPLETED"`) {
		t.Fatalf("watch output: %s", stdout)
	}
	// AC-4: the detached run is an ordinary service run, listed like any other.
	stdout.Reset()
	if code := app.Run(ctx, []string{"runs", "list"}); code != 0 || !strings.Contains(stdout.String(), "run_svc") {
		t.Fatalf("list exit %d: %s", code, stdout)
	}
	if *opened != 0 {
		t.Fatal("the CLI opened the ledger while the service ran")
	}
}

// TestWatchReconnectsAfterDroppedConnection is AC-3: a dropped connection is
// retried and the watch still reaches the verdict.
func TestWatchReconnectsAfterDroppedConnection(t *testing.T) {
	runPollInterval = time.Millisecond
	var n atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch n.Add(1) {
		case 1:
			fmt.Fprint(w, `{"data":{"id":"r1","status":"INJECTING","cleanupStatus":"UNKNOWN"}}`)
		case 2:
			conn, _, _ := w.(http.Hijacker).Hijack()
			_ = conn.Close() // drop the connection mid-watch
		default:
			fmt.Fprint(w, `{"data":{"id":"r1","status":"COMPLETED","verdict":"FAIL","cleanupStatus":"CLEAN"}}`)
		}
	}))
	defer srv.Close()
	var stdout, stderr bytes.Buffer
	app := &App{stdout: &stdout, stderr: &stderr}
	code := app.watchRun(context.Background(), &serviceClient{base: srv.URL, http: srv.Client()}, "r1", "human")
	if code != 1 || n.Load() < 3 {
		t.Fatalf("exit %d after %d requests: %s %s", code, n.Load(), stdout.String(), stderr.String())
	}
	if !strings.Contains(stdout.String(), "INJECTING") || !strings.Contains(stdout.String(), "COMPLETED") {
		t.Fatalf("progress: %s", stdout.String())
	}
}

// TestWatchExitCodes is AC-3: one documented code per terminal state, 0 only on PASS.
func TestWatchExitCodes(t *testing.T) {
	for _, tc := range []struct {
		run  domain.Run
		code int
	}{
		{domain.Run{Status: domain.RunCompleted, Verdict: domain.VerdictPass, CleanupStatus: domain.CleanupClean}, 0},
		{domain.Run{Status: domain.RunCompleted, Verdict: domain.VerdictFail, CleanupStatus: domain.CleanupClean}, 1},
		{domain.Run{Status: domain.RunCompleted, Verdict: domain.VerdictInconclusive, CleanupStatus: domain.CleanupClean}, 2},
		{domain.Run{Status: domain.RunCompleted, Verdict: domain.VerdictSkipped, CleanupStatus: domain.CleanupNotRequired}, 2},
		{domain.Run{Status: domain.RunCompleted, Verdict: domain.VerdictError, CleanupStatus: domain.CleanupClean}, 3},
		{domain.Run{Status: domain.RunInterrupted, CleanupStatus: domain.CleanupNotRequired}, 3},
		{domain.Run{Status: domain.RunCompleted, Verdict: domain.VerdictPass, CleanupStatus: domain.CleanupDirty}, 4},
	} {
		if got := watchExitCode(tc.run); got != tc.code {
			t.Errorf("%+v: exit %d, want %d", tc.run, got, tc.code)
		}
	}
}
