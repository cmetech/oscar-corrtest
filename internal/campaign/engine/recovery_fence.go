package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/cmetech/oscar-corrtest/internal/runtime"
)

// targetBinding is the target a campaign was admitted against (AC-4b).
type targetBinding struct {
	TargetID  string `json:"targetId"`
	IngestURL string `json:"ingestUrl"`
}

// dispatchRecord is persisted before the worker Start is sent (AC-4h).
type dispatchRecord struct {
	LaneID       string `json:"laneId"`
	WorkerBootID string `json:"workerBootId"`
}

// recordedDispatch reports whether a dispatch record exists and the worker
// boot it names. A read error is returned, never read as "no dispatch".
func (r *run) recordedDispatch(ctx context.Context) (boot string, ok bool, err error) {
	ev, ok, err := r.store().FirstCampaignEvent(ctx, r.id, dispatchEvent)
	if err != nil || !ok {
		return "", false, err
	}
	var d dispatchRecord
	if err := json.Unmarshal(ev.Detail, &d); err != nil {
		return "", true, nil // present but unreadable: dispatch may have happened, boot unknown
	}
	return d.WorkerBootID, true, nil
}

// confirmLaneStopped is the only shutdown proof recovery accepts: a recorded
// worker boot and a fence acknowledgement from the worker. The fence returns
// after the lane's goroutine ended (same boot) or from a later boot, whose boot
// check refuses any Start addressed to the recorded one. A legacy record
// without a boot, a worker without the fence route, an error or silence never
// confirm (AC-4a, AC-4i).
func (r *run) confirmLaneStopped(ctx context.Context, boot string) error {
	if boot == "" {
		return errors.New("no worker boot identity was recorded before dispatch (record from before OSC-493)")
	}
	res, err := r.e.d.Worker.Fence(ctx, r.laneID)
	if err != nil {
		return fmt.Errorf("fence %s: %w", r.laneID, err)
	}
	if !res.Fenced || res.BootID == "" || res.LaneID != r.laneID {
		return fmt.Errorf("fence %s was not acknowledged (%+v)", r.laneID, res)
	}
	r.event(ctx, "campaign.recovery", "info", "worker confirmed lane stopped and fenced",
		map[string]any{"fence": res, "dispatchBootId": boot, "workerRestarted": res.BootID != boot})
	return nil
}

// checkBinding refuses teardown when this service is configured for another
// target than the one the campaign recorded (AC-4, AC-4b).
func (r *run) checkBinding(ctx context.Context) error {
	ev, ok, err := r.store().FirstCampaignEvent(ctx, r.id, bindingEvent)
	if err != nil {
		return err
	}
	if !ok {
		return r.checkStoredTarget(ctx)
	}
	var b targetBinding
	if err := json.Unmarshal(ev.Detail, &b); err != nil {
		return fmt.Errorf("read target binding: %w", err)
	}
	if b.TargetID != r.e.d.TargetID || b.IngestURL != r.e.d.IngestURL {
		return fmt.Errorf("campaign was started against target %q (%s); this service is configured for %q (%s)", b.TargetID, b.IngestURL, r.e.d.TargetID, r.e.d.IngestURL)
	}
	return nil
}

// checkStoredTarget refuses a campaign admitted on another target (AC-1),
// for a campaign that never reached its binding record. A campaign recorded
// before OSC-494 stores none: the configured target is the only one known.
func (r *run) checkStoredTarget(ctx context.Context) error {
	c, err := r.store().GetCampaign(ctx, r.id)
	if err != nil {
		return err
	}
	if c.TargetID != "" && c.TargetID != r.e.d.TargetID {
		return fmt.Errorf("campaign was admitted on target %q; this service is configured for %q", c.TargetID, r.e.d.TargetID)
	}
	return nil
}

// unconfirmed keeps the campaign unfinished with cleanup UNKNOWN, so its
// reservation stays held and the runtime retries recovery.
func (r *run) unconfirmed(ctx context.Context, why string) error {
	if err := r.store().MarkCampaignCleanupUnknown(ctx, r.id, r.now(), why); err != nil {
		return errors.Join(fmt.Errorf("%w: %s", runtime.ErrRecoveryUnconfirmed, why), err)
	}
	return fmt.Errorf("%w: %s", runtime.ErrRecoveryUnconfirmed, why)
}
