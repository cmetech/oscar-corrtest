package workerclient_test

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/pem"
	"errors"
	"io"
	"log"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cmetech/oscar-corrtest/internal/campaign/lane"
	"github.com/cmetech/oscar-corrtest/internal/campaign/scenario"
	"github.com/cmetech/oscar-corrtest/internal/campaign/worker"
	"github.com/cmetech/oscar-corrtest/internal/campaign/workerapi"
	"github.com/cmetech/oscar-corrtest/internal/campaign/workerclient"
	"github.com/cmetech/oscar-corrtest/internal/domain"
	storage "github.com/cmetech/oscar-corrtest/internal/persistence/sqlite"
	"github.com/cmetech/oscar-corrtest/internal/version"
	"github.com/cmetech/oscar-corrtest/internal/web"
)

const token = "s3cret-worker-token-xyz"

type store struct {
	lane.Ledger
	db *storage.Database
}

func (s store) LaneLedger(ctx context.Context, id string) ([]domain.LaneRow, error) {
	return s.db.LaneLedger(ctx, id)
}
func (s store) RecordLaneTarget(ctx context.Context, id, host, boot string, at time.Time) error {
	return s.db.RecordLaneTarget(ctx, id, host, boot, at)
}
func (s store) LaneTarget(ctx context.Context, id string) (string, bool, error) {
	return s.db.LaneTarget(ctx, id)
}

// data serves the real worker routes from a real Manager.
type data struct {
	web.DataSource
	m *worker.Manager
}

func (d data) ReadyStatus() (bool, string)             { return true, "" }
func (d data) Info(ctx context.Context) workerapi.Info { return d.m.Info(ctx) }
func (d data) Start(ctx context.Context, s workerapi.LaneSpec) (workerapi.LaneStatus, error) {
	return d.m.Start(ctx, s)
}
func (d data) Heartbeat(ctx context.Context, id string) (workerapi.LaneStatus, error) {
	return d.m.Heartbeat(ctx, id)
}
func (d data) Stop(ctx context.Context, id string) (workerapi.LaneStatus, error) {
	if err := d.m.Stop(ctx, id); err != nil {
		return workerapi.LaneStatus{}, err
	}
	return d.m.Status(ctx, id)
}
func (d data) ResolveAll(ctx context.Context, id string) (workerapi.ResolveResult, error) {
	return d.m.ResolveAll(ctx, id)
}
func (d data) Fence(ctx context.Context, id string) (workerapi.FenceResult, error) {
	return d.m.Fence(ctx, id)
}
func (d data) Status(ctx context.Context, id string) (workerapi.LaneStatus, error) {
	return d.m.Status(ctx, id)
}
func (d data) Ledger(ctx context.Context, id string, w io.Writer) error {
	return d.m.Ledger(ctx, id, w)
}

func writePEM(t *testing.T, dir, name string, s *httptest.Server) string {
	t.Helper()
	p := filepath.Join(dir, name)
	b := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: s.Certificate().Raw})
	if err := os.WriteFile(p, b, 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

// setup returns a client for a real handler + manager + sqlite, with a fake OSCAR ingest endpoint.
func setup(t *testing.T) (*workerclient.Client, string, string, string) {
	t.Helper()
	return setupWithClock(t, worker.RealClock{})
}

func setupWithClock(t *testing.T, clock lane.Clock) (*workerclient.Client, string, string, string) {
	t.Helper()
	dir := t.TempDir()
	oscar := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { oscarHits.Add(1); w.WriteHeader(200) }))
	t.Cleanup(oscar.Close)
	db, err := storage.Open(context.Background(), filepath.Join(dir, "w.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	target := domain.Target{BaseURL: oscar.URL, TLS: domain.TLSPolicy{CAPath: writePEM(t, dir, "oscar.pem", oscar)}}
	m := worker.NewManager(store{Ledger: storage.NewLaneLedger(db), db: db}, target, clock, time.Minute)
	t.Cleanup(m.Shutdown)
	h, err := web.NewHandlerWithCampaign(version.Info{}, data{m: m}, web.Security{Mode: web.SecurityBearer, BearerToken: []byte(token), SecureCookies: true}, true)
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewTLSServer(h)
	t.Cleanup(srv.Close)
	tokFile := filepath.Join(dir, "token")
	if err := os.WriteFile(tokFile, []byte(token+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	c, err := workerclient.New(srv.URL, tokFile, writePEM(t, dir, "worker.pem", srv))
	if err != nil {
		t.Fatal(err)
	}
	return c, oscar.URL, dir, srv.URL
}

// roundTripClock lets the protocol fixture send three events, then keeps the
// lane running until Stop cancels it. Disk/TLS latency is not a pacing assertion
// in this test; the lane tests separately enforce lateness and no-catch-up rules.
type roundTripClock struct {
	mu        sync.Mutex
	now       time.Time
	remaining int
}

func (c *roundTripClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *roundTripClock) SleepUntil(ctx context.Context, due time.Time) bool {
	if ctx.Err() != nil {
		return false
	}
	c.mu.Lock()
	if c.remaining > 0 {
		c.remaining--
		if due.After(c.now) {
			c.now = due
		}
		c.mu.Unlock()
		return true
	}
	c.mu.Unlock()
	<-ctx.Done()
	return false
}

func TestRoundTripClockBoundsProgressAndCancels(t *testing.T) {
	start := time.Now()
	c := &roundTripClock{now: start, remaining: 3}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	for _, due := range []time.Time{start, start.Add(time.Second), start} {
		if !c.SleepUntil(ctx, due) {
			t.Fatal("clock rejected an admitted event")
		}
	}
	want := start.Add(time.Second)
	if got := c.Now(); !got.Equal(want) {
		t.Fatalf("clock moved backwards: %v", got)
	}
	done := make(chan bool, 1)
	go func() { done <- c.SleepUntil(ctx, start.Add(time.Hour)) }()
	select {
	case <-done:
		t.Fatal("fourth event must wait for cancellation")
	case <-time.After(10 * time.Millisecond):
	}
	// Now must remain available while SleepUntil blocks, and wallclock delay
	// must not advance logical time into the fixture's remaining events.
	if got := c.Now(); !got.Equal(want) {
		t.Fatalf("blocked clock advanced: %v", got)
	}
	cancel()
	select {
	case admitted := <-done:
		if admitted {
			t.Fatal("cancellation admitted another event")
		}
	case <-time.After(time.Second):
		t.Fatal("cancellation did not release the clock")
	}
	fresh := &roundTripClock{now: start, remaining: 3}
	if fresh.SleepUntil(ctx, want) || fresh.remaining != 3 || !fresh.Now().Equal(start) {
		t.Fatal("canceled context consumed an event or advanced time")
	}
}

func TestClientRoundTrip(t *testing.T) {
	clock := &roundTripClock{now: time.Now().Truncate(time.Millisecond), remaining: 3}
	c, oscarURL, _, _ := setupWithClock(t, clock)
	ctx := context.Background()
	info, err := c.Info(ctx)
	if err != nil || info.Now.IsZero() || !info.Now.Equal(clock.Now()) {
		t.Fatalf("info %+v err %v", info, err)
	}
	params, _ := json.Marshal(workerapi.BaselineParams{TargetURL: oscarURL, Seed: 1, Duration: time.Second,
		Baseline: scenario.BaselineSpec{Rate: 20, UniqueRatio: 1, PoolSize: 10, Instances: 2,
			Severity: map[string]float64{"critical": 1}, ResolveAfter: time.Hour, TicketEveryNth: 1, TicketTo: time.Hour}})
	spec := workerapi.LaneSpec{ID: "c1-baseline", CampaignID: "c1", Kind: "baseline", Params: params, ExpectedBootID: info.BootID}
	st, err := c.Start(ctx, spec)
	if err != nil || st.ID != spec.ID {
		t.Fatalf("start %+v %v", st, err)
	}
	if _, err := c.Start(ctx, spec); !errors.Is(err, workerapi.ErrLaneExists) || !asCode(err, 409, "lane_exists") {
		t.Fatalf("second start: %v", err)
	}
	if hb, err := c.Heartbeat(ctx, spec.ID); err != nil || hb.State != "running" || hb.ID != spec.ID {
		t.Fatalf("heartbeat must carry the lane state: %+v %v", hb, err)
	}
	for i := 0; i < 100; i++ {
		if st, err = c.Status(ctx, spec.ID); err != nil || st.Sent >= 3 {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if err != nil || st.Sent != 3 || st.Missed != 0 {
		t.Fatalf("status %+v %v", st, err)
	}
	if st, err = c.Stop(ctx, spec.ID); err != nil || st.State != "stopped" {
		t.Fatalf("stop %+v %v", st, err)
	}
	res, err := c.ResolveAll(ctx, spec.ID)
	if err != nil || res.Resolved != 3 || res.Remaining != 0 {
		t.Fatalf("resolve-all %+v %v", res, err)
	}
	var buf bytes.Buffer
	if err := c.Ledger(ctx, spec.ID, &buf); err != nil {
		t.Fatal(err)
	}
	ticketed, resolved := 0, 0
	for _, line := range strings.Split(strings.TrimSpace(buf.String()), "\n") {
		var row struct {
			Kind   string `json:"kind"`
			Ticket bool   `json:"ticket"`
			Status int    `json:"status"`
		}
		if err := json.Unmarshal([]byte(line), &row); err != nil || row.Kind == "end" {
			t.Fatalf("bad ledger line %q: %v", line, err)
		}
		if row.Kind == "firing" && row.Ticket {
			ticketed++
		}
		if row.Kind == "resolve" && row.Status >= 200 && row.Status < 300 {
			resolved++
		}
	}
	if ticketed != 3 || resolved != 3 {
		t.Fatalf("want three ticketed firings and accepted resolves, got %d/%d:\n%s", ticketed, resolved, buf.String())
	}
	if _, err := c.Status(ctx, "nope"); !errors.Is(err, workerapi.ErrLaneNotFound) {
		t.Fatalf("want ErrLaneNotFound, got %v", err)
	}
}

func asCode(err error, status int, code string) bool {
	var ae *workerclient.APIError
	return errors.As(err, &ae) && ae.Status == status && ae.Code == code
}

func TestClientRejectsUntrustedCert(t *testing.T) {
	_, _, dir, srvURL := setup(t)
	// httptest servers all share one built-in cert, so "wrong CA" is modelled by
	// trusting only the system roots (no CA file), which cannot verify the worker.
	bad, err := workerclient.New(srvURL, filepath.Join(dir, "token"), "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := bad.Info(context.Background()); err == nil || !strings.Contains(err.Error(), "x509") {
		t.Fatalf("want x509 error, got %v", err)
	}
}

func TestClientNeverLogsToken(t *testing.T) {
	c, _, dir, srvURL := setup(t)
	var logs bytes.Buffer
	log.SetOutput(&logs)
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	defer func() { log.SetOutput(os.Stderr); slog.SetDefault(old) }()

	wrong := filepath.Join(dir, "wrong") // a 401 must not echo the token either
	_ = os.WriteFile(wrong, []byte("not-"+token), 0o600)
	badTok, err := workerclient.New(srvURL, wrong, filepath.Join(dir, "worker.pem"))
	if err != nil {
		t.Fatal(err)
	}
	var errs []string
	_, e1 := c.Status(context.Background(), "nope")
	errs = append(errs, e1.Error())
	_, err = badTok.Heartbeat(context.Background(), "x")
	if !asCode(err, 401, "unauthorized") {
		t.Fatalf("want 401 unauthorized, got %v", err)
	}
	errs = append(errs, err.Error())
	for _, e := range errs {
		if strings.Contains(e, token) || strings.Contains(e, "not-"+token) {
			t.Fatalf("token in error: %s", e)
		}
	}
	if strings.Contains(logs.String(), token) {
		t.Fatal("token in logs")
	}
}

func TestLedgerTruncatedAndFailedEnd(t *testing.T) {
	for name, body := range map[string]string{
		"truncated": "{\"seq\":0}\n",
		"partial":   "{\"seq\":0}\n{\"type\":\"end\",\"ok\":tr",
		"failed":    "{\"seq\":0}\n{\"type\":\"end\",\"ok\":false,\"error\":\"boom\"}\n",
	} {
		srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, body) }))
		dir := t.TempDir()
		tok := filepath.Join(dir, "t")
		_ = os.WriteFile(tok, []byte(token), 0o600)
		c, err := workerclient.New(srv.URL, tok, writePEM(t, dir, "ca.pem", srv))
		if err != nil {
			t.Fatal(err)
		}
		var buf bytes.Buffer
		if err := c.Ledger(context.Background(), "x", &buf); err == nil {
			t.Fatalf("%s: want error", name)
		}
		srv.Close()
	}
	// ok end: no error, end record not copied
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, "{\"seq\":0}\n{\"type\":\"end\",\"ok\":true}\n")
	}))
	defer srv.Close()
	dir := t.TempDir()
	tok := filepath.Join(dir, "t")
	_ = os.WriteFile(tok, []byte(token), 0o600)
	c, _ := workerclient.New(srv.URL, tok, writePEM(t, dir, "ca.pem", srv))
	var buf bytes.Buffer
	if err := c.Ledger(context.Background(), "x", &buf); err != nil || buf.String() != "{\"seq\":0}\n" {
		t.Fatalf("%q %v", buf.String(), err)
	}
}

func TestHeartbeatTimesOut(t *testing.T) {
	block := make(chan struct{})
	srv := httptest.NewTLSServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { <-block }))
	defer srv.Close()
	defer close(block)
	dir := t.TempDir()
	tok := filepath.Join(dir, "t")
	_ = os.WriteFile(tok, []byte(token), 0o600)
	c, _ := workerclient.New(srv.URL, tok, writePEM(t, dir, "ca.pem", srv))
	c.SetTimeouts(200*time.Millisecond, time.Second, time.Second)
	start := time.Now()
	if _, err := c.Heartbeat(context.Background(), "x"); err == nil || time.Since(start) > 2*time.Second {
		t.Fatalf("want quick timeout error, got %v after %v", err, time.Since(start))
	}
}

func TestLedgerLineCap(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, strings.Repeat("x", 70<<10)+"\n")
	}))
	defer srv.Close()
	dir := t.TempDir()
	tok := filepath.Join(dir, "t")
	_ = os.WriteFile(tok, []byte(token), 0o600)
	c, _ := workerclient.New(srv.URL, tok, writePEM(t, dir, "ca.pem", srv))
	if err := c.Ledger(context.Background(), "x", io.Discard); !errors.Is(err, workerclient.ErrLedgerLineTooLong) {
		t.Fatalf("got %v", err)
	}
}

func TestBearerRequiredIsTyped(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(401)
		_, _ = io.WriteString(w, `{"error":{"code":"bearer_required","message":"m"}}`)
	}))
	defer srv.Close()
	dir := t.TempDir()
	tok := filepath.Join(dir, "t")
	_ = os.WriteFile(tok, []byte(token), 0o600)
	c, _ := workerclient.New(srv.URL, tok, writePEM(t, dir, "ca.pem", srv))
	if _, err := c.Heartbeat(context.Background(), "x"); !asCode(err, 401, "bearer_required") {
		t.Fatalf("got %v", err)
	}
}

func TestLedgerTotalCap(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		for i := 0; i < 10; i++ {
			_, _ = io.WriteString(w, "{\"seq\":0}\n")
		}
		_, _ = io.WriteString(w, "{\"type\":\"end\",\"ok\":true}\n")
	}))
	defer srv.Close()
	dir := t.TempDir()
	tok := filepath.Join(dir, "t")
	_ = os.WriteFile(tok, []byte(token), 0o600)
	c, _ := workerclient.New(srv.URL, tok, writePEM(t, dir, "ca.pem", srv))
	c.SetMaxStream(30)
	if err := c.Ledger(context.Background(), "x", io.Discard); !errors.Is(err, workerclient.ErrLedgerTooLarge) {
		t.Fatalf("got %v", err)
	}
}
