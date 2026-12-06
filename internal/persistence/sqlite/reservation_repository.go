package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/cmetech/oscar-corrtest/internal/domain"
)

// ErrTargetReserved is returned when a reservation conflicts with a held one.
var ErrTargetReserved = errors.New("target is reserved")

// Reservation kinds: a campaign holds its target alone; correlation runs and
// step-only campaigns (shared, OSC-494) share with each other but never with
// an exclusive campaign.
const (
	ReservationCampaign = "campaign"
	ReservationRun      = "run"
	ReservationShared   = "shared"
)

// TargetReservation is one held reservation.
type TargetReservation struct {
	TargetID  string    `json:"targetId"`
	OwnerID   string    `json:"ownerId"`
	Kind      string    `json:"kind"`
	CreatedAt time.Time `json:"createdAt"`
}

// pruneReservations drops reservations whose owner has verified cleanup.
// Completion and cleanup paths run it eagerly; admission runs it again.
// Correlated EXISTS probes the owner's primary key: the ledger holds
// millions of runs, and an IN subquery would scan them on every reservation.
const pruneReservations = `DELETE FROM target_reservations WHERE
    (kind IN ('campaign','shared') AND EXISTS (SELECT 1 FROM campaigns c WHERE c.id=target_reservations.owner_id AND c.status='COMPLETED' AND c.cleanup_status IN ('CLEAN','NOT_REQUIRED')))
    OR (kind='run' AND (EXISTS (SELECT 1 FROM runs r WHERE r.id=target_reservations.owner_id AND r.status IN ('COMPLETED','INTERRUPTED') AND r.cleanup_status IN ('CLEAN','NOT_REQUIRED'))
        OR NOT EXISTS (SELECT 1 FROM runs r WHERE r.id=target_reservations.owner_id)))`

// releaseVerified runs pruneReservations inside a completion or cleanup
// transaction, so a verified-clean owner frees its target at once rather than
// at the next admission (OSC-507).
func releaseVerified(ctx context.Context, tx *sql.Tx) error {
	if _, err := tx.ExecContext(ctx, pruneReservations); err != nil {
		return fmt.Errorf("release reservations: %w", err)
	}
	return nil
}

// ReserveTarget atomically records a reservation, or returns ErrTargetReserved
// naming the holder.
func (d *Database) ReserveTarget(ctx context.Context, targetID, ownerID, kind string, at time.Time) error {
	return d.campaignTx(ctx, func(tx *sql.Tx) error { return reserveTarget(ctx, tx, targetID, ownerID, kind, at) })
}

// CreateRunReserved creates a queued correlation run and its shared target
// reservation in one transaction: neither exists without the other.
func (d *Database) CreateRunReserved(ctx context.Context, run domain.Run) error {
	if err := run.Validate(); err != nil {
		return err
	}
	return d.campaignTx(ctx, func(tx *sql.Tx) error {
		if err := reserveTarget(ctx, tx, run.TargetID, run.ID, ReservationRun, run.CreatedAt); err != nil {
			return err
		}
		return insertRun(ctx, tx, run)
	})
}

// AbandonQueuedRun ends a run that failed before any target activity: it
// becomes INTERRUPTED with cleanup NOT_REQUIRED and its reservation is freed.
func (d *Database) AbandonQueuedRun(ctx context.Context, id string, at time.Time, why string) error {
	return d.campaignTx(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `UPDATE runs SET status='INTERRUPTED', cleanup_status='NOT_REQUIRED', terminal_error=?, updated_at=? WHERE id=? AND status='QUEUED'`,
			why, formatTime(at), id)
		if err != nil {
			return fmt.Errorf("abandon queued run: %w", err)
		}
		if n, _ := res.RowsAffected(); n != 1 {
			return fmt.Errorf("run %s is missing or no longer queued", id)
		}
		if _, err := appendEvent(ctx, tx, domain.RunEvent{
			RunID: id, Type: "run.interrupted", Level: "error", OccurredAt: at, Summary: "Run abandoned before target activity: " + why, DetailJSON: `{"previousStatus":"QUEUED"}`,
		}); err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `DELETE FROM target_reservations WHERE owner_id=? AND kind='run'`, id)
		return err
	})
}

// CreateCampaignReserved creates a campaign and its exclusive target
// reservation in one transaction: neither exists without the other.
func (d *Database) CreateCampaignReserved(ctx context.Context, c domain.Campaign, targetID string) error {
	return d.createCampaignReserved(ctx, c, targetID, ReservationCampaign)
}

// CreateCampaignReservedShared creates a step-only campaign whose declared
// effects are all owned, with a reservation it shares with other shared
// holders (OSC-494). The caller classifies effects before calling.
func (d *Database) CreateCampaignReservedShared(ctx context.Context, c domain.Campaign, targetID string) error {
	return d.createCampaignReserved(ctx, c, targetID, ReservationShared)
}

func (d *Database) createCampaignReserved(ctx context.Context, c domain.Campaign, targetID, kind string) error {
	c.TargetID = targetID // AC-1: the campaign stores the target its reservation holds
	return d.campaignTx(ctx, func(tx *sql.Tx) error {
		if err := reserveTarget(ctx, tx, targetID, c.ID, kind, c.StartedAt); err != nil {
			return err
		}
		return createCampaign(ctx, tx, c)
	})
}

func reserveTarget(ctx context.Context, tx *sql.Tx, targetID, ownerID, kind string, at time.Time) error {
	if kind != ReservationCampaign && kind != ReservationRun && kind != ReservationShared {
		return fmt.Errorf("unknown reservation kind %q", kind)
	}
	if _, err := tx.ExecContext(ctx, pruneReservations); err != nil {
		return fmt.Errorf("prune reservations: %w", err)
	}
	held, err := reservations(ctx, tx, targetID)
	if err != nil {
		return err
	}
	for _, h := range held {
		if h.OwnerID != ownerID && (kind == ReservationCampaign || h.Kind == ReservationCampaign) {
			return fmt.Errorf("%w by %s %s until its cleanup is verified", ErrTargetReserved, h.Kind, h.OwnerID)
		}
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO target_reservations(target_id, owner_id, kind, created_at) VALUES(?, ?, ?, ?) ON CONFLICT(target_id, owner_id) DO NOTHING`,
		targetID, ownerID, kind, formatTime(at))
	return err
}

// TargetReservations returns the reservations still held on targetID (every
// target when empty), after pruning released ones.
func (d *Database) TargetReservations(ctx context.Context, targetID string) ([]TargetReservation, error) {
	var out []TargetReservation
	err := d.campaignTx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, pruneReservations); err != nil {
			return fmt.Errorf("prune reservations: %w", err)
		}
		var err error
		out, err = reservations(ctx, tx, targetID)
		return err
	})
	return out, err
}

func reservations(ctx context.Context, tx *sql.Tx, targetID string) ([]TargetReservation, error) {
	q, args := `SELECT target_id, owner_id, kind, created_at FROM target_reservations`, []any{}
	if targetID != "" {
		q, args = q+` WHERE target_id=?`, append(args, targetID)
	}
	rows, err := tx.QueryContext(ctx, q+` ORDER BY created_at, owner_id`, args...)
	if err != nil {
		return nil, fmt.Errorf("list reservations: %w", err)
	}
	defer rows.Close()
	var out []TargetReservation
	for rows.Next() {
		var r TargetReservation
		var at string
		if err := rows.Scan(&r.TargetID, &r.OwnerID, &r.Kind, &at); err != nil {
			return nil, err
		}
		r.CreatedAt, _ = time.Parse(time.RFC3339Nano, at)
		out = append(out, r)
	}
	return out, rows.Err()
}

// MarkCampaignCleanupUnknown records cleanup UNKNOWN on a campaign that has
// not completed (recovery could not prove its worker lane stopped).
func (d *Database) MarkCampaignCleanupUnknown(ctx context.Context, id string, at time.Time, why string) error {
	return d.campaignTx(ctx, func(tx *sql.Tx) error {
		var status string
		var cleanup sql.NullString
		err := tx.QueryRowContext(ctx, `SELECT status, cleanup_status FROM campaigns WHERE id=?`, id).Scan(&status, &cleanup)
		if errors.Is(err, sql.ErrNoRows) || status == string(domain.CampaignCompleted) {
			return fmt.Errorf("campaign %s is missing or completed", id)
		}
		if err != nil {
			return fmt.Errorf("read campaign cleanup: %w", err)
		}
		if cleanup.String == string(domain.CleanupUnknown) {
			return nil // already recorded; a retry loop must not add a row a minute
		}
		if _, err := tx.ExecContext(ctx, `UPDATE campaigns SET cleanup_status='UNKNOWN' WHERE id=?`, id); err != nil {
			return fmt.Errorf("mark campaign cleanup unknown: %w", err)
		}
		return campaignEvent(ctx, tx, id, "campaign.recovery", "error", why, json.RawMessage(`{"cleanup":"`+string(domain.CleanupUnknown)+`"}`), at)
	})
}

// RecordLaneTarget records the target host and worker boot a lane was admitted on.
func (d *Database) RecordLaneTarget(ctx context.Context, laneID, targetHost, bootID string, at time.Time) error {
	if err := d.Ready(); err != nil {
		return fmt.Errorf("database is read-only: %w", err)
	}
	_, err := d.db.ExecContext(ctx, `INSERT INTO campaign_lane_targets(lane_id, target_host, boot_id, recorded_at) VALUES(?, ?, ?, ?)`,
		laneID, strings.ToLower(targetHost), bootID, formatTime(at))
	if err != nil {
		return fmt.Errorf("record lane target: %w", err)
	}
	return nil
}

// LaneTarget returns the target host a lane was admitted on; ok is false for a
// lane recorded before OSC-493.
func (d *Database) LaneTarget(ctx context.Context, laneID string) (host string, ok bool, err error) {
	err = d.db.QueryRowContext(ctx, `SELECT target_host FROM campaign_lane_targets WHERE lane_id=?`, laneID).Scan(&host)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, fmt.Errorf("lane target: %w", err)
	}
	return host, true, nil
}
