package sqlite

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/cmetech/oscar-corrtest/internal/domain"
)

// SaveCampaignScenarioVersion stores source as the next version of name. The
// same bytes under the same name return the existing version with created=false.
func (d *Database) SaveCampaignScenarioVersion(ctx context.Context, name string, source []byte, documents json.RawMessage, at time.Time) (v domain.CampaignScenarioVersion, created bool, err error) {
	if name == "" || len(source) == 0 || !json.Valid(documents) || at.IsZero() {
		return v, false, fmt.Errorf("campaign scenario version is incomplete")
	}
	sum := sha256.Sum256(source)
	digest := hex.EncodeToString(sum[:])
	err = d.campaignTx(ctx, func(tx *sql.Tx) error {
		var n int
		switch e := tx.QueryRowContext(ctx, `SELECT version FROM campaign_scenario_versions WHERE name=? AND sha256=?`, name, digest).Scan(&n); {
		case e == nil:
			return nil
		case !errors.Is(e, sql.ErrNoRows):
			return e
		}
		if e := tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(version), 0) + 1 FROM campaign_scenario_versions WHERE name=?`, name).Scan(&n); e != nil {
			return e
		}
		created = true
		_, e := tx.ExecContext(ctx, `INSERT INTO campaign_scenario_versions(name, version, sha256, source, documents_json, created_at) VALUES(?, ?, ?, ?, ?, ?)`,
			name, n, digest, source, string(documents), formatTime(at))
		return e
	})
	if err != nil {
		return v, false, fmt.Errorf("save campaign scenario version: %w", err)
	}
	v, err = d.GetCampaignScenarioVersion(ctx, name, 0)
	if err == nil && v.SHA256 != digest { // an identical earlier version, not the latest
		v, err = d.campaignScenarioVersion(ctx, `WHERE name=? AND sha256=?`, name, digest)
	}
	return v, created, err
}

// GetCampaignScenarioVersion returns one version of name; version 0 is the latest.
func (d *Database) GetCampaignScenarioVersion(ctx context.Context, name string, version int) (domain.CampaignScenarioVersion, error) {
	if version == 0 {
		return d.campaignScenarioVersion(ctx, `WHERE name=? ORDER BY version DESC LIMIT 1`, name)
	}
	return d.campaignScenarioVersion(ctx, `WHERE name=? AND version=?`, name, version)
}

func (d *Database) campaignScenarioVersion(ctx context.Context, where string, args ...any) (domain.CampaignScenarioVersion, error) {
	var v domain.CampaignScenarioVersion
	var docs, created string
	err := d.db.QueryRowContext(ctx, `SELECT name, version, sha256, source, documents_json, created_at FROM campaign_scenario_versions `+where, args...).
		Scan(&v.Name, &v.Version, &v.SHA256, &v.Source, &docs, &created)
	if errors.Is(err, sql.ErrNoRows) {
		return v, ErrNotFound
	}
	if err != nil {
		return v, err
	}
	v.Documents = json.RawMessage(docs)
	v.CreatedAt, err = time.Parse(time.RFC3339Nano, created)
	return v, err
}
