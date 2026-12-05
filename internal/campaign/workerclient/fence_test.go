package workerclient_test

import (
	"context"
	"encoding/json"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cmetech/oscar-corrtest/internal/campaign/scenario"
	"github.com/cmetech/oscar-corrtest/internal/campaign/workerapi"
)

// oscarHits counts requests reaching the fake OSCAR ingest endpoint.
var oscarHits atomic.Int64

// TestTransportBootFencingAndTargetRefusal is the transport half of AC-4h,
// AC-4i and AC-4j (OSC-493): through the real worker routes and client, a
// Start for another boot or a fenced lane is refused with its sentinel and no
// request reaches OSCAR; a fence on a running lane returns only once stopped.
func TestTransportBootFencingAndTargetRefusal(t *testing.T) {
	c, oscarURL, _, _ := setup(t)
	ctx := context.Background()
	info, err := c.Info(ctx)
	if err != nil || info.BootID == "" {
		t.Fatalf("info must carry a boot identity: %+v %v", info, err)
	}
	params, _ := json.Marshal(workerapi.BaselineParams{TargetURL: oscarURL, Seed: 1, Duration: time.Hour,
		Baseline: scenario.BaselineSpec{Rate: 5, UniqueRatio: 1, PoolSize: 10, Instances: 2,
			Severity: map[string]float64{"critical": 1}, ResolveAfter: time.Hour}})
	lane := func(id, boot string) workerapi.LaneSpec {
		return workerapi.LaneSpec{ID: id + "-baseline", CampaignID: id, Kind: "baseline", Params: params, ExpectedBootID: boot}
	}
	before := oscarHits.Load()
	for _, boot := range []string{"", "an-earlier-boot"} {
		if _, err := c.Start(ctx, lane("stale", boot)); !errors.Is(err, workerapi.ErrBootMismatch) || !asCode(err, 409, "boot_mismatch") {
			t.Fatalf("Start for boot %q: %v", boot, err)
		}
	}
	res, err := c.Fence(ctx, "fenced-baseline")
	if err != nil || !res.Fenced || res.BootID != info.BootID || res.State != "absent" {
		t.Fatalf("fence of an absent lane: %+v %v", res, err)
	}
	if _, err := c.Start(ctx, lane("fenced", info.BootID)); !errors.Is(err, workerapi.ErrLaneFenced) || !asCode(err, 409, "lane_fenced") {
		t.Fatalf("Start after the fence: %v", err)
	}
	time.Sleep(300 * time.Millisecond)
	if n := oscarHits.Load() - before; n != 0 {
		t.Fatalf("refused Starts reached OSCAR %d times", n)
	}
	if _, err := c.Start(ctx, lane("live", info.BootID)); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 100 && oscarHits.Load() == before; i++ {
		time.Sleep(20 * time.Millisecond)
	}
	if res, err = c.Fence(ctx, "live-baseline"); err != nil || !res.Fenced || res.State != "stopped" {
		t.Fatalf("fence of a running lane: %+v %v", res, err)
	}
	if st, err := c.Status(ctx, "live-baseline"); err != nil || st.State != "stopped" {
		t.Fatalf("status after fence: %+v %v", st, err)
	}
	after := oscarHits.Load()
	time.Sleep(500 * time.Millisecond)
	if n := oscarHits.Load() - after; n != 0 {
		t.Fatalf("lane sent %d requests after the fence acknowledged", n)
	}
}
