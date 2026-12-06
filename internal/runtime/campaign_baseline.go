package runtime

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/cmetech/oscar-corrtest/internal/campaign/score"
	"github.com/cmetech/oscar-corrtest/internal/domain"
	storage "github.com/cmetech/oscar-corrtest/internal/persistence/sqlite"
)

// ErrReleaseLabel is returned for a release label that does not parse.
var ErrReleaseLabel = errors.New("invalid release label")

// ErrBaselineRejected is returned when a pinned baseline fails its level's checks.
var ErrBaselineRejected = errors.New("baseline rejected")

// ValidateReleaseLabel accepts "" (unlabelled) or YY.M.P[-rcN].
func ValidateReleaseLabel(label string) error {
	if label == "" {
		return nil
	}
	if _, err := domain.ParseRelease(label); err != nil {
		return fmt.Errorf("%w: %w", ErrReleaseLabel, err)
	}
	return nil
}

func baselineRun(c domain.Campaign) score.BaselineRun {
	b := score.BaselineRun{ID: c.ID, ReleaseLabel: c.ReleaseLabel, ScenarioVersionHash: c.ScenarioVersionHash, TargetID: c.TargetID,
		Status: c.Status, Cleanup: c.Cleanup, EndedAt: c.EndedAt}
	b.HasCard = len(c.Scorecard) > 0 && json.Unmarshal(c.Scorecard, &b.Card) == nil
	return b
}

// recordBaseline selects and saves a finished run's scenario baseline, or
// "no baseline". A failure is logged: it never fails the run.
func (r *Runtime) recordBaseline(ctx context.Context, id string) {
	if _, err := r.selectBaseline(ctx, id); err != nil {
		r.logger.Error("baseline selection failed", "campaign_id", id, "error", err)
	}
}

func (r *Runtime) selectBaseline(ctx context.Context, id string) (score.BaselineReport, error) {
	c, err := r.database.GetCampaign(ctx, id)
	if err != nil || c.Status != domain.CampaignCompleted {
		return score.BaselineReport{}, err
	}
	run := baselineRun(c)
	rep := score.BaselineReport{Level: score.LevelScenario, NoBaseline: true}
	if run.HasCard && run.ReleaseLabel != "" {
		history, err := r.database.CompletedCampaignsLike(ctx, c.ScenarioVersionHash, c.TargetID)
		if err != nil {
			return rep, err
		}
		runs := make([]score.BaselineRun, 0, len(history))
		for _, h := range history {
			runs = append(runs, baselineRun(h))
		}
		if base, ok := score.SelectScenarioBaseline(run, runs); ok {
			rep = scenarioReport(run, base, false)
		}
	}
	summary := "no baseline"
	if !rep.NoBaseline {
		summary = "scenario baseline " + rep.BaselineID
	}
	return rep, r.saveBaseline(ctx, id, rep, summary)
}

func scenarioReport(run, base score.BaselineRun, pinned bool) score.BaselineReport {
	deltas, regression := score.CompareScenario(run.Card, base.Card)
	return score.BaselineReport{Level: score.LevelScenario, BaselineID: base.ID, Pinned: pinned, Regression: regression, Deltas: deltas}
}

func (r *Runtime) saveBaseline(ctx context.Context, id string, rep score.BaselineReport, summary string) error {
	raw, err := json.Marshal(rep)
	if err != nil {
		return err
	}
	return r.database.SetCampaignBaseline(ctx, id, raw, time.Now().UTC(), summary)
}

// PinScenarioBaseline replaces a run's scenario baseline with baselineID,
// rejecting it with the reason when it fails the scenario-level checks.
func (r *Runtime) PinScenarioBaseline(ctx context.Context, id, baselineID string) (score.BaselineReport, error) {
	c, err := r.campaign(ctx, id)
	if err != nil {
		return score.BaselineReport{}, err
	}
	b, err := r.campaign(ctx, baselineID)
	if err != nil {
		return score.BaselineReport{}, err
	}
	run, base := baselineRun(c), baselineRun(b)
	if c.Status != domain.CampaignCompleted {
		return score.BaselineReport{}, fmt.Errorf("%w: run %s has not finished", ErrBaselineRejected, id)
	}
	if err := score.ScenarioEligible(run, base); err != nil {
		return score.BaselineReport{}, fmt.Errorf("%w: %w", ErrBaselineRejected, err)
	}
	rep := scenarioReport(run, base, true)
	return rep, r.saveBaseline(ctx, id, rep, "scenario baseline pinned to "+baselineID)
}

// PinQualificationBaseline saves a qualification baseline the caller has
// already checked with score.CompareCompatible (the unchanged comparer).
func (r *Runtime) PinQualificationBaseline(ctx context.Context, id string, cmp score.Comparison) (score.BaselineReport, error) {
	if len(cmp.References) != 1 || len(cmp.Items) != 1 || cmp.Items[0].RunID != id {
		return score.BaselineReport{}, fmt.Errorf("%w: a qualification pin compares one baseline with this run", ErrBaselineRejected)
	}
	rep := score.BaselineReport{Level: score.LevelQualification, BaselineID: cmp.References[0].RunID, Pinned: true, Regression: cmp.Items[0].RegressionFailed}
	return rep, r.saveBaseline(ctx, id, rep, "qualification baseline pinned to "+rep.BaselineID)
}

// CorrectReleaseLabel changes a run's release label with an audit event.
// Reports and saved baselines already produced are not changed.
func (r *Runtime) CorrectReleaseLabel(ctx context.Context, id, label, by string) error {
	if label == "" {
		return fmt.Errorf("%w: a correction needs a label", ErrReleaseLabel)
	}
	if err := ValidateReleaseLabel(label); err != nil {
		return err
	}
	err := r.database.SetCampaignReleaseLabel(ctx, id, label, by, time.Now().UTC())
	if errors.Is(err, storage.ErrNotFound) {
		return ErrCampaignNotFound
	}
	return err
}

func (r *Runtime) campaign(ctx context.Context, id string) (domain.Campaign, error) {
	c, err := r.database.GetCampaign(ctx, id)
	if errors.Is(err, storage.ErrNotFound) {
		return c, ErrCampaignNotFound
	}
	return c, err
}

// SetCampaignFavorite stars or unstars a campaign scenario reference.
func (r *Runtime) SetCampaignFavorite(ctx context.Context, scenario string, starred bool) error {
	if scenario == "" {
		return errors.New("scenario is required")
	}
	return r.database.SetCampaignFavorite(ctx, scenario, starred, time.Now().UTC())
}

// CampaignFavorites lists starred campaign scenario references.
func (r *Runtime) CampaignFavorites(ctx context.Context) ([]string, error) {
	return r.database.CampaignFavorites(ctx)
}
