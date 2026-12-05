package runtime

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/cmetech/oscar-corrtest/internal/domain"
)

func TestCheckTicketBackendAC2ReachableAndReadable(t *testing.T) {
	t.Setenv("CORRTEST_TEST_KIBANA_KEY", "k")
	status := http.StatusOK
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(status)
		_, _ = w.Write([]byte(`{"cases":[]}`))
	}))
	binding := domain.TicketBackendBinding{Kind: domain.TicketBackendElastic, URL: server.URL, Credential: domain.CredentialRef{Kind: domain.CredentialEnvironment, Reference: "CORRTEST_TEST_KIBANA_KEY"}}
	r := &Runtime{}
	for _, test := range []struct {
		name                string
		status              int
		closed              bool
		reachable, readable bool
	}{
		{"readable", http.StatusOK, false, true, true},
		{"forbidden", http.StatusForbidden, false, true, false},
		{"unreachable", http.StatusOK, true, false, false},
	} {
		status = test.status
		if test.closed {
			server.Close()
		}
		got := r.checkTicketBackend(context.Background(), binding)
		if got.Reachable != test.reachable || got.CanReadCases != test.readable || (test.readable == (got.Detail != "")) {
			t.Fatalf("%s: %+v", test.name, got)
		}
	}
}
