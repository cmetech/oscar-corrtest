package historyqual

import (
	"testing"
	"time"
)

func TestDatabaseCounterDeltasArePresenceAndResetAware(t *testing.T) {
	u := func(n uint64) *uint64 { return &n }
	a := DatabaseInfo{Host: "h", ServerID: "id", Uptime: 100, ServerTime: time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC), Counters: DatabaseCounters{Deadlocks: u(3), RowLockWaits: u(10), RowLockTimeMS: u(20)}}
	b := a
	b.Uptime = 110
	b.ServerTime = b.ServerTime.Add(10 * time.Second)
	b.Counters = DatabaseCounters{Deadlocks: u(4), RowLockWaits: u(12), RowLockTimeMS: u(40)}
	got := MeasureDatabase(a, []DatabaseInfo{b})
	if got.Status != "AVAILABLE" || *got.Deadlocks != 1 || *got.RowLockWaits != 2 || *got.RowLockTimeMS != 20 {
		t.Fatal(got)
	}
	b.Counters.Deadlocks = nil
	if got := MeasureDatabase(a, []DatabaseInfo{b}); got.Status != "PARTIAL" || got.Deadlocks != nil || got.RowLockWaits == nil || *got.RowLockWaits != 2 {
		t.Fatal(got)
	}
	b.Counters.Deadlocks = u(2)
	if got := MeasureDatabase(a, []DatabaseInfo{b}); got.Status != "RESET" {
		t.Fatal(got)
	}
}
