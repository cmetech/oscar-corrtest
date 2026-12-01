package historyqual_test

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"github.com/cmetech/oscar-corrtest/internal/historyqual"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

// The opt-in integration seam owns only a newly generated schema in an explicitly
// supplied disposable local MySQL container; production collector access is read-only.
func TestReceiptSQLMySQLActualProjection(t *testing.T) {
	container := os.Getenv("HISTORYQUAL_TEST_MYSQL_CONTAINER")
	if container == "" {
		t.Skip("set HISTORYQUAL_TEST_MYSQL_CONTAINER to an owned disposable MySQL container")
	}
	schema := fmt.Sprintf("osc419_test_%d", time.Now().UnixNano())
	run := func(sql string) string {
		t.Helper()
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, "docker", "exec", "-i", container, "mysql", "--batch", "--raw", "--skip-column-names", "-uroot")
		cmd.Stdin = strings.NewReader(sql)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("fixture SQL failed: %v: %s", err, out)
		}
		return string(out)
	}
	run("CREATE DATABASE " + schema + ";")
	defer run("DROP DATABASE " + schema + ";")
	run("USE " + schema + `; CREATE TABLE AM_AlertHistoryWriteReceipt(id BIGINT PRIMARY KEY,delivery_id CHAR(36),native_binding JSON,history_id CHAR(36),state VARCHAR(16),disposition VARCHAR(32),created_at DATETIME(6),INDEX ix_AM_AlertHistoryWriteReceipt_created_at(created_at,id));
 CREATE TABLE AM_NativeCallbackReceipt(delivery_id CHAR(36) PRIMARY KEY,source_delivery_id CHAR(36),member_index INT,batch_digest CHAR(64));
 CREATE TABLE AM_NativeCallbackBatch(digest CHAR(64) PRIMARY KEY,body MEDIUMBLOB);`)
	p, _ := historyqual.Compile("run419", "lab", time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC), 2, 15, 10)
	req := p.Events[0].Request(p)
	delivery := map[string]any{"delivery_id": "callback-a", "native_variant": map[string]any{"fingerprint": "fp", "starts_at": req.StartsAt}, "state": "resolved"}
	binding, _ := json.Marshal(map[string]any{"delivery": delivery, "index": 0})
	batch, _ := json.Marshal(map[string]any{"alerts": []any{map[string]any{"labels": req.Labels, "startsAt": req.StartsAt}}, "oscarNativeDeliveries": []any{map[string]any{"index": 0, "delivery": delivery}}})
	run(fmt.Sprintf("USE %s; INSERT INTO AM_NativeCallbackBatch VALUES ('batch-a',X'%s'); INSERT INTO AM_NativeCallbackReceipt VALUES ('callback-a','source-a',0,'batch-a'); INSERT INTO AM_AlertHistoryWriteReceipt VALUES (1,'source-a',CONVERT(X'%s' USING utf8mb4),NULL,'complete','guarded','2026-12-01 12:00:01');", schema, hex.EncodeToString(batch), hex.EncodeToString(binding)))
	query, err := historyqual.ReceiptSQL(p, p.Start.Add(time.Minute), 100)
	if err != nil {
		t.Fatal(err)
	}
	output := strings.TrimSpace(run("USE " + schema + "; " + query))
	lines := strings.Split(output, "\n")
	if len(lines) != 2 {
		t.Fatalf("expected window+owned row, got %s", output)
	}
	var envelope struct {
		Kind string                 `json:"kind"`
		Row  historyqual.ReceiptRow `json:"row"`
	}
	if err := json.Unmarshal([]byte(lines[1]), &envelope); err != nil {
		t.Fatal(err)
	}
	got, owned, err := historyqual.AttributeReceipt(p, envelope.Row, p.Start.Add(time.Second))
	if err != nil || !owned || got.HistoryID != "" || got.Disposition != "guarded" {
		t.Fatal(got, owned, err)
	}
}
