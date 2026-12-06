package engine

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/cmetech/oscar-corrtest/internal/campaign/lane"
	"github.com/cmetech/oscar-corrtest/internal/campaign/receivers"
	"github.com/cmetech/oscar-corrtest/internal/campaign/scenario"
	"github.com/cmetech/oscar-corrtest/internal/campaign/targetops"
	"github.com/cmetech/oscar-corrtest/internal/domain"
	"github.com/cmetech/oscar-corrtest/internal/oscar"
	corr "github.com/cmetech/oscar-corrtest/internal/scenario"
)

// Controller traces (OSC-490 AC-3a) are the frozen oracle for engine pacing:
// testdata/controller-traces holds one trace per built-in, recorded from the
// engine as it was before scenarios became files. -update-traces rewrites
// them; only do that for a deliberate engine change. The trace runs every
// controller-paced lane (correlation, resend, native ordinary, standing and
// breaker, fingerprint, tasks, report, maintenance, receivers); the managed
// TL1 lane has its own contract tests (managed_contract_test.go).
var updateTraces = flag.Bool("update-traces", false, "rewrite the frozen controller traces")

const traceRunID = "trace-run"

// traceClock is campaign time inside a synctest bubble: it starts at the
// bubble's fixed epoch and advances only when every goroutine is blocked.
type traceClock struct{}

func (traceClock) Now() time.Time { return time.Now() }
func (traceClock) SleepUntil(ctx context.Context, t time.Time) bool {
	tm := time.NewTimer(time.Until(t))
	defer tm.Stop()
	select {
	case <-tm.C:
		return true
	case <-ctx.Done():
		return false
	}
}

type traceLog struct {
	mu    sync.Mutex
	t0    time.Time
	lines []string
}

func (l *traceLog) add(format string, args ...any) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.lines = append(l.lines, fmt.Sprintf("%s %s", time.Since(l.t0), fmt.Sprintf(format, args...)))
}

// traceStore and traceTarget accept what the controller lanes write; any
// other call hits the nil embedded interface and fails the trace.
type traceStore struct{ Store }

func (traceStore) AppendCampaignEvent(context.Context, string, string, string, string, json.RawMessage, time.Time) error {
	return nil
}
func (traceStore) LinkCampaignRun(context.Context, string, string, string) error { return nil }
func (traceStore) RecordMutation(context.Context, domain.CampaignMutation) (int64, error) {
	return 1, nil
}
func (traceStore) OpenMutations(context.Context, string) ([]domain.CampaignMutation, error) {
	return nil, nil
}
func (traceStore) MarkMutationRestored(context.Context, int64, time.Time) error { return nil }

type traceTarget struct {
	Target
	log *traceLog
}

func (traceTarget) PolicyStatus(context.Context, string, string, string) (targetops.PolicyStatus, error) {
	return targetops.PolicyStatus{}, nil
}
func (traceTarget) CreateDraft(_ context.Context, def targetops.PolicyDefinition, _ int) (targetops.Policy, error) {
	return targetops.Policy{ID: def.Name}, nil
}
func (traceTarget) Activate(_ context.Context, id, _, _ string, _ int, _ time.Duration) (targetops.Policy, error) {
	return targetops.Policy{ID: id}, nil
}
func (t traceTarget) PostAlert(_ context.Context, a Alert) (int, error) {
	t.log.add("resend %s startsAt=%s", a.Name, a.StartsAt.Sub(t.log.t0))
	return 200, nil
}

func (t traceTarget) PostAlertGroup(_ context.Context, req oscar.AlertGroupRequest) (int, error) {
	t.log.add("resolve group alerts=%d", len(req.Alerts))
	return 200, nil
}
func (t traceTarget) History(context.Context, string, time.Time, time.Time) ([]oscar.HistoryRecord, error) {
	t.log.add("history read")
	return nil, nil
}

func (t traceTarget) AlertLimits(context.Context) (targetops.AlertLimits, error) {
	return targetops.AlertLimits{Overrides: json.RawMessage(`{}`)}, nil
}
func (t traceTarget) SetAlertLimits(_ context.Context, _ int, o json.RawMessage) (targetops.AlertLimits, error) {
	t.log.add("alert limits %s", o)
	return targetops.AlertLimits{Overrides: o}, nil
}

// traceFingerprint, traceUser, traceMaint and traceRx log each call of the
// facet lanes, so their pacing is part of the trace.
type traceFingerprint struct{ log *traceLog }

func (f traceFingerprint) Preflight(context.Context) (string, error) {
	f.log.add("fingerprint preflight")
	return "", nil
}
func (f traceFingerprint) Enable(context.Context, targetops.FingerprintDefinition, string, time.Duration) (string, error) {
	f.log.add("fingerprint enable")
	return "pub", nil
}
func (f traceFingerprint) Disable(context.Context, targetops.FingerprintDefinition, string, time.Duration) error {
	f.log.add("fingerprint disable")
	return nil
}

type traceUser struct {
	UserOps
	log *traceLog
}

func (u traceUser) RunTask(_ context.Context, job, _ string) (string, error) {
	u.log.add("task run %s", job)
	return "task", nil
}
func (traceUser) TaskResult(context.Context, string) (string, bool, error) {
	return "success", true, nil
}
func (u traceUser) Report(_ context.Context, key string) (targetops.ReportInfo, error) {
	u.log.add("report run %s", key)
	return targetops.ReportInfo{ID: key}, nil
}
func (traceUser) RunReport(_ context.Context, _, requestID string, _, _ time.Time) (string, string, error) {
	return requestID, "queued", nil
}
func (traceUser) ReportRunState(context.Context, string) (string, string, error) {
	return "artifact_failed", "", nil
}

type traceMaint struct {
	MaintOps
	log *traceLog
}

func (traceMaint) MaintPatterns(context.Context) ([]targetops.MaintPattern, error) { return nil, nil }
func (traceMaint) MaintTemplates(context.Context) ([]targetops.MaintTemplate, error) {
	return nil, nil
}
func (traceMaint) CreateMaintPattern(context.Context, targetops.MaintPattern) error   { return nil }
func (traceMaint) CreateMaintTemplate(context.Context, targetops.MaintTemplate) error { return nil }
func (m traceMaint) EnableMaint(_ context.Context, w targetops.MaintWindow) (targetops.MaintEnabled, error) {
	m.log.add("maintenance enable %s-%s", w.Start.Sub(m.log.t0), w.End.Sub(m.log.t0))
	return targetops.MaintEnabled{CR: w.CR, Status: "scheduled", Patterns: w.Patterns, Handlers: w.Handlers}, nil
}
func (m traceMaint) MaintStatus(context.Context, string) (targetops.MaintStatus, error) {
	m.log.add("maintenance status")
	return targetops.MaintStatus{}, nil
}

type traceRx struct {
	ReceiverOps
	log *traceLog
	mu  *sync.Mutex
	els map[string][]receivers.MappingElement
}

func (x traceRx) Mapping(_ context.Context, ns, name string) ([]receivers.MappingElement, bool, error) {
	x.mu.Lock()
	defer x.mu.Unlock()
	els, ok := x.els[ns+"/"+name]
	return els, ok, nil
}
func (x traceRx) CreateMapping(_ context.Context, ns, name, _ string, els []receivers.MappingElement) error {
	x.mu.Lock()
	defer x.mu.Unlock()
	x.els[ns+"/"+name] = els
	return nil
}
func (x traceRx) Send(_ context.Context, rx, profile string, p receivers.Probe) error {
	x.log.add("receiver probe %s %s startsAt=%s", rx, profile, p.StartsAt.Sub(x.log.t0))
	return nil
}
func (x traceRx) ProbeHistory(context.Context, time.Time, time.Time) ([]oscar.HistoryRecord, error) {
	x.log.add("receiver history read")
	return nil, nil
}

func (traceRx) ActiveProbes(context.Context, string) ([]receivers.ActiveAlert, error) {
	return nil, nil
}
func (traceRx) ResolveNative(context.Context, []receivers.ActiveAlert) error { return nil }

type traceSender struct{ log *traceLog }

func (s traceSender) Send(_ context.Context, e lane.Event, _, laneName string) (int, error) {
	s.log.add("native %s %s %s startsAt=%s", laneName, e.Kind, e.Identity, e.StartsAt.Sub(s.log.t0))
	return 200, nil
}

// correlationRunTime stands in for a correlation run's duration, so Parallel
// slots fill as they would against OSCAR.
const correlationRunTime = 90 * time.Second

func controllerTrace(t *testing.T, s scenario.Scenario) string {
	t.Helper()
	var out []string
	synctest.Test(t, func(t *testing.T) {
		log := &traceLog{t0: time.Now()}
		d := Deps{Store: traceStore{}, Target: traceTarget{log: log}, nativeSender: traceSender{log}, TargetID: "trace-target",
			Fingerprint: traceFingerprint{log}, UserOps: traceUser{log: log}, Maintenance: traceMaint{log: log},
			Receivers: traceRx{log: log, mu: &sync.Mutex{}, els: map[string][]receivers.MappingElement{}},
			Correlate: func(ctx context.Context, _ string, doc corr.Scenario, _ string) (domain.Run, error) {
				raw, _ := json.Marshal(doc)
				sum := sha256.Sum256(raw)
				log.add("correlation %s alerts=%d doc=%s", doc.Name, docAlerts(doc), hex.EncodeToString(sum[:6]))
				select {
				case <-time.After(correlationRunTime):
				case <-ctx.Done():
				}
				return domain.Run{ID: "run"}, nil
			}}
		r := &run{e: New(d, traceClock{}), id: traceRunID, s: s, t0: log.t0, cohorts: map[string]*cohortMember{},
			notifiers: map[string]string{"CAMPAIGN_SINK": "sink", "ALERTHISTORY": "history"}}
		ctx, cancel := context.WithDeadline(context.Background(), r.at("drain", true))
		defer cancel()
		var wg sync.WaitGroup
		wg.Go(func() { r.correlation(ctx) })
		wg.Go(func() { r.nativeOrdinaryPhase(ctx) })
		wg.Go(func() { r.standingPhase(ctx) })
		wg.Go(func() { r.fingerprintPhase(ctx) })
		wg.Go(func() { r.taskPhase(ctx) })
		wg.Go(func() { r.reportPhase(ctx) })
		wg.Go(func() { r.maintenancePhase(ctx) })
		wg.Go(func() { r.receiversPhase(ctx) })
		wg.Go(func() {
			if err := r.createDrafts(ctx); err != nil {
				log.add("drafts error %v", err)
				return
			}
			r.resendPhase(ctx)
		})
		wg.Wait()

		plan := lane.Compile(traceRunID, s.Seed, s.Baseline, s.Phase("drain").Start)
		raw, _ := json.Marshal(plan.Events)
		sum := sha256.Sum256(raw)
		static := []string{
			fmt.Sprintf("scenario %s@%s seed=%d hash=%s", s.ID, s.Version, s.Seed, s.Hash()),
			fmt.Sprintf("worker events=%d firings=%d resolves=%d tickets=%d digest=%s", len(plan.Events), plan.Firings, plan.Resolves, plan.Tickets, hex.EncodeToString(sum[:])),
			fmt.Sprintf("controller rate=%.4f spike=%.4f", s.ControllerFiringRate(), s.ControllerSpikeRate()),
		}
		for _, item := range corrItems(s.Correlation) {
			static = append(static, fmt.Sprintf("corr item %s %s ticket=%t alerts=%.0f", item.kind, refName(item.ref), item.ticket, item.alerts))
		}
		if s.Tasks != nil {
			for _, q := range s.Tasks.Requests(r.at("drain", false).Sub(r.t0)) {
				static = append(static, fmt.Sprintf("task request at=%s runs=%d", q.At, q.Runs))
			}
		}
		if s.Receivers != nil {
			for _, at := range rxTicks(*s.Receivers, s.Baseline.Bursts) {
				static = append(static, fmt.Sprintf("receiver probe at=%s", at))
			}
		}
		if s.Maintenance != nil {
			start, end := r.maintBounds()
			static = append(static, fmt.Sprintf("maintenance window %s-%s", start.Sub(r.t0), end.Sub(r.t0)))
		}
		if s.Breaker != nil {
			settle, probe, tail := r.breakerTiming()
			static = append(static, fmt.Sprintf("breaker settle=%s probe=%s tail=%s", settle, probe, tail))
		}
		if s.Standing != nil {
			static = append(static, fmt.Sprintf("standing members=%d", len(r.standingMembers())))
		}
		if s.Fingerprint != nil {
			merge, split := r.fpDevices(1)
			static = append(static, fmt.Sprintf("fingerprint round devices %s %s", merge, split))
		}
		sort.Strings(log.lines) // lines at one instant come from concurrent goroutines
		out = append(static, log.lines...)
	})
	return strings.Join(out, "\n") + "\n"
}

func traceFile(s scenario.Scenario) string {
	return filepath.Join("testdata", "controller-traces", s.ID+"@"+s.Version+".trace")
}

// TestControllerTracesMatchFrozenOracle (OSC-490 AC-3a): every built-in's
// controller trace under a fixed seed, run identity and clock, from the Go
// scenario and from its shipped file, equals the trace frozen from the
// unchanged engine.
func TestControllerTracesMatchFrozenOracle(t *testing.T) {
	for _, s := range scenario.Builtins() {
		t.Run(s.ID+"@"+s.Version, func(t *testing.T) {
			got := controllerTrace(t, s)
			if *updateTraces {
				if err := os.MkdirAll(filepath.Dir(traceFile(s)), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(traceFile(s), []byte(got), 0o644); err != nil { // #nosec G306 -- test fixture
					t.Fatal(err)
				}
				return
			}
			want, err := os.ReadFile(traceFile(s))
			if err != nil {
				t.Fatal(err)
			}
			if got != string(want) {
				t.Fatalf("controller trace differs from %s (first difference: %s)", traceFile(s), firstDiff(string(want), got))
			}
			fromFile, err := scenario.BuiltinFile(s.ID + "@" + s.Version)
			if err != nil {
				t.Fatal(err)
			}
			if got := controllerTrace(t, fromFile); got != string(want) {
				t.Fatalf("file-loaded controller trace differs from %s (first difference: %s)", traceFile(s), firstDiff(string(want), got))
			}
		})
	}
}

func firstDiff(want, got string) string {
	w, g := strings.Split(want, "\n"), strings.Split(got, "\n")
	for i := range max(len(w), len(g)) {
		var a, b string
		if i < len(w) {
			a = w[i]
		}
		if i < len(g) {
			b = g[i]
		}
		if a != b {
			return fmt.Sprintf("line %d: want %q, got %q", i+1, a, b)
		}
	}
	return "none"
}
