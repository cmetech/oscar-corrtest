package runtime

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"time"

	campaignscenario "github.com/cmetech/oscar-corrtest/internal/campaign/scenario"
	"github.com/cmetech/oscar-corrtest/internal/campaign/score"
	"github.com/cmetech/oscar-corrtest/internal/domain"
	storage "github.com/cmetech/oscar-corrtest/internal/persistence/sqlite"
)

// ErrSuiteNotFound is returned for an unknown suite or suite run.
var ErrSuiteNotFound = errors.New("suite not found")

// ErrSuiteActive is returned when a suite is already running.
var ErrSuiteActive = errors.New("a suite is already running")

// SuiteOptions describes one suite start; every member runs with them.
type SuiteOptions struct {
	ReleaseLabel, Trigger, TriggerIdentity, RunBy string
	// Provenance is applied to members that are full qualification runs.
	Provenance *domain.CampaignProvenance
}

// SuiteComparison compares a suite run with the previous compatible one.
type SuiteComparison struct {
	PreviousSuiteRunID string                  `json:"previousSuiteRunId,omitempty"`
	NoBaseline         bool                    `json:"noBaseline,omitempty"`
	Regression         bool                    `json:"regression,omitempty"`
	Members            []SuiteMemberComparison `json:"members,omitempty"`
}

type SuiteMemberComparison struct {
	Scenario           string              `json:"scenario"`
	CampaignID         string              `json:"campaignId,omitempty"`
	PreviousCampaignID string              `json:"previousCampaignId,omitempty"`
	Verdict            domain.Verdict      `json:"verdict,omitempty"`
	PreviousVerdict    domain.Verdict      `json:"previousVerdict,omitempty"`
	Regression         bool                `json:"regression,omitempty"`
	Deltas             []score.MetricDelta `json:"deltas,omitempty"`
}

// SaveCampaignSuite validates and stores a named, ordered suite. Every member
// must resolve now; it is resolved again, and frozen, when a run starts.
func (r *Runtime) SaveCampaignSuite(ctx context.Context, s domain.CampaignSuite) (domain.CampaignSuite, error) {
	if s.Name == "" || len(s.Members) == 0 {
		return s, errors.New("a suite needs a name and at least one member")
	}
	required := false
	for _, m := range s.Members {
		if _, _, err := r.resolveMember(ctx, m.Scenario); err != nil {
			return s, err
		}
		required = required || m.Required
	}
	if !required {
		return s, errors.New("a suite needs at least one required member")
	}
	s.UpdatedAt = time.Now().UTC()
	return s, r.database.SaveCampaignSuite(ctx, s)
}

func (r *Runtime) CampaignSuites(ctx context.Context) ([]domain.CampaignSuite, error) {
	return r.database.CampaignSuites(ctx)
}

func (r *Runtime) CampaignSuiteRuns(ctx context.Context, suite string) ([]domain.CampaignSuiteRun, error) {
	return r.database.CampaignSuiteRuns(ctx, suite)
}

func (r *Runtime) CampaignSuiteRun(ctx context.Context, id string) (domain.CampaignSuiteRun, error) {
	run, err := r.database.GetCampaignSuiteRun(ctx, id)
	if errors.Is(err, storage.ErrNotFound) {
		return run, ErrSuiteNotFound
	}
	return run, err
}

// resolveMember resolves a built-in id@version or a saved name[@N].
func (r *Runtime) resolveMember(ctx context.Context, ref string) (campaignscenario.Scenario, domain.FrozenSuiteMember, error) {
	if s, ok := campaignscenario.Lookup(ref); ok {
		return s, domain.FrozenSuiteMember{ScenarioID: s.ID, ScenarioVersion: s.Version, ScenarioVersionHash: s.Hash()}, nil
	}
	s, v, err := r.ResolveCampaignScenario(ctx, ref)
	if err != nil {
		return s, domain.FrozenSuiteMember{}, fmt.Errorf("suite member %s: %w", ref, err)
	}
	return s, domain.FrozenSuiteMember{ScenarioID: s.ID, ScenarioVersion: strconv.Itoa(v.Version), ScenarioVersionHash: v.SHA256}, nil
}

// StartCampaignSuite freezes the suite's membership, required flags and each
// member's scenario version, then runs the members in order in the
// background, one campaign at a time, with one report and one verdict.
func (r *Runtime) StartCampaignSuite(ctx context.Context, name string, o SuiteOptions) (domain.CampaignSuiteRun, error) {
	if err := ValidateReleaseLabel(o.ReleaseLabel); err != nil {
		return domain.CampaignSuiteRun{}, err
	}
	suite, err := r.database.GetCampaignSuite(ctx, name)
	if errors.Is(err, storage.ErrNotFound) {
		return domain.CampaignSuiteRun{}, ErrSuiteNotFound
	}
	if err != nil {
		return domain.CampaignSuiteRun{}, err
	}
	var raw [8]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return domain.CampaignSuiteRun{}, err
	}
	run := domain.CampaignSuiteRun{ID: "suite_" + hex.EncodeToString(raw[:]), Suite: name, ReleaseLabel: o.ReleaseLabel,
		TargetID: r.campaignTargetID(), Status: "RUNNING", StartedAt: time.Now().UTC()}
	scenarios := make([]campaignscenario.Scenario, len(suite.Members))
	for i, m := range suite.Members {
		s, frozen, err := r.resolveMember(ctx, m.Scenario)
		if err != nil {
			return domain.CampaignSuiteRun{}, err
		}
		frozen.Scenario, frozen.Required = m.Scenario, m.Required
		scenarios[i], run.Members = s, append(run.Members, frozen)
	}
	sctx, cancel := context.WithCancel(r.rootCtx)
	r.activeMu.Lock()
	switch {
	case r.closing:
		err = errors.New("runtime is closing")
	case r.suiteCancel != nil:
		err = ErrSuiteActive
	default:
		r.suiteCancel = cancel
		r.runWG.Add(1)
	}
	r.activeMu.Unlock()
	if err != nil {
		cancel()
		return domain.CampaignSuiteRun{}, err
	}
	if err := r.database.CreateCampaignSuiteRun(ctx, run); err != nil {
		cancel()
		r.endSuite()
		return domain.CampaignSuiteRun{}, err
	}
	go func() {
		defer cancel()
		defer r.endSuite()
		r.runSuite(sctx, run, scenarios, o)
	}()
	return run, nil
}

func (r *Runtime) endSuite() {
	r.activeMu.Lock()
	if r.suiteCancel != nil {
		r.suiteCancel()
	}
	r.suiteCancel = nil
	r.activeMu.Unlock()
	r.runWG.Done()
}

func (r *Runtime) runSuite(ctx context.Context, run domain.CampaignSuiteRun, scenarios []campaignscenario.Scenario, o SuiteOptions) {
	stable := context.WithoutCancel(ctx)
	for i := range run.Members {
		m := &run.Members[i]
		opts := CampaignOptions{Scenario: scenarios[i], Trigger: o.Trigger, TriggerIdentity: o.TriggerIdentity, RunBy: o.RunBy,
			ReleaseLabel: o.ReleaseLabel, ScenarioVersion: m.ScenarioVersion, ScenarioVersionHash: m.ScenarioVersionHash}
		if scenarios[i].RequiresComparisonProvenance() {
			opts.Provenance = o.Provenance
		}
		if ctx.Err() != nil {
			m.Error = "suite stopped before this member started"
		} else if c, err := r.StartCampaign(stable, opts); err != nil {
			m.Error = err.Error()
		} else {
			m.CampaignID = c.ID
			if !r.waitCampaign(ctx, c.ID) {
				return // the runtime is closing; the next start marks this suite run INTERRUPTED
			}
			if done, err := r.database.GetCampaign(stable, c.ID); err == nil {
				m.Verdict, m.Cleanup = done.Verdict, done.Cleanup
				if done.Status != domain.CampaignCompleted {
					m.Verdict = domain.Verdict(done.Status)
				}
			}
		}
		if err := r.database.UpdateCampaignSuiteRun(stable, run); err != nil {
			r.logger.Error("suite progress not saved", "suite_run_id", run.ID, "error", err)
		}
	}
	run.Status, run.Verdict, run.EndedAt = "COMPLETED", SuiteVerdict(run.Members), time.Now().UTC()
	if cmp, err := r.compareSuite(stable, run); err == nil {
		run.Comparison, _ = json.Marshal(cmp)
	} else {
		r.logger.Error("suite comparison failed", "suite_run_id", run.ID, "error", err)
	}
	if err := r.database.UpdateCampaignSuiteRun(stable, run); err != nil {
		r.logger.Error("suite result not saved", "suite_run_id", run.ID, "error", err)
	}
}

// waitCampaign waits until campaign id no longer holds the campaign gate;
// false means ctx ended first.
func (r *Runtime) waitCampaign(ctx context.Context, id string) bool {
	for {
		r.activeMu.Lock()
		busy := r.campaignActive.Load() && r.campaignID == id
		r.activeMu.Unlock()
		if !busy {
			return true
		}
		select {
		case <-ctx.Done():
			return false
		case <-time.After(r.suitePoll):
		}
	}
}

// SuiteVerdict is PASS only if every required member ended PASS; any other
// outcome of a required member, including never started, is FAIL.
func SuiteVerdict(members []domain.FrozenSuiteMember) domain.Verdict {
	for _, m := range members {
		if m.Required && m.Verdict != domain.VerdictPass {
			return domain.VerdictFail
		}
	}
	return domain.VerdictPass
}

func suiteSignature(run domain.CampaignSuiteRun) string {
	b, _ := json.Marshal(func() (out [][2]any) {
		for _, m := range run.Members {
			out = append(out, [2]any{m.ScenarioVersionHash, m.Required})
		}
		return out
	}())
	return run.TargetID + string(b)
}

// compareSuite compares run with the newest earlier passing suite run of the
// same frozen membership versions and target, member by member.
func (r *Runtime) compareSuite(ctx context.Context, run domain.CampaignSuiteRun) (SuiteComparison, error) {
	all, err := r.database.CampaignSuiteRuns(ctx, "")
	if err != nil {
		return SuiteComparison{}, err
	}
	sig := suiteSignature(run)
	var prev *domain.CampaignSuiteRun
	for i := range all { // newest first
		p := &all[i]
		if p.ID != run.ID && p.Status == "COMPLETED" && p.Verdict == domain.VerdictPass && p.StartedAt.Before(run.StartedAt) && suiteSignature(*p) == sig {
			prev = p
			break
		}
	}
	if prev == nil {
		return SuiteComparison{NoBaseline: true}, nil
	}
	cmp := SuiteComparison{PreviousSuiteRunID: prev.ID}
	for i, m := range run.Members {
		pm := prev.Members[i]
		mc := SuiteMemberComparison{Scenario: m.Scenario, CampaignID: m.CampaignID, PreviousCampaignID: pm.CampaignID, Verdict: m.Verdict, PreviousVerdict: pm.Verdict}
		if m.CampaignID != "" && pm.CampaignID != "" {
			cur, err1 := r.database.GetCampaign(ctx, m.CampaignID)
			old, err2 := r.database.GetCampaign(ctx, pm.CampaignID)
			if a, b := baselineRun(cur), baselineRun(old); err1 == nil && err2 == nil && a.HasCard && b.HasCard {
				mc.Deltas, mc.Regression = score.CompareScenario(a.Card, b.Card)
			}
		}
		mc.Regression = mc.Regression || pm.Verdict == domain.VerdictPass && m.Verdict != domain.VerdictPass
		cmp.Regression = cmp.Regression || mc.Regression
		cmp.Members = append(cmp.Members, mc)
	}
	return cmp, nil
}
