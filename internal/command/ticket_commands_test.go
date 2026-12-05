package command

import (
	"bytes"
	"context"
	"strings"
	"testing"
	"time"

	appruntime "github.com/cmetech/oscar-corrtest/internal/runtime"

	"github.com/cmetech/oscar-corrtest/internal/config"
	"github.com/cmetech/oscar-corrtest/internal/domain"
	"github.com/cmetech/oscar-corrtest/internal/oscar"
	"github.com/cmetech/oscar-corrtest/internal/version"
)

type ticketCommandRuntime struct {
	fakeRuntime
	diagnostic appruntime.Diagnostic
	lookup     oscar.CaseLookup
	wait       time.Duration
	found      oscar.TicketCase
	findErr    error
}

func (f *ticketCommandRuntime) Doctor(context.Context, string, string) (appruntime.Diagnostic, error) {
	return f.diagnostic, nil
}

func (f *ticketCommandRuntime) FindTicketCase(_ context.Context, _ string, lookup oscar.CaseLookup, wait time.Duration) (oscar.TicketCase, error) {
	f.lookup, f.wait = lookup, wait
	return f.found, f.findErr
}

func runTicketApp(t *testing.T, fake *ticketCommandRuntime, args ...string) (int, string, string) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	open := func(context.Context, config.Settings) (ApplicationRuntime, error) { return fake, nil }
	code := NewConfigured(&stdout, &stderr, version.Info{}, nil, open, testGetenv).Run(context.Background(), args)
	return code, stdout.String(), stderr.String()
}

func TestTargetAddAC1StoresElasticTicketBackendReference(t *testing.T) {
	fake := &ticketCommandRuntime{}
	code, stdout, stderr := runTicketApp(t, fake, "target", "add", "--name", "lab", "--url", "https://oscar.example",
		"--ticket-backend", "elastic", "--ticket-url", "https://kibana.example:5601", "--ticket-credential-env", "KIBANA_API_KEY", "--ticket-ca-file", "/etc/ca.pem")
	if code != 0 {
		t.Fatalf("exit=%d stderr=%q", code, stderr)
	}
	want := domain.TicketBackendBinding{Kind: "elastic", URL: "https://kibana.example:5601", TLS: domain.TLSPolicy{CAPath: "/etc/ca.pem"}, Credential: domain.CredentialRef{Kind: domain.CredentialEnvironment, Reference: "KIBANA_API_KEY"}}
	if got := fake.createdTarget.TicketBackend; got == nil || *got != want {
		t.Fatalf("ticket backend=%+v", got)
	}
	if strings.Contains(stdout, "secret") {
		t.Fatal("printed a credential")
	}
	if code, _, _ := runTicketApp(t, &ticketCommandRuntime{}, "target", "add", "--name", "lab", "--url", "https://oscar.example", "--ticket-backend", "elastic", "--ticket-url", "https://kibana.example"); code != 2 {
		t.Fatalf("ticket backend without credential exit=%d", code)
	}
}

func TestDoctorAC2ReportsTicketBackendAccess(t *testing.T) {
	fake := &ticketCommandRuntime{diagnostic: appruntime.Diagnostic{TargetID: "tgt_lab", Compatible: true, TicketBackend: &appruntime.TicketBackendCheck{Kind: "elastic", Reachable: true, CanReadCases: false, Detail: "GET /api/cases/_find failed with HTTP status 403: Forbidden"}}}
	code, stdout, stderr := runTicketApp(t, fake, "doctor", "--target", "tgt_lab", "--pipeline-mode", "phase_a_audit_only")
	if code != 0 {
		t.Fatalf("exit=%d stderr=%q", code, stderr)
	}
	for _, want := range []string{"Ticket backend (elastic): reachable=true can-read-cases=false", "HTTP status 403"} {
		if !strings.Contains(stdout, want) {
			t.Fatalf("stdout=%q missing %q", stdout, want)
		}
	}
}

func TestTicketCaseAC3PrintsCaseFields(t *testing.T) {
	fake := &ticketCommandRuntime{found: oscar.TicketCase{ID: "case-1", Title: "Interface down", Status: "open", Severity: "high", CreatedAt: "2026-12-05T10:00:00Z", UpdatedAt: "2026-12-05T10:05:00Z", Comments: []oscar.TicketComment{{Comment: "Alert resolved", CreatedAt: "2026-12-05T10:05:00Z"}}}}
	code, stdout, stderr := runTicketApp(t, fake, "ticket", "case", "--target", "tgt_lab", "--ticket-id", "case-1", "--wait", "5s")
	if code != 0 {
		t.Fatalf("exit=%d stderr=%q", code, stderr)
	}
	if fake.lookup.TicketID != "case-1" || fake.wait != 5*time.Second {
		t.Fatalf("lookup=%+v wait=%s", fake.lookup, fake.wait)
	}
	for _, want := range []string{"case-1", "Interface down", "open", "high", "2026-12-05T10:00:00Z", "2026-12-05T10:05:00Z", "Alert resolved"} {
		if !strings.Contains(stdout, want) {
			t.Fatalf("stdout=%q missing %q", stdout, want)
		}
	}
	code, stdout, _ = runTicketApp(t, fake, "ticket", "case", "--target", "tgt_lab", "--fingerprint", "fp-abc", "--output", "json")
	if code != 0 || fake.lookup.Fingerprint != "fp-abc" || !strings.Contains(stdout, `"title":"Interface down"`) {
		t.Fatalf("exit=%d stdout=%q", code, stdout)
	}
}

func TestTicketCaseAC4ReportsNotFoundWithLastQuery(t *testing.T) {
	fake := &ticketCommandRuntime{findErr: &oscar.CaseNotFoundError{LastQuery: "GET /api/cases/case-9"}}
	code, stdout, stderr := runTicketApp(t, fake, "ticket", "case", "--target", "tgt_lab", "--ticket-id", "case-9")
	if code != 4 || !strings.Contains(stdout+stderr, "not found") || !strings.Contains(stdout+stderr, "GET /api/cases/case-9") {
		t.Fatalf("exit=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
	code, stdout, _ = runTicketApp(t, fake, "ticket", "case", "--target", "tgt_lab", "--ticket-id", "case-9", "--output", "json")
	if code != 4 || !strings.Contains(stdout, `"found":false`) || !strings.Contains(stdout, `"lastQuery":"GET /api/cases/case-9"`) {
		t.Fatalf("exit=%d stdout=%q", code, stdout)
	}
	if code, _, _ := runTicketApp(t, fake, "ticket", "case", "--target", "tgt_lab"); code != 2 {
		t.Fatalf("missing lookup exit=%d", code)
	}
}
