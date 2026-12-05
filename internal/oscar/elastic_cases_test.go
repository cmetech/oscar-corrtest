package oscar

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cmetech/oscar-corrtest/internal/domain"
)

const fakeKibanaKey = "kibana-secret-key"

type fakeKibana struct {
	mu       sync.Mutex
	methods  []string
	findHits int // _find?search requests before the case appears
	finds    int
	auth     int // non-zero forces this HTTP status
}

func (f *fakeKibana) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	f.methods = append(f.methods, r.Method)
	f.mu.Unlock()
	if r.Header.Get("Authorization") != "ApiKey "+fakeKibanaKey || r.Header.Get("kbn-xsrf") != "true" || f.auth != 0 {
		status := f.auth
		if status == 0 {
			status = http.StatusUnauthorized
		}
		http.Error(w, `{"message":"unauthorized"}`, status)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	switch r.URL.Path {
	case "/api/cases/_find":
		if r.URL.Query().Get("search") == "" {
			_, _ = w.Write([]byte(`{"cases":[],"total":0}`))
			return
		}
		f.mu.Lock()
		f.finds++
		ready := f.finds > f.findHits
		f.mu.Unlock()
		if ready && r.URL.Query().Get("search") == "fp-abc" {
			_, _ = w.Write([]byte(`{"cases":[{"id":"case-1"}],"total":1}`))
			return
		}
		_, _ = w.Write([]byte(`{"cases":[],"total":0}`))
	case "/api/cases/case-1":
		_, _ = w.Write([]byte(`{"id":"case-1","title":"Interface down","description":"fp-abc","status":"open","severity":"high","tags":["env:lab"],"created_at":"2026-12-05T10:00:00.000Z","updated_at":"2026-12-05T10:05:00.000Z"}`))
	case "/api/cases/case-1/comments/_find":
		_, _ = w.Write([]byte(`{"comments":[{"id":"c1","type":"user","comment":"Alert resolved","created_at":"2026-12-05T10:05:00.000Z","created_by":{"username":"oscar"}}],"total":1}`))
	default:
		http.Error(w, `{"message":"not found"}`, http.StatusNotFound)
	}
}

func newTestElasticCases(t *testing.T, server *httptest.Server) *ElasticCases {
	t.Helper()
	binding := domain.TicketBackendBinding{Kind: domain.TicketBackendElastic, URL: server.URL, Credential: domain.CredentialRef{Kind: domain.CredentialEnvironment, Reference: "KIBANA_KEY"}}
	client, err := NewElasticCases(binding, Options{HTTPClient: server.Client(), PollInterval: time.Millisecond, Getenv: func(key string) string {
		if key == "KIBANA_KEY" {
			return fakeKibanaKey
		}
		return ""
	}})
	if err != nil {
		t.Fatal(err)
	}
	return client
}

func TestElasticCasesAC3ReturnsCaseByOSCARTicketID(t *testing.T) {
	fake := &fakeKibana{}
	server := httptest.NewServer(fake)
	defer server.Close()
	got, err := newTestElasticCases(t, server).FindCase(context.Background(), CaseLookup{TicketID: "case-1"}, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if got.ID != "case-1" || got.Title != "Interface down" || got.Status != "open" || got.Severity != "high" ||
		got.CreatedAt != "2026-12-05T10:00:00.000Z" || got.UpdatedAt != "2026-12-05T10:05:00.000Z" {
		t.Fatalf("case=%+v", got)
	}
	if len(got.Comments) != 1 || got.Comments[0].Comment != "Alert resolved" || got.Comments[0].CreatedBy != "oscar" {
		t.Fatalf("comments=%+v", got.Comments)
	}
}

func TestElasticCasesFindsCaseByFingerprintAfterPolling(t *testing.T) {
	fake := &fakeKibana{findHits: 2}
	server := httptest.NewServer(fake)
	defer server.Close()
	got, err := newTestElasticCases(t, server).FindCase(context.Background(), CaseLookup{Fingerprint: "fp-abc"}, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if got.ID != "case-1" || fake.finds != 3 {
		t.Fatalf("case=%+v finds=%d", got, fake.finds)
	}
}

func TestElasticCasesAC4NotFoundReportsLastQuery(t *testing.T) {
	server := httptest.NewServer(&fakeKibana{})
	defer server.Close()
	client := newTestElasticCases(t, server)
	_, err := client.FindCase(context.Background(), CaseLookup{Fingerprint: "fp-missing"}, 20*time.Millisecond)
	var notFound *CaseNotFoundError
	if !errors.As(err, &notFound) || !strings.Contains(notFound.LastQuery, "GET /api/cases/_find?") || !strings.Contains(notFound.LastQuery, "search=fp-missing") {
		t.Fatalf("err=%v", err)
	}
	if !strings.Contains(err.Error(), "not found") {
		t.Fatalf("err=%q", err)
	}
	_, err = client.FindCase(context.Background(), CaseLookup{TicketID: "nope"}, 20*time.Millisecond)
	if !errors.As(err, &notFound) || notFound.LastQuery != "GET /api/cases/nope" {
		t.Fatalf("err=%v", err)
	}
}

func TestElasticCasesAC5SendsOnlyGET(t *testing.T) {
	fake := &fakeKibana{findHits: 1}
	server := httptest.NewServer(fake)
	defer server.Close()
	client := newTestElasticCases(t, server)
	_ = client.CheckAccess(context.Background())
	_, _ = client.FindCase(context.Background(), CaseLookup{Fingerprint: "fp-abc"}, time.Second)
	_, _ = client.FindCase(context.Background(), CaseLookup{TicketID: "case-1"}, time.Second)
	_, _ = client.FindCase(context.Background(), CaseLookup{TicketID: "nope"}, 5*time.Millisecond)
	if len(fake.methods) == 0 {
		t.Fatal("no requests recorded")
	}
	for _, method := range fake.methods {
		if method != http.MethodGet {
			t.Fatalf("methods=%v", fake.methods)
		}
	}
}

func TestElasticCasesAC2CheckAccessAndNeverLeaksKey(t *testing.T) {
	fake := &fakeKibana{}
	server := httptest.NewServer(fake)
	defer server.Close()
	client := newTestElasticCases(t, server)
	if err := client.CheckAccess(context.Background()); err != nil {
		t.Fatal(err)
	}
	fake.auth = http.StatusForbidden
	err := client.CheckAccess(context.Background())
	var machine *MachineError
	if !errors.As(err, &machine) || machine.StatusCode != http.StatusForbidden {
		t.Fatalf("err=%v", err)
	}
	if strings.Contains(err.Error(), fakeKibanaKey) {
		t.Fatal("error leaked API key")
	}
	// A 401/403 on the ticket lookup is fatal, not "keep polling".
	if _, err := client.FindCase(context.Background(), CaseLookup{TicketID: "case-1"}, time.Second); !errors.As(err, &machine) {
		t.Fatalf("err=%v", err)
	}
}

func TestNewElasticCasesRejectsInvalidBinding(t *testing.T) {
	for _, binding := range []domain.TicketBackendBinding{
		{Kind: "servicenow", URL: "https://kibana.example", Credential: domain.CredentialRef{Kind: domain.CredentialEnvironment, Reference: "K"}},
		{Kind: domain.TicketBackendElastic, URL: "https://kibana.example"},
	} {
		if _, err := NewElasticCases(binding, Options{}); err == nil {
			t.Fatalf("accepted %+v", binding)
		}
	}
	if _, err := (&ElasticCases{}).FindCase(context.Background(), CaseLookup{}, time.Second); err == nil {
		t.Fatal("accepted empty lookup")
	}
}
