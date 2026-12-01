package historyqual

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"github.com/cmetech/oscar-corrtest/internal/oscar"
	"io"
	"net"
	"net/http"
	"net/url"
	"reflect"
	"time"
)

// Entry is the secret-free append-only operator evidence record.
type Entry struct {
	Database   *DatabaseInfo `json:"database,omitempty"`
	PlanDigest string        `json:"planDigest,omitempty"`
	Sequence   int           `json:"sequence"`
	At         time.Time     `json:"at"`
	Kind       string        `json:"kind"`
	EventID    string        `json:"eventId,omitempty"`
	Endpoint   string        `json:"endpoint,omitempty"`
	Request    *Request      `json:"request,omitempty"`
	StatusCode int           `json:"statusCode,omitempty"`
	Outcome    string        `json:"outcome,omitempty"`
	Snapshot   *Snapshot     `json:"snapshot,omitempty"`
}
type Recorder func(Entry) error

type Ingress struct {
	endpoint, key string
	client        *http.Client
}

func checkedEndpoint(raw string) (*url.URL, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return nil, fmt.Errorf("invalid qualification endpoint")
	}
	loopback := u.Hostname() == "localhost"
	if ip := net.ParseIP(u.Hostname()); ip != nil {
		loopback = ip.IsLoopback()
	}
	if u.Scheme != "https" && !(u.Scheme == "http" && loopback) {
		return nil, fmt.Errorf("qualification requires HTTPS or a loopback tunnel")
	}
	return u, nil
}
func qualifiedHTTPClient() *http.Client {
	return &http.Client{Timeout: 10 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}
func NewIngress(endpoint, key string) (*Ingress, error) {
	u, err := checkedEndpoint(endpoint)
	if err != nil || u.Path != "/api/v1/webhookreceiver/webhook/corrtest_ordinary_v1" || key == "" {
		return nil, fmt.Errorf("ordinary ingress endpoint and credential required")
	}
	return &Ingress{endpoint: endpoint, key: key, client: qualifiedHTTPClient()}, nil
}

func (c *Ingress) Send(ctx context.Context, p Plan, e Event, record Recorder) error {
	if p.Validate() != nil || record == nil {
		return fmt.Errorf("validated plan and durable recorder required")
	}
	found := false
	for _, expected := range p.Events {
		if reflect.DeepEqual(e, expected) {
			found = true
			break
		}
	}
	if !found {
		return fmt.Errorf("event not in generated qualification plan")
	}
	request := e.Request(p)
	return c.send(ctx, e.ID, "offer", request, p.Start.Add(time.Duration(e.Send)*time.Second+2*time.Second), record)
}

func (c *Ingress) send(ctx context.Context, id, kind string, body Request, latest time.Time, record Recorder) error {
	raw, err := json.Marshal(body)
	if err != nil {
		return fmt.Errorf("cannot serialize qualification request")
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, c.endpoint, bytes.NewReader(raw))
	if err != nil {
		return fmt.Errorf("cannot construct qualification request")
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("X-API-Key", c.key)
	request.Header.Set("If-Match", `"`+oscar.OrdinaryProfileHash+`"`)
	request.Header.Set("User-Agent", "oscar-corrtest/history-qualify")
	if err := record(Entry{At: time.Now().UTC(), Kind: kind, EventID: id, Endpoint: c.endpoint, Request: &body}); err != nil {
		return err
	}
	if ctx.Err() != nil || time.Now().After(latest) || !time.Now().Before(body.EndsAt) {
		if err := record(Entry{At: time.Now().UTC(), Kind: kind + "-result", EventID: id, Outcome: "not-sent"}); err != nil {
			return err
		}
		return fmt.Errorf("recorded source missed pacing or validity window before network send")
	}
	response, err := c.client.Do(request)
	outcome := Entry{At: time.Now().UTC(), Kind: kind + "-result", EventID: id, Outcome: "unknown"}
	if err == nil {
		defer response.Body.Close()
		outcome.StatusCode = response.StatusCode
		data, readErr := io.ReadAll(io.LimitReader(response.Body, 65537))
		var ack struct {
			Status string `json:"status"`
		}
		revisions := response.Header.Values("X-Oscar-Profile-Revision")
		if readErr == nil && len(data) <= 65536 && response.StatusCode == http.StatusOK && json.Unmarshal(data, &ack) == nil && ack.Status == "ok" && len(revisions) == 1 && revisions[0] == oscar.OrdinaryProfileHash {
			outcome.Outcome = "accepted"
		}
	}
	if err := record(outcome); err != nil {
		return err
	}
	if outcome.Outcome != "accepted" {
		return fmt.Errorf("ordinary ingress outcome unverified; source responsibility retained")
	}
	return nil
}
