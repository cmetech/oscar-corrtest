package engine

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/cmetech/oscar-corrtest/internal/campaign/scenario"
	"github.com/cmetech/oscar-corrtest/internal/campaign/targetops"
	"github.com/cmetech/oscar-corrtest/internal/compiler"
	"github.com/cmetech/oscar-corrtest/internal/domain"
	"github.com/cmetech/oscar-corrtest/internal/oscar"
	storage "github.com/cmetech/oscar-corrtest/internal/persistence/sqlite"
	"github.com/cmetech/oscar-corrtest/internal/runtime"
)

// jumpClock advances instantly on SleepUntil.
type jumpClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *jumpClock) Now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *jumpClock) SleepUntil(ctx context.Context, t time.Time) bool {
	if ctx.Err() != nil {
		return false
	}
	c.mu.Lock()
	if t.After(c.t) {
		c.t = t
	}
	c.mu.Unlock()
	return true
}

// stepFake is a fake OSCAR (Target) plus Kibana (StepOps) for step runs.
// Only the methods the executor calls are implemented.
type stepFake struct {
	Target
	clock *jumpClock

	mu         sync.Mutex
	log        []string // ordered calls, for AC-1 and AC-3
	rules      map[string]string
	policies   map[string]targetops.PolicyItem
	alerts     []oscar.HistoryRecord
	resolved   int
	setting    string
	ruleFail   int // CreateRule answers: 0 ok, >0 that HTTP status, -1 transport timeout
	callStatus int
	callBody   string
	caseOpen   time.Time
	resendAt   time.Duration // comment (resend) delay after the case opens
	ticketLag  time.Duration
	store      Store
	id         string
	nextID     int
}

func newStepFake(clock *jumpClock) *stepFake {
	return &stepFake{clock: clock, rules: map[string]string{}, policies: map[string]targetops.PolicyItem{}, setting: `{"enabled":false}`,
		callStatus: 200, callBody: `{"id":"x1"}`, resendAt: 5 * time.Minute, ticketLag: 10 * time.Second}
}

func (f *stepFake) note(s string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	open, _ := f.store.OpenMutations(context.Background(), f.id)
	f.log = append(f.log, fmt.Sprintf("%s journal=%d", s, len(open)))
}

func (f *stepFake) Notifiers(context.Context) ([]targetops.Notifier, error) {
	return []targetops.Notifier{{ID: "n-elastic", Name: "ELASTIC"}}, nil
}
func (f *stepFake) PolicyStatus(context.Context, string, string, string) (targetops.PolicyStatus, error) {
	return targetops.PolicyStatus{Revision: 1}, nil
}
func (f *stepFake) CreateDraft(_ context.Context, def targetops.PolicyDefinition, _ int) (targetops.Policy, error) {
	f.note("create-policy " + def.Name + " condition=" + def.Condition)
	f.mu.Lock()
	defer f.mu.Unlock()
	f.nextID++
	id := "p" + strconv.Itoa(f.nextID)
	f.policies[id] = targetops.PolicyItem{ID: id, Name: def.Name}
	return targetops.Policy{ID: id, Revision: 2}, nil
}
func (f *stepFake) Activate(_ context.Context, id, _, _ string, _ int, _ time.Duration) (targetops.Policy, error) {
	return targetops.Policy{ID: id, Revision: 3}, nil
}
func (f *stepFake) Deactivate(context.Context, string, string, string, int) (int, error) {
	return 4, nil
}
func (f *stepFake) Delete(_ context.Context, id, _, _ string, _ int) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.policies, id)
	return 5, nil
}
func (f *stepFake) ListPolicies(_ context.Context, _, _, name string) ([]targetops.PolicyItem, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []targetops.PolicyItem
	for _, p := range f.policies {
		if strings.Contains(p.Name, name) {
			out = append(out, p)
		}
	}
	return out, nil
}
func (f *stepFake) PostAlert(_ context.Context, a Alert) (int, error) {
	f.note("send-alert " + a.Name)
	f.mu.Lock()
	defer f.mu.Unlock()
	f.alerts = append(f.alerts, oscar.HistoryRecord{AlertName: a.Name, Labels: a.Labels, Fingerprint: "fp-" + a.Name, Status: "firing", StartsAt: a.StartsAt, CreatedAt: a.StartsAt})
	f.caseOpen = a.StartsAt.Add(f.ticketLag)
	return 200, nil
}
func (f *stepFake) PostAlertGroup(context.Context, oscar.AlertGroupRequest) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.resolved++
	for i := range f.alerts {
		f.alerts[i].Status = "resolved"
	}
	return 200, nil
}
func (f *stepFake) History(context.Context, string, time.Time, time.Time) ([]oscar.HistoryRecord, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	now := f.clock.Now()
	out := append([]oscar.HistoryRecord(nil), f.alerts...)
	for i := range out {
		if !f.caseOpen.IsZero() && !now.Before(f.caseOpen) && out[i].Labels["create_ticket"] != "" {
			out[i].TicketID = "case-1"
		}
	}
	return out, nil
}

func (f *stepFake) CreateRule(_ context.Context, r compiler.RulePlan) (string, error) {
	raw, _ := json.Marshal(r.MatchCriteria)
	f.note("create-rule " + r.Name + " match=" + string(raw))
	f.mu.Lock()
	defer f.mu.Unlock()
	switch {
	case f.ruleFail == -1:
		f.rules[r.Name] = "r1" // created, but the answer was lost
		return "", &oscar.MachineError{Code: "transport"}
	case f.ruleFail > 0:
		return "", &oscar.MachineError{StatusCode: f.ruleFail, Code: "http_error"}
	}
	f.rules[r.Name] = "r1"
	return "r1", nil
}
func (f *stepFake) FindRules(_ context.Context, name string) ([]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if id, ok := f.rules[name]; ok {
		return []string{id}, nil
	}
	return nil, nil
}
func (f *stepFake) DeleteRule(_ context.Context, id string) error {
	f.note("delete-rule " + id)
	f.mu.Lock()
	defer f.mu.Unlock()
	for k, v := range f.rules {
		if v == id {
			delete(f.rules, k)
		}
	}
	return nil
}
func (f *stepFake) Call(_ context.Context, method, path string, body any) (int, []byte, error) {
	raw, _ := json.Marshal(body)
	f.note(method + " " + path)
	f.mu.Lock()
	defer f.mu.Unlock()
	if strings.HasPrefix(path, "/api/v1/settings") {
		if method == http.MethodGet {
			return 200, []byte(f.setting), nil
		}
		f.setting = string(raw)
		return 200, raw, nil
	}
	if f.callStatus == 0 {
		return 0, nil, &oscar.MachineError{Code: "transport"}
	}
	return f.callStatus, []byte(f.callBody), nil
}
func (f *stepFake) FindCase(_ context.Context, id string) (oscar.TicketCase, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.caseOpen.IsZero() || f.clock.Now().Before(f.caseOpen) {
		return oscar.TicketCase{}, false, nil
	}
	c := oscar.TicketCase{ID: id, Status: "open", CreatedAt: f.caseOpen.Format(time.RFC3339), Description: "see https://kibana.example/app?apiKey=sekret-value"}
	if at := f.caseOpen.Add(f.resendAt); !f.clock.Now().Before(at) {
		c.Comments = append(c.Comments, oscar.TicketComment{ID: "c1", Comment: "resend", CreatedAt: at.Format(time.RFC3339)})
	}
	return c, true, nil
}
func (f *stepFake) Notifications(context.Context, string, time.Time, time.Time) (int, error) {
	return 1, nil
}
func (f *stepFake) Secrets() []string { return []string{"sekret-value"} }

type stepHarness struct {
	t    *testing.T
	db   *storage.Database
	fake *stepFake
	e    *Engine
	id   string
}

func newStepHarness(t *testing.T) *stepHarness {
	t.Helper()
	ctx := context.Background()
	db, err := storage.Open(ctx, filepath.Join(t.TempDir(), "corrtest.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	clock := &jumpClock{t: time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)}
	f := newStepFake(clock)
	id := "camp_steps"
	f.store, f.id = db, id
	// No Worker, SNOW, Sink, Metrics, Probe or Precheck: a step-only run needs none (AC-2).
	e := New(Deps{Store: db, Target: f, Steps: f, TargetID: "t1", ReportDir: t.TempDir()}, clock)
	if err := db.CreateCampaign(ctx, domain.Campaign{ID: id, ScenarioID: "s", Custom: true, TargetID: "t1", Trigger: "cli", RunBy: "agent",
		Status: domain.CampaignPrecheck, StartedAt: clock.Now()}); err != nil {
		t.Fatal(err)
	}
	return &stepHarness{t: t, db: db, fake: f, e: e, id: id}
}

func stepFile(setup, checks, teardown []scenario.Step) scenario.Scenario {
	f := scenario.File{ID: "steps", Version: "v1", Custom: true, Phases: []scenario.Phase{{Name: "drain"}}, Setup: setup, Checks: checks, Teardown: teardown}
	return f.Scenario()
}

func (h *stepHarness) run(s scenario.Scenario) (domain.Campaign, []stepResult) {
	h.t.Helper()
	if err := h.e.Run(context.Background(), h.id, runtime.CampaignOptions{Scenario: s, Trigger: "cli", RunBy: "agent"}); err != nil {
		h.t.Fatal(err)
	}
	c, err := h.db.GetCampaign(context.Background(), h.id)
	if err != nil {
		h.t.Fatal(err)
	}
	var card struct {
		Steps []stepResult `json:"steps"`
	}
	_ = json.Unmarshal(c.Scorecard, &card)
	return c, card.Steps
}

func result(rs []stepResult, name string) stepResult {
	for _, r := range rs {
		if r.Name == name {
			return r
		}
	}
	return stepResult{}
}

var (
	ruleStep  = scenario.Step{Name: "rule", Type: scenario.StepCreateRule, Effect: scenario.EffectOwned, Rule: &scenario.RuleStep{Pattern: "flood", Alert: "CT_Resend", MinCount: 1}}
	alertStep = scenario.Step{Name: "fire", Type: scenario.StepSendAlert, Effect: scenario.EffectOwned, Alert: &scenario.AlertStep{Name: "CT_Resend", Labels: map[string]string{"create_ticket": "elastic"}}}
)

// TestStepOnlyRunOrderAndTeardown is AC-1 and AC-2: setup, then checks
// (during at its offset, then after), and teardown runs even after a failed
// check; the run needs no worker, sink, SNOW or prechecks.
func TestStepOnlyRunOrderAndTeardown(t *testing.T) {
	h := newStepHarness(t)
	failing := scenario.Step{Name: "never", Type: scenario.StepCheckAlert, Timeout: 10 * time.Second, Expect: &scenario.Expect{Alert: "CT_Missing"}}
	during := scenario.Step{Name: "early", Type: scenario.StepCheckAlert, When: "during", At: time.Second, Expect: &scenario.Expect{Alert: "CT_Resend"}}
	teardown := scenario.Step{Name: "reset", Type: scenario.StepCleanup}
	c, rs := h.run(stepFile([]scenario.Step{ruleStep, alertStep}, []scenario.Step{during, failing, {Name: "after-fail", Type: scenario.StepCheckAlert, Expect: &scenario.Expect{Alert: "CT_Resend"}}}, []scenario.Step{teardown}))
	if c.Verdict != domain.VerdictFail || c.Status != domain.CampaignCompleted {
		t.Fatalf("verdict %s status %s", c.Verdict, c.Status)
	}
	order := []string{}
	for _, r := range rs {
		order = append(order, r.Section+":"+r.Name+":"+r.Status)
	}
	want := "setup:rule:passed setup:fire:passed checks:early:passed checks:never:failed checks:after-fail:skipped teardown:reset:passed"
	if got := strings.Join(order, " "); got != want {
		t.Fatalf("order\n got %s\nwant %s", got, want)
	}
	if c.Cleanup != domain.CleanupNotRequired && c.Cleanup != domain.CleanupClean {
		t.Fatalf("cleanup %s", c.Cleanup)
	}
	if len(h.fake.rules) != 0 || h.fake.resolved == 0 {
		t.Fatalf("teardown left rules %v resolved=%d", h.fake.rules, h.fake.resolved)
	}
	// AC-7: the failed wait records the last observed state.
	if d := result(rs, "never").Detail; !strings.Contains(d, "not met within 10s") || !strings.Contains(d, "CT_Missing not in History") {
		t.Fatalf("last observed state missing: %q", d)
	}
}

// TestMutationsJournaledBeforeSend is AC-3 and OSC-494 AC-7: each mutation
// is in the journal before its request leaves, and the rule matches only the
// run's own labelled alerts.
func TestMutationsJournaledBeforeSend(t *testing.T) {
	h := newStepHarness(t)
	h.run(stepFile([]scenario.Step{ruleStep, alertStep}, nil, nil))
	if len(h.fake.log) < 2 || !strings.HasSuffix(h.fake.log[0], "journal=1") || !strings.HasSuffix(h.fake.log[1], "journal=2") {
		t.Fatalf("journal not written before send: %v", h.fake.log)
	}
	if !strings.Contains(h.fake.log[0], `"campaign_run":"camp_steps"`) || !strings.Contains(h.fake.log[0], "ct-steps-rule") {
		t.Fatalf("rule not owned by the run: %s", h.fake.log[0])
	}
}

// TestAmbiguousCreateReconcilesByIdentity is AC-4: a create whose answer is
// lost is never repeated; cleanup finds it by owned name and verifies.
func TestAmbiguousCreateReconcilesByIdentity(t *testing.T) {
	h := newStepHarness(t)
	h.fake.ruleFail = -1
	c, rs := h.run(stepFile([]scenario.Step{ruleStep}, nil, nil))
	creates := 0
	for _, l := range h.fake.log {
		if strings.HasPrefix(l, "create-rule") {
			creates++
		}
	}
	if creates != 1 || result(rs, "rule").Status != "failed" {
		t.Fatalf("creates=%d rule=%+v", creates, result(rs, "rule"))
	}
	if c.Cleanup != domain.CleanupClean || len(h.fake.rules) != 0 {
		t.Fatalf("cleanup %s rules %v", c.Cleanup, h.fake.rules)
	}
}

// TestRefusedCreateNeedsNoCleanup: a definite 4xx closes the intent.
func TestRefusedCreateNeedsNoCleanup(t *testing.T) {
	h := newStepHarness(t)
	h.fake.ruleFail = 422
	c, _ := h.run(stepFile([]scenario.Step{ruleStep}, nil, nil))
	if c.Cleanup != domain.CleanupNotRequired {
		t.Fatalf("cleanup %s", c.Cleanup)
	}
}

// TestUnverifiedCleanupIsUnknown is AC-4: a cleanup call whose outcome is
// unknown never reports CLEAN.
func TestUnverifiedCleanupIsUnknown(t *testing.T) {
	h := newStepHarness(t)
	call := scenario.Step{Name: "make", Type: scenario.StepAPICall, Effect: scenario.EffectOwned,
		Call: &scenario.APICall{Method: "POST", Path: "/api/v1/things", Cleanup: &scenario.Request{Method: "DELETE", Path: "/api/v1/things/{prefix}"}}}
	teardown := scenario.Step{Name: "lose-network", Type: scenario.StepCheckAlert, Between: &scenario.Between{From: "make.done", To: "make.done", Max: time.Second}}
	s := stepFile([]scenario.Step{call}, nil, []scenario.Step{teardown})
	h.e.d.Steps = timeoutOnDelete{h.fake} // the cleanup DELETE times out
	c, _ := h.run(s)
	if c.Cleanup != domain.CleanupUnknown {
		t.Fatalf("cleanup %s, want UNKNOWN", c.Cleanup)
	}
}

// TestDirtyCleanupTextIsSanitized is AC-5: a refused cleanup whose error
// echoes a stored credential or a URL query is redacted in the dirty list.
func TestDirtyCleanupTextIsSanitized(t *testing.T) {
	h := newStepHarness(t)
	call := scenario.Step{Name: "make", Type: scenario.StepAPICall, Effect: scenario.EffectOwned,
		Call: &scenario.APICall{Method: "POST", Path: "/api/v1/things", Cleanup: &scenario.Request{Method: "DELETE", Path: "/api/v1/things/{prefix}"}}}
	h.e.d.Steps = leakOnDelete{h.fake}
	c, _ := h.run(stepFile([]scenario.Step{call}, nil, nil))
	if c.Cleanup != domain.CleanupDirty {
		t.Fatalf("cleanup %s, want DIRTY", c.Cleanup)
	}
	var card struct {
		Dirty []string `json:"dirty"`
	}
	_ = json.Unmarshal(c.Scorecard, &card)
	if len(card.Dirty) == 0 {
		t.Fatal("no dirty entries")
	}
	if raw := string(c.Scorecard) + strings.Join(card.Dirty, "|"); strings.Contains(raw, "sekret") || strings.Contains(raw, "q=echo") {
		t.Fatalf("dirty text not redacted: %v", card.Dirty)
	}
}

type leakOnDelete struct{ *stepFake }

func (l leakOnDelete) Call(ctx context.Context, method, path string, body any) (int, []byte, error) {
	if method == http.MethodDelete {
		return 500, nil, &oscar.MachineError{Operation: "DELETE " + path, StatusCode: 500, Code: "http_error",
			Detail: "token sekret-value rejected at https://o.example/x?q=echo"}
	}
	return l.stepFake.Call(ctx, method, path, body)
}

type timeoutOnDelete struct{ *stepFake }

func (t timeoutOnDelete) Call(ctx context.Context, method, path string, body any) (int, []byte, error) {
	if method == http.MethodDelete {
		return 0, nil, &oscar.MachineError{Code: "transport"}
	}
	return t.stepFake.Call(ctx, method, path, body)
}

// TestEvidenceIsSanitized is AC-5 and AC-5a: secret keys, declared secret
// outputs, stored credentials (raw, URL-encoded, base64) and URL queries are
// redacted before the cap; an unparseable body keeps size and type only.
func TestEvidenceIsSanitized(t *testing.T) {
	h := newStepHarness(t)
	sr := newStepRun(h.e, h.id, runtime.CampaignOptions{})
	b64 := "c2VrcmV0LXZhbHVl" // base64("sekret-value")
	body := `{"token":"t-1","api":"sekret-value","enc":"` + b64 + `","link":"https://x.example/p?key=abc","minted":"m-9","nested":[{"password":"p"}],"big":"` + strings.Repeat("a", 70<<10) + `"}`
	ev := sr.capture([]byte(body), []string{"minted"})
	for _, leak := range []string{"t-1", "sekret-value", b64, "key=abc", "m-9", `"p"`} {
		if strings.Contains(ev.Body, leak) {
			t.Fatalf("evidence leaks %q", leak)
		}
	}
	if !ev.Truncated || len(ev.Body) != evidenceBodyCap {
		t.Fatalf("cap not applied after redaction: truncated=%v len=%d", ev.Truncated, len(ev.Body))
	}
	if ev := sr.capture([]byte("<html>sekret-value</html>"), nil); ev.Body != "" || ev.Size != 25 || ev.Withheld == "" {
		t.Fatalf("unparseable body stored: %+v", ev)
	}
	if got := sr.redactText("GET https://u:pw@o.example/a?apiKey=sekret-value failed: sekret-value"); strings.Contains(got, "sekret") || strings.Contains(got, "pw@") {
		t.Fatalf("error text leaks: %s", got)
	}
}

// TestEvidenceRunBound is AC-5a: after the run bound, bodies keep size and
// type only and the cut-off is recorded once.
func TestEvidenceRunBound(t *testing.T) {
	h := newStepHarness(t)
	sr := newStepRun(h.e, h.id, runtime.CampaignOptions{})
	sr.captured = evidenceRunCap - 10
	ev := sr.capture([]byte(`{"a":"`+strings.Repeat("b", 100)+`"}`), nil)
	if ev.Body != "" || ev.Withheld != "run capture limit reached" {
		t.Fatalf("over the bound: %+v", ev)
	}
	sr.capture([]byte(`{"a":1}`), nil)
	events, _ := h.db.RecentCampaignEvents(context.Background(), h.id, 50)
	n := 0
	for _, e := range events {
		if e.Type == "campaign.evidence" {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("cut-off recorded %d times", n)
	}
}

// TestGlobalSettingRestored is OSC-494 AC-6: a global-setting step saves the
// prior value first, restores it at teardown, and records restore evidence.
func TestGlobalSettingRestored(t *testing.T) {
	h := newStepHarness(t)
	set := scenario.Step{Name: "enable", Type: scenario.StepAPICall, Effect: scenario.EffectGlobal, Call: &scenario.APICall{Method: "PUT", Path: "/api/v1/settings/resend",
		Body: map[string]any{"enabled": true}, Prior: &scenario.Request{Method: "GET", Path: "/api/v1/settings/resend"}, Cleanup: &scenario.Request{Method: "PUT", Path: "/api/v1/settings/resend"}}}
	c, _ := h.run(stepFile([]scenario.Step{set}, nil, nil))
	if h.fake.log[0] != "GET /api/v1/settings/resend journal=0" || !strings.HasPrefix(h.fake.log[1], "PUT /api/v1/settings/resend journal=1") {
		t.Fatalf("prior not saved before the change: %v", h.fake.log)
	}
	if h.fake.setting != `{"enabled":false}` || c.Cleanup != domain.CleanupClean {
		t.Fatalf("setting %s cleanup %s", h.fake.setting, c.Cleanup)
	}
	events, _ := h.db.RecentCampaignEvents(context.Background(), h.id, 50)
	found := false
	for _, e := range events {
		found = found || e.Type == "campaign.restore" && strings.Contains(string(e.Detail), `"matches_prior":true`)
	}
	if !found {
		t.Fatal("no restore evidence")
	}
}

// TestJournalRestoredWhateverDisposable is OSC-494 AC-5a: a journaled effect
// is restored by recovery with no admission check, so a target whose
// disposable flag changed since still gets its setting back.
func TestJournalRestoredWhateverDisposable(t *testing.T) {
	h := newStepHarness(t)
	ctx := context.Background()
	s := stepFile([]scenario.Step{{Name: "enable", Type: scenario.StepAPICall, Effect: scenario.EffectGlobal, Call: &scenario.APICall{Method: "PUT", Path: "/api/v1/settings/resend",
		Prior: &scenario.Request{Method: "GET", Path: "/api/v1/settings/resend"}, Cleanup: &scenario.Request{Method: "PUT", Path: "/api/v1/settings/resend"}}}}, nil, nil)
	sc, _ := json.Marshal(s)
	_ = h.db.AppendCampaignEvent(ctx, h.id, scenarioEvent, "info", "scenario", sc, time.Now())
	_ = h.db.AppendCampaignEvent(ctx, h.id, bindingEvent, "info", "binding", mustJSON(targetBinding{TargetID: "t1"}), time.Now())
	h.fake.setting = `{"enabled":true}` // changed by the crashed run
	if _, err := h.db.RecordMutation(ctx, domain.CampaignMutation{CampaignID: h.id, Kind: kindStepSetting, ObjectID: "enable",
		Prior: mustJSON(stepCallPrior{Cleanup: scenario.Request{Method: "PUT", Path: "/api/v1/settings/resend"}, Prior: json.RawMessage(`{"enabled":false}`),
			PriorRead: &scenario.Request{Method: "GET", Path: "/api/v1/settings/resend"}}), RecordedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	if err := h.e.Recover(ctx, h.id); err != nil {
		t.Fatal(err)
	}
	c, _ := h.db.GetCampaign(ctx, h.id)
	if h.fake.setting != `{"enabled":false}` || c.Cleanup != domain.CleanupClean || c.Verdict != domain.VerdictInconclusive {
		t.Fatalf("setting %s cleanup %s verdict %s", h.fake.setting, c.Cleanup, c.Verdict)
	}
}

// TestBetweenGap is AC-8: the gap between two recorded events is recorded
// and fails over max.
func TestBetweenGap(t *testing.T) {
	for _, tc := range []struct {
		max  time.Duration
		pass bool
	}{{6 * time.Minute, true}, {4 * time.Minute, false}} {
		h := newStepHarness(t)
		ticket := scenario.Step{Name: "ticket", Type: scenario.StepCheckTicket, Timeout: 10 * time.Minute, Expect: &scenario.Expect{Alert: "CT_Resend", Comments: 1},
			Between: &scenario.Between{From: "ticket.opened", To: "ticket.comment", Max: tc.max}}
		_, rs := h.run(stepFile([]scenario.Step{alertStep}, []scenario.Step{ticket}, nil))
		r := result(rs, "ticket")
		if (r.Status == "passed") != tc.pass || r.Gap != "5m0s" {
			t.Fatalf("max %s: %+v", tc.max, r)
		}
		if r.Evidence == nil || strings.Contains(r.Evidence.Body, "sekret") {
			t.Fatalf("case evidence: %+v", r.Evidence)
		}
	}
}

// TestResendPolicyScenario is AC-9 against the fakes: the shipped scenario
// creates a rule and a policy, sends an alert ticketed in Elastic, passes
// only when the resend lands inside the policy window, and cleans up.
func TestResendPolicyScenario(t *testing.T) {
	s, ok := scenario.Lookup("resend-policy@v1")
	if !ok || s.Steps == nil || !s.Steps.StepOnly {
		t.Fatalf("resend-policy@v1 not shipped as a step-only scenario: %v", ok)
	}
	for _, tc := range []struct {
		resend time.Duration
		want   domain.Verdict
	}{{5 * time.Minute, domain.VerdictPass}, {9 * time.Minute, domain.VerdictFail}} {
		h := newStepHarness(t)
		h.fake.resendAt = tc.resend
		c, rs := h.run(s)
		if c.Verdict != tc.want {
			t.Fatalf("resend after %s: verdict %s, steps %+v", tc.resend, c.Verdict, rs)
		}
		if c.Cleanup != domain.CleanupClean || len(h.fake.rules)+len(h.fake.policies) != 0 {
			t.Fatalf("cleanup %s rules %v policies %v", c.Cleanup, h.fake.rules, h.fake.policies)
		}
	}
}

// TestLaneCampaignRefusedWithoutLaneDeps is AC-2's other side: an engine
// wired without the worker refuses a lane campaign before any mutation.
func TestLaneCampaignRefusedWithoutLaneDeps(t *testing.T) {
	h := newStepHarness(t)
	h.e.d.laneUnavailable = fmt.Errorf("worker token file is not readable")
	if err := h.e.Run(context.Background(), h.id, runtime.CampaignOptions{Scenario: scenario.AlertingDaySmokeV1(), Trigger: "cli", RunBy: "agent"}); err != nil {
		t.Fatal(err)
	}
	c, _ := h.db.GetCampaign(context.Background(), h.id)
	open, _ := h.db.OpenMutations(context.Background(), h.id)
	if c.Verdict != domain.VerdictError || len(open) != 0 || len(h.fake.log) != 0 {
		t.Fatalf("verdict %s open %d calls %v", c.Verdict, len(open), h.fake.log)
	}
}

// noSteps is a StepOps for steps that never reach it (between-only checks
// and cleanup with an empty step journal).
type noSteps struct{}

func (noSteps) CreateRule(context.Context, compiler.RulePlan) (string, error) { return "", nil }
func (noSteps) FindRules(context.Context, string) ([]string, error)           { return nil, nil }
func (noSteps) DeleteRule(context.Context, string) error                      { return nil }
func (noSteps) Call(context.Context, string, string, any) (int, []byte, error) {
	return 0, nil, fmt.Errorf("unexpected call")
}
func (noSteps) FindCase(context.Context, string) (oscar.TicketCase, bool, error) {
	return oscar.TicketCase{}, false, nil
}
func (noSteps) Notifications(context.Context, string, time.Time, time.Time) (int, error) {
	return 0, nil
}
func (noSteps) Secrets() []string { return nil }

// TestMixedScenarioRunsStepsAroundLanes is AC-1 for a scenario with lanes
// and steps: setup before traffic, the during check while the lanes run,
// the after checks once they stop, teardown even after a failed check, all
// before lane cleanup, and the failed check fails the run.
func TestMixedScenarioRunsStepsAroundLanes(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		h := newHarness(t)
		h.deps.Steps = noSteps{}
		sec := time.Second
		h.s.Steps = &scenario.StepPlan{
			Setup: []scenario.Step{{Name: "pre", Type: scenario.StepCheckAlert}},
			Checks: []scenario.Step{
				{Name: "mid", Type: scenario.StepCheckAlert, When: "during", At: 40 * sec},
				{Name: "missing", Type: scenario.StepCheckAlert, Timeout: 4 * sec, Expect: &scenario.Expect{Alert: "CT_Missing"}},
				{Name: "post", Type: scenario.StepCheckAlert},
			},
			Teardown: []scenario.Step{{Name: "reset", Type: scenario.StepCleanup}},
		}
		if err := h.run(context.Background()); err != nil {
			t.Fatal(err)
		}
		c := h.campaign()
		if c.Status != domain.CampaignCompleted || c.Verdict != domain.VerdictFail || c.Cleanup != domain.CleanupClean {
			t.Fatalf("status %s verdict %s cleanup %s", c.Status, c.Verdict, c.Cleanup)
		}
		evs, err := h.db.CampaignEventsAfter(context.Background(), h.id, 0, 100000)
		if err != nil {
			t.Fatal(err)
		}
		var t0, cleaning time.Time
		order, at := []string{}, map[string]time.Time{}
		for _, ev := range evs {
			switch {
			case ev.Type == "campaign.t0":
				t0 = ev.OccurredAt
			case ev.Type == stepEvent:
				order = append(order, ev.Summary)
				at[ev.Summary] = ev.OccurredAt
			case ev.Type == "campaign.transition" && ev.Summary == "cleanup":
				cleaning = ev.OccurredAt
			}
		}
		want := "setup pre: passed|checks mid: passed|checks missing: failed|checks post: skipped|teardown reset: passed"
		if got := strings.Join(order, "|"); got != want {
			t.Fatalf("order\n got %s\nwant %s", got, want)
		}
		if t0.IsZero() || cleaning.IsZero() {
			t.Fatalf("no T0 (%s) or cleanup transition (%s)", t0, cleaning)
		}
		if !at["setup pre: passed"].Before(t0) && !at["setup pre: passed"].Equal(t0) {
			t.Fatal("setup ran after traffic started")
		}
		if mid := at["checks mid: passed"].Sub(t0); mid <= 0 || mid >= 120*sec {
			t.Fatalf("during check at T+%s, want while the lanes run", mid)
		}
		if after := at["checks missing: failed"].Sub(t0); after < 120*sec {
			t.Fatalf("after check at T+%s, before the lanes stopped", after)
		}
		if at["teardown reset: passed"].After(cleaning) {
			t.Fatal("teardown ran after lane cleanup started")
		}
	})
}

// TestMixedScenarioSetupFailureSendsNoTraffic: a failed setup step fails the
// run before any lane starts, and teardown still runs (AC-1).
func TestMixedScenarioSetupFailureSendsNoTraffic(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		h := newHarness(t)
		h.deps.Steps = noSteps{}
		h.s.Steps = &scenario.StepPlan{
			Setup:    []scenario.Step{{Name: "missing", Type: scenario.StepCheckAlert, Timeout: 4 * time.Second, Expect: &scenario.Expect{Alert: "CT_Missing"}}},
			Teardown: []scenario.Step{{Name: "reset", Type: scenario.StepCleanup}},
		}
		if err := h.run(context.Background()); err != nil {
			t.Fatal(err)
		}
		if c := h.campaign(); c.Status != domain.CampaignCompleted || c.Verdict != domain.VerdictFail {
			t.Fatalf("status %s verdict %s", c.Status, c.Verdict)
		}
		evs, _ := h.db.CampaignEventsAfter(context.Background(), h.id, 0, 100000)
		teardown := false
		for _, ev := range evs {
			if ev.Type == "campaign.t0" || ev.Type == dispatchEvent {
				t.Fatalf("traffic started after a failed setup: %s", ev.Summary)
			}
			teardown = teardown || ev.Summary == "teardown reset: passed"
		}
		if !teardown {
			t.Fatal("teardown did not run")
		}
	})
}
