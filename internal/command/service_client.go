package command

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/cmetech/oscar-corrtest/internal/config"
	"github.com/cmetech/oscar-corrtest/internal/domain"
	appruntime "github.com/cmetech/oscar-corrtest/internal/runtime"
)

const serviceNotRunning = "the CorrTest service is not running; start it with 'oscar-corrtest service start' (nothing was changed)"

// runPollInterval is how often a foreground run polls the service.
var runPollInterval = 2 * time.Second

// serviceClient calls the local CorrTest service's JSON API (OSC-493: the
// service owns runs; the CLI is its client).
type serviceClient struct {
	base string
	http *http.Client
}

func newServiceClient(listen string) *serviceClient {
	host, port, err := net.SplitHostPort(listen)
	if err != nil {
		host, port = listen, ""
	}
	// The service's Host guard accepts only an IP literal on a loopback listener.
	if ip := net.ParseIP(host); host == "" || strings.EqualFold(host, "localhost") || ip != nil && ip.IsUnspecified() {
		host = "127.0.0.1"
	}
	hostport := host
	if port != "" {
		hostport = net.JoinHostPort(host, port)
	}
	return &serviceClient{base: "http://" + hostport, http: &http.Client{Timeout: 30 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
}

func (c *serviceClient) call(ctx context.Context, method, path string, body, out any) error {
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.base+path, rd)
	if err != nil {
		return err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
	if resp.StatusCode/100 != 2 {
		return decodeAPIFailure(resp.StatusCode, raw)
	}
	if out == nil {
		return nil
	}
	var env struct {
		Data json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(raw, &env); err != nil {
		return fmt.Errorf("decode service response: %w", err)
	}
	return json.Unmarshal(env.Data, out)
}

func (c *serviceClient) ready(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.base+"/readyz", nil)
	if err != nil {
		return err
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("readiness returned %d", resp.StatusCode)
	}
	return nil
}

// openOrService routes a run, stop or status command. When another process
// holds the state lock the command becomes a client of the service at the
// configured listen address and never opens the ledger (AC-1); if no service
// answers there it fails and changes nothing (AC-2). Otherwise the runtime is
// opened standalone.
func (a *App) openOrService(ctx context.Context, overrides config.Overrides) (ApplicationRuntime, *serviceClient, int) {
	if a.open == nil {
		fmt.Fprintln(a.stderr, "durable runtime is unavailable")
		return nil, nil, 1
	}
	settings, err := config.Load(a.getenv, overrides)
	if err != nil {
		fmt.Fprintf(a.stderr, "configuration: %v\n", err)
		return nil, nil, 2
	}
	err = appruntime.ProbeStateLock(settings.DataDir)
	var rt ApplicationRuntime
	if err == nil {
		rt, err = a.open(ctx, settings) // the service may have taken the lock since the probe
	}
	if errors.Is(err, appruntime.ErrStateLocked) {
		if svc := a.serviceFor(ctx, settings, err); svc != nil {
			return nil, svc, 0
		}
		return nil, nil, 1
	}
	if err != nil {
		fmt.Fprintf(a.stderr, "open runtime: %v\n", err)
		return nil, nil, 1
	}
	return rt, nil, 0
}

// serviceFor returns the service client, or nil after printing why there is none.
func (a *App) serviceFor(ctx context.Context, settings config.Settings, lockErr error) *serviceClient {
	if !errors.Is(lockErr, appruntime.ErrStateLocked) {
		fmt.Fprintf(a.stderr, "open runtime: %v\n", lockErr)
		return nil
	}
	svc := newServiceClient(settings.ListenAddress)
	if err := svc.ready(ctx); err != nil {
		fmt.Fprintf(a.stderr, "%s: no service answers at %s (%v); %v\n", serviceNotRunning, svc.base, err, lockErr)
		return nil
	}
	return svc
}

// serviceOnly returns the service client for commands that need the running
// service (stop). It never opens the ledger.
func (a *App) serviceOnly(ctx context.Context, overrides config.Overrides) (*serviceClient, int) {
	settings, err := config.Load(a.getenv, overrides)
	if err != nil {
		fmt.Fprintf(a.stderr, "configuration: %v\n", err)
		return nil, 2
	}
	err = appruntime.ProbeStateLock(settings.DataDir)
	if err == nil {
		fmt.Fprintln(a.stderr, serviceNotRunning)
		return nil, 1
	}
	if svc := a.serviceFor(ctx, settings, err); svc != nil {
		return svc, 0
	}
	return nil, 1
}

// waitRun polls the service until the run is terminal.
func (c *serviceClient) waitRun(ctx context.Context, id string) (domain.Run, error) {
	for {
		var run domain.Run
		if err := c.call(ctx, http.MethodGet, "/api/v1/runs/"+url.PathEscape(id), nil, &run); err != nil {
			return run, err
		}
		if run.Status == domain.RunCompleted || run.Status == domain.RunInterrupted {
			return run, nil
		}
		select {
		case <-ctx.Done():
			return run, ctx.Err()
		case <-time.After(runPollInterval):
		}
	}
}
