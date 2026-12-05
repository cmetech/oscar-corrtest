package command

import (
	"bytes"
	"context"
	"fmt"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cmetech/oscar-corrtest/internal/config"
	"github.com/cmetech/oscar-corrtest/internal/domain"
	appruntime "github.com/cmetech/oscar-corrtest/internal/runtime"
	"github.com/cmetech/oscar-corrtest/internal/scenario"
	"github.com/cmetech/oscar-corrtest/internal/version"
	"github.com/cmetech/oscar-corrtest/internal/web"
)

// testService is the service side: it owns runs and records what clients asked.
type testService struct {
	web.DataSource
	mu        sync.Mutex
	runs      map[string]domain.Run
	started   []string
	cancelled []string
	polls     int
}

func (s *testService) ReadyStatus() (bool, string) { return true, "" }
func (s *testService) GetRun(_ context.Context, id string) (domain.Run, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.polls++
	run, ok := s.runs[id]
	if !ok {
		return domain.Run{}, appruntime.ErrCampaignNotFound
	}
	if s.polls > 1 && run.Status != domain.RunCompleted { // finishes on the second poll
		run.Status, run.Verdict, run.CleanupStatus = domain.RunCompleted, domain.VerdictPass, domain.CleanupClean
		s.runs[id] = run
	}
	return run, nil
}
func (s *testService) ListRuns(context.Context, domain.RunFilter) ([]domain.Run, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []domain.Run{}
	for _, r := range s.runs {
		out = append(out, r)
	}
	return out, nil
}
func (s *testService) StartBuiltin(_ context.Context, target, pattern, mode string) (domain.Run, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.started = append(s.started, target+"/"+pattern+"/"+mode)
	run := domain.Run{ID: "run_svc", TargetID: target, Status: domain.RunInjecting, CleanupStatus: domain.CleanupUnknown}
	s.runs[run.ID] = run
	return run, nil
}
func (s *testService) StartScenario(_ context.Context, target string, doc scenario.Scenario, mode string) (domain.Run, error) {
	return s.StartBuiltin(context.Background(), target, doc.Pattern, mode)
}
func (s *testService) CancelRun(_ context.Context, id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.cancelled = append(s.cancelled, id)
	run := s.runs[id]
	run.Status = domain.RunCancelling
	s.runs[id] = run
	return nil
}

// holdLock opens a real runtime on dir, as the running service does.
func holdLock(t *testing.T, dir string) {
	t.Helper()
	rt, err := appruntime.Open(context.Background(), config.Settings{DataDir: dir, ListenAddress: "127.0.0.1:0"}, version.Info{Version: "test"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = rt.Close() })
}

func routingApp(t *testing.T, dir, listen string) (*App, *bytes.Buffer, *bytes.Buffer, *int) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	opened := 0
	open := func(context.Context, config.Settings) (ApplicationRuntime, error) {
		opened++
		return &fakeRuntime{}, nil
	}
	app := NewConfigured(&stdout, &stderr, version.Info{}, nil, open, func(k string) string {
		switch k {
		case "OSCAR_CORRTEST_DATA_DIR":
			return dir
		case "OSCAR_CORRTEST_LISTEN":
			return listen
		case "HOME":
			return t.TempDir()
		}
		return ""
	})
	return app, &stdout, &stderr, &opened
}

// TestCLIRoutesRunStopAndStatusThroughTheService is AC-1 and AC-3: with the
// service holding the state lock, run, runs show/list and runs stop call the
// service API and never open the ledger.
func TestCLIRoutesRunStopAndStatusThroughTheService(t *testing.T) {
	runPollInterval = time.Millisecond
	dir := t.TempDir()
	holdLock(t, dir)
	svc := &testService{runs: map[string]domain.Run{}}
	// The real server, with the loopback Host guard and no authentication (OSC-474).
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := l.Addr().(*net.TCPAddr).Port
	_ = l.Close()
	listen := fmt.Sprintf("localhost:%d", port) // as configured; the client must send an IP literal Host
	sctx, stop := context.WithCancel(context.Background())
	defer stop()
	go func() { _ = web.Run(sctx, web.Options{ListenAddress: fmt.Sprintf("127.0.0.1:%d", port), Data: svc}) }()
	ctx := context.Background()
	for i := 0; i < 200; i++ {
		if c, err := net.Dial("tcp", fmt.Sprintf("127.0.0.1:%d", port)); err == nil {
			_ = c.Close()
			break
		}
		time.Sleep(10 * time.Millisecond)
	}

	app, stdout, stderr, opened := routingApp(t, dir, listen)
	if code := app.Run(ctx, []string{"run", "builtin:flood", "--target", "tgt_1", "--pipeline-mode", "phase_b_dispatch"}); code != 0 {
		t.Fatalf("run exit %d: %s", code, stderr)
	}
	if !strings.Contains(stdout.String(), "Run: run_svc") || !strings.Contains(stdout.String(), "Cleanup: CLEAN") {
		t.Fatalf("run output: %s", stdout)
	}
	if len(svc.started) != 1 || svc.started[0] != "tgt_1/flood/phase_b_dispatch" {
		t.Fatalf("service starts %v", svc.started)
	}
	for _, args := range [][]string{{"runs", "show", "run_svc"}, {"runs", "list"}, {"runs", "stop", "run_svc"}} {
		stdout.Reset()
		if code := app.Run(ctx, args); code != 0 {
			t.Fatalf("%v exit %d: %s", args, code, stderr)
		}
		if !strings.Contains(stdout.String(), "run_svc") {
			t.Fatalf("%v output: %s", args, stdout)
		}
	}
	if len(svc.cancelled) != 1 || svc.cancelled[0] != "run_svc" {
		t.Fatalf("service stops %v", svc.cancelled)
	}
	if *opened != 0 {
		t.Fatalf("the CLI opened the ledger %d times while the service ran", *opened)
	}
}

// TestCLIServiceNotRunning is AC-2: the lock is held but no service answers,
// or no service runs at all for a stop: a clear error, nothing opened.
func TestCLIServiceNotRunning(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	closed := l.Addr().String()
	_ = l.Close()
	ctx := context.Background()

	locked := t.TempDir()
	holdLock(t, locked)
	app, _, stderr, opened := routingApp(t, locked, closed)
	for _, args := range [][]string{{"run", "builtin:flood", "--target", "t", "--pipeline-mode", "phase_b_dispatch"}, {"runs", "show", "r"}, {"runs", "stop", "r"}} {
		stderr.Reset()
		if code := app.Run(ctx, args); code != 1 || !strings.Contains(stderr.String(), "service is not running") {
			t.Fatalf("%v: exit %d stderr %s", args, code, stderr)
		}
	}
	free := t.TempDir()
	app, _, stderr, opened2 := routingApp(t, free, closed)
	if code := app.Run(ctx, []string{"runs", "stop", "r"}); code != 1 || !strings.Contains(stderr.String(), "service is not running") {
		t.Fatalf("stop without a service: exit %d stderr %s", code, stderr)
	}
	if *opened+*opened2 != 0 {
		t.Fatal("the ledger was opened")
	}
}

type pendingRuntime struct {
	fakeRuntime
	why      string
	executed bool
}

func (p *pendingRuntime) PendingRecovery(context.Context, string) (string, error) { return p.why, nil }
func (p *pendingRuntime) ExecuteBuiltin(context.Context, string, string, string) (domain.Run, error) {
	p.executed = true
	return domain.Run{ID: "run_local", Status: domain.RunCompleted, Verdict: domain.VerdictPass, CleanupStatus: domain.CleanupClean}, nil
}

// TestStandaloneRunRefusedWhileRecoveryPending is AC-6: with no service, a
// standalone run takes the state lock and refuses while a reservation or
// recovery is pending; with neither it runs.
func TestStandaloneRunRefusedWhileRecoveryPending(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct {
		why  string
		code int
	}{{"target t is reserved by campaign camp_1 until its cleanup is verified", 3}, {"", 0}} {
		var stdout, stderr bytes.Buffer
		rt := &pendingRuntime{why: tc.why}
		dir := t.TempDir()
		app := NewConfigured(&stdout, &stderr, version.Info{}, nil, func(context.Context, config.Settings) (ApplicationRuntime, error) { return rt, nil },
			func(k string) string {
				switch k {
				case "OSCAR_CORRTEST_DATA_DIR":
					return dir
				case "HOME":
					return dir
				}
				return ""
			})
		code := app.Run(ctx, []string{"run", "builtin:flood", "--target", "t", "--pipeline-mode", "phase_b_dispatch"})
		if code != tc.code || rt.executed == (tc.why != "") {
			t.Fatalf("why=%q: exit %d executed=%v stderr=%s", tc.why, code, rt.executed, stderr.String())
		}
		if tc.why != "" && !strings.Contains(stderr.String(), "camp_1") {
			t.Fatalf("reason missing: %s", stderr.String())
		}
	}
}
