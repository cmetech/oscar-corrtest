package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/cmetech/oscar-corrtest/internal/domain"
)

// SetCampaignBaseline saves a run's scenario comparison (the baseline run ID
// and deltas, or no baseline) with an audit event.
func (d *Database) SetCampaignBaseline(ctx context.Context, id string, report json.RawMessage, at time.Time, summary string) error {
	if !json.Valid(report) {
		return fmt.Errorf("baseline report is not valid JSON")
	}
	return d.campaignTx(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `UPDATE campaigns SET baseline_json=? WHERE id=?`, string(report), id)
		if err != nil {
			return fmt.Errorf("save campaign baseline: %w", err)
		}
		if n, _ := res.RowsAffected(); n != 1 {
			return ErrNotFound
		}
		return campaignEvent(ctx, tx, id, "campaign.baseline", "info", summary, report, at)
	})
}

// SetCampaignReleaseLabel corrects a run's release label and audits the
// change. Scorecard, report and saved baseline are left as produced.
func (d *Database) SetCampaignReleaseLabel(ctx context.Context, id, label, by string, at time.Time) error {
	return d.campaignTx(ctx, func(tx *sql.Tx) error {
		var prior string
		if err := tx.QueryRowContext(ctx, `SELECT release_label FROM campaigns WHERE id=?`, id).Scan(&prior); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return ErrNotFound
			}
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE campaigns SET release_label=? WHERE id=?`, label, id); err != nil {
			return fmt.Errorf("correct release label: %w", err)
		}
		detail, _ := json.Marshal(map[string]string{"from": prior, "to": label, "by": by})
		return campaignEvent(ctx, tx, id, domain.CampaignReleaseLabelEvent, "info", "release label corrected", detail, at)
	})
}

// SetCampaignFavorite stars or unstars a scenario reference.
func (d *Database) SetCampaignFavorite(ctx context.Context, scenario string, starred bool, at time.Time) error {
	return d.campaignTx(ctx, func(tx *sql.Tx) error {
		var err error
		if starred {
			_, err = tx.ExecContext(ctx, `INSERT OR IGNORE INTO campaign_favorites(scenario, created_at) VALUES(?, ?)`, scenario, formatTime(at))
		} else {
			_, err = tx.ExecContext(ctx, `DELETE FROM campaign_favorites WHERE scenario=?`, scenario)
		}
		return err
	})
}

// CampaignFavorites lists starred scenario references, oldest star first.
func (d *Database) CampaignFavorites(ctx context.Context) ([]string, error) {
	rows, err := d.db.QueryContext(ctx, `SELECT scenario FROM campaign_favorites ORDER BY created_at, scenario`)
	if err != nil {
		return nil, fmt.Errorf("list favorites: %w", err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

// SaveCampaignSuite creates or replaces a suite. Running suite runs keep the
// membership frozen when they started.
func (d *Database) SaveCampaignSuite(ctx context.Context, s domain.CampaignSuite) error {
	members, err := json.Marshal(s.Members)
	if err != nil {
		return err
	}
	return d.campaignTx(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO campaign_suites(name, members_json, updated_at) VALUES(?, ?, ?)
			ON CONFLICT(name) DO UPDATE SET members_json=excluded.members_json, updated_at=excluded.updated_at`, s.Name, string(members), formatTime(s.UpdatedAt))
		return err
	})
}

func (d *Database) CampaignSuites(ctx context.Context) ([]domain.CampaignSuite, error) {
	return d.querySuites(ctx, ` ORDER BY name`)
}

func (d *Database) GetCampaignSuite(ctx context.Context, name string) (domain.CampaignSuite, error) {
	list, err := d.querySuites(ctx, ` WHERE name=?`, name)
	if err != nil {
		return domain.CampaignSuite{}, err
	}
	if len(list) == 0 {
		return domain.CampaignSuite{}, ErrNotFound
	}
	return list[0], nil
}

func (d *Database) querySuites(ctx context.Context, where string, args ...any) ([]domain.CampaignSuite, error) {
	// #nosec G202 -- callers pass compile-time constant clauses; values stay bound parameters.
	rows, err := d.db.QueryContext(ctx, `SELECT name, members_json, updated_at FROM campaign_suites`+where, args...)
	if err != nil {
		return nil, fmt.Errorf("list suites: %w", err)
	}
	defer rows.Close()
	var out []domain.CampaignSuite
	for rows.Next() {
		var s domain.CampaignSuite
		var members, at string
		if err := rows.Scan(&s.Name, &members, &at); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(members), &s.Members); err != nil {
			return nil, err
		}
		if s.UpdatedAt, err = time.Parse(time.RFC3339Nano, at); err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

// CreateCampaignSuiteRun stores a RUNNING suite run with its frozen members.
func (d *Database) CreateCampaignSuiteRun(ctx context.Context, r domain.CampaignSuiteRun) error {
	members, err := json.Marshal(r.Members)
	if err != nil {
		return err
	}
	return d.campaignTx(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO campaign_suite_runs(id, suite, release_label, target_id, status, members_json, started_at) VALUES(?, ?, ?, ?, 'RUNNING', ?, ?)`,
			r.ID, r.Suite, r.ReleaseLabel, r.TargetID, string(members), formatTime(r.StartedAt))
		return err
	})
}

// UpdateCampaignSuiteRun records member outcomes and, once ended, the
// status, verdict and comparison. The frozen member identities never change.
func (d *Database) UpdateCampaignSuiteRun(ctx context.Context, r domain.CampaignSuiteRun) error {
	members, err := json.Marshal(r.Members)
	if err != nil {
		return err
	}
	var ended any
	if !r.EndedAt.IsZero() {
		ended = formatTime(r.EndedAt)
	}
	var verdict any
	if r.Verdict != "" {
		verdict = string(r.Verdict)
	}
	return d.campaignTx(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `UPDATE campaign_suite_runs SET status=?, verdict=?, members_json=?, comparison_json=?, ended_at=? WHERE id=?`,
			r.Status, verdict, string(members), nullableJSON(r.Comparison), ended, r.ID)
		if err != nil {
			return fmt.Errorf("update suite run: %w", err)
		}
		if n, _ := res.RowsAffected(); n != 1 {
			return ErrNotFound
		}
		return nil
	})
}

// InterruptRunningSuiteRuns ends suite runs a restart cut short: the members
// not yet finished count as never started, so the suite verdict is FAIL.
func (d *Database) InterruptRunningSuiteRuns(ctx context.Context, at time.Time) error {
	return d.campaignTx(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `UPDATE campaign_suite_runs SET status='INTERRUPTED', verdict='FAIL', ended_at=? WHERE status='RUNNING'`, formatTime(at))
		return err
	})
}

func (d *Database) GetCampaignSuiteRun(ctx context.Context, id string) (domain.CampaignSuiteRun, error) {
	list, err := d.querySuiteRuns(ctx, ` WHERE id=?`, id)
	if err != nil {
		return domain.CampaignSuiteRun{}, err
	}
	if len(list) == 0 {
		return domain.CampaignSuiteRun{}, ErrNotFound
	}
	return list[0], nil
}

// CampaignSuiteRuns lists a suite's runs, newest first (all suites for "").
func (d *Database) CampaignSuiteRuns(ctx context.Context, suite string) ([]domain.CampaignSuiteRun, error) {
	if suite == "" {
		return d.querySuiteRuns(ctx, ` ORDER BY started_at DESC, id`)
	}
	return d.querySuiteRuns(ctx, ` WHERE suite=? ORDER BY started_at DESC, id`, suite)
}

func (d *Database) querySuiteRuns(ctx context.Context, where string, args ...any) ([]domain.CampaignSuiteRun, error) {
	// #nosec G202 -- callers pass compile-time constant clauses; values stay bound parameters.
	rows, err := d.db.QueryContext(ctx, `SELECT id, suite, release_label, target_id, status, verdict, members_json, comparison_json, started_at, ended_at FROM campaign_suite_runs`+where, args...)
	if err != nil {
		return nil, fmt.Errorf("list suite runs: %w", err)
	}
	defer rows.Close()
	var out []domain.CampaignSuiteRun
	for rows.Next() {
		var r domain.CampaignSuiteRun
		var verdict, comparison, ended sql.NullString
		var members, started string
		if err := rows.Scan(&r.ID, &r.Suite, &r.ReleaseLabel, &r.TargetID, &r.Status, &verdict, &members, &comparison, &started, &ended); err != nil {
			return nil, err
		}
		r.Verdict, r.Comparison = domain.Verdict(verdict.String), rawJSON(comparison)
		if err := json.Unmarshal([]byte(members), &r.Members); err != nil {
			return nil, err
		}
		if r.StartedAt, err = time.Parse(time.RFC3339Nano, started); err != nil {
			return nil, err
		}
		t, err := parseNullableTime(ended)
		if err != nil {
			return nil, err
		}
		if t != nil {
			r.EndedAt = *t
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// CompletedCampaignsLike lists completed campaigns of one scenario version on
// one target, the only runs a scenario baseline can come from.
func (d *Database) CompletedCampaignsLike(ctx context.Context, scenarioVersionHash, targetID string) ([]domain.Campaign, error) {
	return d.queryCampaigns(ctx, ` WHERE status='COMPLETED' AND scenario_version_hash=? AND target_id=? ORDER BY ended_at DESC, id`, scenarioVersionHash, targetID)
}
