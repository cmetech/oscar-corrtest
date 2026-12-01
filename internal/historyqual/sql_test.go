package historyqual_test

import (
	"github.com/cmetech/oscar-corrtest/internal/historyqual"
	"strings"
	"testing"
	"time"
)

func TestReceiptCollectorSQLIsBoundedReadonlyAndProjectsOwnedMember(t *testing.T) {
	p, _ := historyqual.Compile("run419", "lab", time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC), 2, 15, 10)
	sql, err := historyqual.ReceiptSQL(p, p.Start.Add(time.Hour), 1000)
	if err != nil {
		t.Fatal(err)
	}
	for _, required := range []string{"START TRANSACTION READ ONLY", "MAX_EXECUTION_TIME(5000)", "ix_AM_AlertHistoryWriteReceipt_created_at", "LIMIT 1001", "oscar_test_run_id", "oscarNativeDeliveries", "source_delivery_id", "ROLLBACK"} {
		if !strings.Contains(sql, required) {
			t.Fatalf("missing %s", required)
		}
	}
	for _, forbidden := range []string{"FOR UPDATE", "FOR SHARE", "DELETE ", "UPDATE ", "SELECT b.body", "SELECT *"} {
		if strings.Contains(sql, forbidden) {
			t.Fatalf("unsafe/unbounded projection %s", forbidden)
		}
	}
	if _, err := historyqual.ReceiptSQL(p, p.Start.Add(24*time.Hour), 1000); err == nil {
		t.Fatal("unbounded observation window")
	}
	p.RunID = "x' OR 1=1"
	if _, err := historyqual.ReceiptSQL(p, p.Start.Add(time.Hour), 1000); err == nil {
		t.Fatal("unvalidated identity interpolated")
	}
}

func TestHistoryCollectorSQLUsesExactGeneratedAlertnamesAndCapability(t *testing.T) {
	p, _ := historyqual.Compile("run419", "lab", time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC), 2, 15, 10)
	sql, err := historyqual.HistorySQL(p, true, 100)
	if err != nil {
		t.Fatal(err)
	}
	for _, required := range []string{"START TRANSACTION READ ONLY", "LIMIT 101", "AM_AlertHistoryDelivery", "clear_distinct_count", "oscar_test_run_id", "CORRTEST_HISTORY_run419_compatible"} {
		if !strings.Contains(sql, required) {
			t.Fatal("missing", required)
		}
	}
	old, err := historyqual.HistorySQL(p, false, 100)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(old, "h.clear_distinct_count") {
		t.Fatal("legacy query requires new column")
	}
}
