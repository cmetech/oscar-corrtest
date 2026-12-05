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

// Reservation kinds: a campaign holds its target alone; correlation runs share
// with each other but never with a campaign.
const (
	ReservationCampaign = "campaign"
	ReservationRun      = "run"
)

// TargetReservation is one held reservation.
type TargetReservation struct {
	TargetID  string    `json:"targetId"`
	OwnerID   string    `json:"ownerId"`
	Kind      string    `json:"kind"`
	CreatedAt time.Time `json:"createdAt"`
}

// pruneReservations drops reservations whose owner has verified cleanup, so
// release needs no hook on every completion path.
const pruneReservations = `DELETE FROM target_reservations WHERE
    (kind='campaign' AND owner_id IN (SELECT id FROM campaigns WHERE status='COMPLETED' AND cleanup_status IN ('CLEAN','NOT_REQUIRED')))
    OR (kind='run' AND (owner_id IN (SELECT id FROM runs WHERE status IN ('COMPLETED','INTERRUPTED') AND cleanup_status IN ('CLEAN','NOT_REQUIRED')) OR owner_id NOT IN (SELECT id FROM runs)))`

// ReserveTarget atomically records a reservation, or returns ErrTargetReserved
// naming the holder.
func (d *Database) ReserveTarget(ctx context.Context, targetID, ownerID, kind string, at time.Time) error {
	return d.campaignTx(ctx, func(tx *sql.Tx) error { return reserveTarget(ctx, tx, targetID, ownerID, kind, at) })
}

// CreateCampaignReserved creates a campaign and its exclusive target
// reservation in one transaction: neither exists without the other.
func (d *Database) CreateCampaignReserved(ctx context.Context, c domain.Campaign, targetID string) error {
	return d.campaignTx(ctx, func(tx *sql.Tx) error {
		if err := reserveTarget(ctx, tx, targetID, c.ID, ReservationCampaign, c.StartedAt); err != nil {
			return err
		}
		return createCampaign(ctx, tx, c)
	})
}

func reserveTarget(ctx context.Context, tx *sql.Tx, targetID, ownerID, kind string, at time.Time) error {
	if kind != ReservationCampaign && kind != ReservationRun {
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
	_, err = tx.ExecContext(ctx, `INSERT OR IGNORE INTO target_reservations(target_id, owner_id, kind, created_at) VALUES(?, ?, ?, ?)`,
		targetID, ownerID, kind, formatTime(at))
	return err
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
		res, err := tx.ExecContext(ctx, `UPDATE campaigns SET cleanup_status='UNKNOWN' WHERE id=? AND status<>'COMPLETED'`, id)
		if err != nil {
			return fmt.Errorf("mark campaign cleanup unknown: %w", err)
		}
		if n, _ := res.RowsAffected(); n != 1 {
			return fmt.Errorf("campaign %s is missing or completed", id)
		}
		return campaignEvent(ctx, tx, id, "campaign.recovery", "error", why, json.RawMessage(`{"cleanup":"`+string(domain.CleanupUnknown)+`"}`), at)
	})
}

// RecordLaneTarget records the target host and worker boot a lane was admitted on.
func (d *Database) RecordLaneTarget(ctx context.Context, laneID, targetHost, bootID string, at time.Time) error {
	if err := d.Ready(); err != nil {
		return fmt.Errorf("database is read-only: %w", err)
	}
	_, err := d.db.ExecContext(ctx, `INSERT INTO campaign_lane_targets(lane_id, target_host, boot_id, recorded_at) VALUES(?, ?, ?, ?)
        ON CONFLICT(lane_id) DO UPDATE SET target_host=excluded.target_host, boot_id=excluded.boot_id, recorded_at=excluded.recorded_at`,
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
