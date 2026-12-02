package historyqual_test

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cmetech/oscar-corrtest/internal/historyqual"
)

func agedFixture(t *testing.T) (historyqual.Plan, historyqual.FixtureManifest, historyqual.FixtureCompletion, historyqual.Snapshot, time.Time) {
	t.Helper()
	p, _ := historyqual.CompileAgedFanIn("run", "lab", time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC), 1, 1)
	s := fanInSnapshot(t, p, 1)
	id := "12345678-1234-5678-1234-123456789abc"
	for i := range s.Histories {
		s.Histories[i].ID = id
	}
	for i := range s.Pairs {
		s.Pairs[i].HistoryID = id
	}
	for i := range s.Receipts {
		r := &s.Receipts[i]
		if r.HistoryID != "" {
			r.HistoryID = id
			copy := *r.Proof
			r.Proof = &copy
			r.Proof.HistoryID = id
		}
	}
	db := func(at time.Time) historyqual.DatabaseInfo {
		return historyqual.DatabaseInfo{Host: "db", ServerID: "server", ServerTime: at, Uptime: 100 + uint64(at.Sub(p.Start)/time.Second)}
	}
	s.Database = db(s.CollectedAt)
	m, err := historyqual.BuildFanInFixtureManifest(p, s)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(m)
	manifestDigest := sha256.Sum256(raw)
	rowDigest := sha256.Sum256([]byte("corrtest/OSC-419/fanin/" + m.PlanDigest + "/" + id))
	end := m.CompletionDeadline.Add(-time.Second)
	c := historyqual.FixtureCompletion{Format: "corrtest-fanin-fixture-completion-v1", RunID: p.RunID, Target: p.Target, PlanDigest: m.PlanDigest, ManifestDigest: fmt.Sprintf("%x", manifestDigest), MeasuredStart: m.MeasuredStart, Database: db(end), ResumeVerifiedAt: end.Add(-10 * time.Second), QueryStartedAt: end.Add(-time.Second), QueryCompletedAt: end, CapturedAt: end, QueryMillis: 1000, WritersRunning: true, RouteReady: true, EnvironmentDigest: strings.Repeat("e", 64), EnvironmentBaselineDigest: strings.Repeat("b", 64), SeedProofDigest: strings.Repeat("s", 64), DepthEvidence: "OPERATOR_VERIFIED_DEPTH", Rows: []historyqual.FixtureDepthRow{{HistoryID: id, Fingerprint: m.Rows[0].Fingerprint, Source: m.Rows[0].Source, FixtureDigest: fmt.Sprintf("%x", rowDigest), FixtureReceipts: 55000, OrdinaryReceipts: 55005, OldestFixtureAt: p.Start.Add(-24 * time.Hour), NewestFixtureAt: p.Start.Add(-24 * time.Hour)}}}
	c.SeedProofDigest = strings.Repeat("a", 64)
	now := m.CompletionDeadline.Add(time.Second)
	s.CollectedAt = now
	s.Database = db(now)
	return p, m, c, s, now
}
func TestAgedFanInCompletionRequiresExactFreshPinsAndOperatorProof(t *testing.T) {
	p, m, c, s, now := agedFixture(t)
	if err := historyqual.ValidateFanInFixtureCompletion(p, m, c, s, now); err != nil {
		t.Fatal(err)
	}
	cases := map[string]func(*historyqual.FixtureCompletion){
		"foreign plan":             func(c *historyqual.FixtureCompletion) { c.PlanDigest = strings.Repeat("f", 64) },
		"foreign manifest":         func(c *historyqual.FixtureCompletion) { c.ManifestDigest = strings.Repeat("f", 64) },
		"short fixture":            func(c *historyqual.FixtureCompletion) { c.Rows[0].FixtureReceipts-- },
		"ordinary shortfall":       func(c *historyqual.FixtureCompletion) { c.Rows[0].OrdinaryReceipts = 55000 },
		"synthetic in collection":  func(c *historyqual.FixtureCompletion) { c.Rows[0].NewestFixtureAt = p.Start },
		"writers stopped":          func(c *historyqual.FixtureCompletion) { c.WritersRunning = false },
		"route not ready":          func(c *historyqual.FixtureCompletion) { c.RouteReady = false },
		"no baseline binding":      func(c *historyqual.FixtureCompletion) { c.EnvironmentBaselineDigest = "" },
		"query before resume":      func(c *historyqual.FixtureCompletion) { c.ResumeVerifiedAt = c.QueryCompletedAt },
		"fictional query duration": func(c *historyqual.FixtureCompletion) { c.QueryMillis = 90000 },
		"stale completion": func(c *historyqual.FixtureCompletion) {
			c.QueryCompletedAt = m.CompletionDeadline.Add(-61 * time.Second)
		},
		"late completion": func(c *historyqual.FixtureCompletion) { c.CapturedAt = m.CompletionDeadline.Add(time.Second) },
		"database reset":  func(c *historyqual.FixtureCompletion) { c.Database.Uptime = 10 },
		"duplicate row":   func(c *historyqual.FixtureCompletion) { c.Rows = append(c.Rows, c.Rows[0]) },
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			copy := c
			copy.Rows = append([]historyqual.FixtureDepthRow{}, c.Rows...)
			mutate(&copy)
			if historyqual.ValidateFanInFixtureCompletion(p, m, copy, s, now) == nil {
				t.Fatal("unsafe completion accepted")
			}
		})
	}
	if historyqual.ValidateFanInFixtureCompletion(p, m, c, s, m.MeasuredStart) == nil {
		t.Fatal("post-deadline validation allowed catch-up")
	}
	s.Histories[0].Status = "resolved"
	if historyqual.ValidateFanInFixtureCompletion(p, m, c, s, now) == nil {
		t.Fatal("changed pinned row accepted")
	}
}

func TestAgedFanInLedgerRequiresBoundSingleUseReadyEvidence(t *testing.T) {
	p, _, _, _, _ := agedFixture(t)
	entries := fanInLedger(t, p)
	split := 0
	for i, e := range entries {
		if e.Kind == "offer" && e.At.Equal(p.Start.Add(930*time.Second)) {
			split = i
			break
		}
	}
	s := *entries[split-1].Snapshot
	m, err := historyqual.BuildFanInFixtureManifest(p, s)
	if err != nil {
		t.Fatal(err)
	}
	_, _, c, _, _ := agedFixture(t)
	raw, _ := json.Marshal(m)
	hash := sha256.Sum256(raw)
	c.ManifestDigest = fmt.Sprintf("%x", hash)
	dbAt := func(at time.Time) historyqual.DatabaseInfo {
		d := m.Database
		d.Uptime += uint64(at.Sub(d.ServerTime) / time.Second)
		d.ServerTime = at
		return d
	}
	c.Database = dbAt(c.QueryCompletedAt)
	pin := m.Rows[0]
	c.Rows[0].HistoryID = pin.HistoryID
	c.Rows[0].Fingerprint = pin.Fingerprint
	c.Rows[0].Source = pin.Source
	sum := sha256.Sum256([]byte("corrtest/OSC-419/fanin/" + m.PlanDigest + "/" + pin.HistoryID))
	c.Rows[0].FixtureDigest = fmt.Sprintf("%x", sum)
	s.CollectedAt = m.CompletionDeadline.Add(time.Second)
	s.Database = dbAt(s.CollectedAt)
	raw, _ = json.Marshal(c)
	sum = sha256.Sum256(raw)
	mtime := c.CapturedAt
	extra := []historyqual.Entry{{Kind: "fixture-hold", At: m.HoldStart, FixtureManifest: &m}, {Kind: "observation", At: s.CollectedAt, Snapshot: &s}, {Kind: "fixture-ready", At: s.CollectedAt, FixtureCompletion: &c, FixtureCompletionDocument: string(raw), FixtureCompletionModifiedAt: &mtime, FixtureConsumedDigest: fmt.Sprintf("%x", sum)}}
	all := append([]historyqual.Entry{}, entries[:split]...)
	all = append(all, extra...)
	all = append(all, entries[split:]...)
	for i := range all {
		all[i].Sequence = i + 1
	}
	report := historyqual.EvaluateLedger(p, all, nil)
	if !report.EvidenceValid || report.Verdict != "PASS" || report.Fixture == nil || report.Fixture.Status != "PASS" {
		t.Fatalf("%+v", report)
	}
	for _, alias := range []string{"writersRunning", "writerſRunning"} {
		t.Run("duplicate raw completion key "+alias, func(t *testing.T) {
			altered := append([]historyqual.Entry{}, all...)
			for i := range altered {
				if altered[i].Kind == "fixture-ready" {
					altered[i].FixtureCompletionDocument = strings.Replace(altered[i].FixtureCompletionDocument, `"writersRunning":true`, `"`+alias+`":false,"writersRunning":true`, 1)
					sum := sha256.Sum256([]byte(altered[i].FixtureCompletionDocument))
					altered[i].FixtureConsumedDigest = fmt.Sprintf("%x", sum)
				}
			}
			if historyqual.EvaluateLedger(p, altered, nil).Verdict == "PASS" {
				t.Fatal("duplicate readiness field passed")
			}
		})
	}
	for _, kind := range []string{"fixture-hold", "fixture-ready"} {
		t.Run("missing "+kind, func(t *testing.T) {
			altered := []historyqual.Entry{}
			for _, e := range all {
				if e.Kind != kind {
					e.Sequence = len(altered) + 1
					altered = append(altered, e)
				}
			}
			r := historyqual.EvaluateLedger(p, altered, nil)
			if r.Verdict == "PASS" {
				t.Fatal("missing fixture proof passed")
			}
		})
	}
}

func TestGoAgedManifestAcceptedByOperatorHelper(t *testing.T) {
	p, _ := historyqual.CompileAgedFanIn("run", "lab", time.Now().UTC().Truncate(time.Second).Add(-35*time.Second), 1, 1)
	s := fanInSnapshot(t, p, 1)
	for i := range s.Receipts {
		r := &s.Receipts[i]
		r.ID = fmt.Sprint(i + 1)
		copy := *r.Proof
		r.Proof = &copy
		r.Proof.ReceiptID = r.ID
	}
	s.Database = historyqual.DatabaseInfo{Host: "db", ServerID: "server", ServerTime: s.CollectedAt, Uptime: 10000}
	m, err := historyqual.BuildFanInFixtureManifest(p, s)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	for name, obj := range map[string]any{"go-plan.json": p, "go-manifest.json": m} {
		raw, _ := json.Marshal(obj)
		if err := os.WriteFile(filepath.Join(dir, name), raw, 0600); err != nil {
			t.Fatal(err)
		}
	}
	scripts := filepath.Join(dir, "scripts")
	if err := os.Mkdir(scripts, 0700); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"seed_fanin_receipts.py", "test_seed_fanin_receipts.py"} {
		raw, err := os.ReadFile(filepath.Join("../../scripts", name))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(scripts, name), raw, 0600); err != nil {
			t.Fatal(err)
		}
	}
	script := `import sys,pathlib
sys.path.insert(0,str(pathlib.Path(sys.argv[1])/'scripts'))
from test_seed_fanin_receipts import fixture_inputs,call_baseline
folder=pathlib.Path(sys.argv[1]);fixture_inputs(folder)
for name in ('plan','manifest'):
 (folder/(name+'.json')).write_bytes((folder/('go-'+name+'.json')).read_bytes())
result=call_baseline(folder)
if result.returncode: raise SystemExit(result.stderr)
`
	out, err := exec.Command("python3", "-B", "-X", "pycache_prefix=", "-c", script, dir).CombinedOutput()
	if err != nil {
		t.Fatalf("Go/operator protocol mismatch: %v: %s", err, out)
	}
	if _, err := os.Stat(filepath.Join(scripts, "__pycache__")); !os.IsNotExist(err) {
		t.Fatal("interop wrote bytecode into source inputs", err)
	}
}

type agedHoldObserver struct {
	t      *testing.T
	now    *time.Time
	origin time.Time
}

func (o agedHoldObserver) Inspect(context.Context) (historyqual.DatabaseInfo, error) {
	return historyqual.DatabaseInfo{Host: "db", ServerID: "server", ServerTime: *o.now, Uptime: 10000 + uint64(o.now.Sub(o.origin)/time.Second)}, nil
}
func (o agedHoldObserver) Collect(_ context.Context, p historyqual.Plan) (historyqual.Snapshot, error) {
	s := fanInSnapshot(o.t, p, 1)
	s.CollectedAt = *o.now
	s.Database, _ = o.Inspect(context.Background())
	receipts := []historyqual.Receipt{}
	pairs := []historyqual.Pair{}
	for _, r := range s.Receipts {
		if !r.ObservedAt.After(*o.now) {
			receipts = append(receipts, r)
			if r.HistoryID != "" {
				pairs = append(pairs, historyqual.Pair{HistoryID: r.HistoryID, Fingerprint: r.NativeFingerprint, Start: r.NativeStart})
			}
		}
	}
	s.Receipts = receipts
	s.Pairs = pairs
	if len(receipts) == 0 {
		s.Histories = nil
	}
	return s, nil
}
func TestAgedFanInRunnerStopsDuringHoldWithoutReadyProof(t *testing.T) {
	for _, cancelHold := range []bool{false, true} {
		t.Run(fmt.Sprint("cancel=", cancelHold), func(t *testing.T) {
			now := time.Now().UTC().Truncate(time.Second)
			origin := now
			p, _ := historyqual.CompileAgedFanIn("run", "lab", now, 1, 1)
			input := &safeRecordingInput{}
			dir := filepath.Join(t.TempDir(), "run")
			err := historyqual.RunQualification(context.Background(), historyqual.RunOptions{Plan: p, Directory: dir, ConfirmTarget: "lab", ExternalCleanup: true, Input: input, Observer: agedHoldObserver{t, &now, origin}, Now: func() time.Time { return now }, Wait: func(ctx context.Context, d time.Duration) error {
				now = now.Add(d)
				if cancelHold && now.Sub(origin) > 60*time.Second {
					return context.Canceled
				}
				return nil
			}, FixtureCompletionPath: filepath.Join(t.TempDir(), "missing.json")})
			if err == nil || len(input.sent) != 5 {
				t.Fatalf("continued measured traffic: %v offers=%d", err, len(input.sent))
			}
			if _, err := os.Stat(filepath.Join(dir, "fixture-manifest.json")); err != nil {
				t.Fatal("did not reach calibrated hold", err)
			}
			_, entries, err := historyqual.ReadLedger(dir)
			if err != nil {
				t.Fatal(err)
			}
			if entries[len(entries)-1].Outcome != "inconclusive" {
				t.Fatal("lost cancellation result")
			}
		})
	}
}
