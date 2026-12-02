package historyqual_test

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"github.com/cmetech/oscar-corrtest/internal/historyqual"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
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
	run("USE " + schema + `; CREATE TABLE AM_AlertHistoryWriteReceipt(id BIGINT PRIMARY KEY,delivery_id CHAR(36),native_binding JSON,history_id CHAR(36),state VARCHAR(16),disposition VARCHAR(32),created_at DATETIME(6),admitted_at DATETIME(6),INDEX ix_AM_AlertHistoryWriteReceipt_created_at(created_at,id));
 CREATE TABLE AM_NativeCallbackReceipt(delivery_id CHAR(36) PRIMARY KEY,source_delivery_id CHAR(36),member_index INT,batch_digest CHAR(64),received_at DATETIME(6));
 CREATE TABLE AM_NativeCallbackBatch(digest CHAR(64) PRIMARY KEY,body MEDIUMBLOB);`)
	p, _ := historyqual.Compile("run419", "lab", time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC), 2, 15, 10)
	req := p.Events[0].Request(p)
	delivery := map[string]any{"lifecycle_seq": 1, "episode_ref": historyqual.EpisodeRef{Authority: "a", Episode: "e", Generation: 1, Variant: 1}, "delivery_id": "callback-a", "native_variant": map[string]any{"fingerprint": "fp", "starts_at": req.StartsAt}, "state": "resolved"}
	binding, _ := json.Marshal(map[string]any{"delivery": delivery, "index": 0})
	batch, _ := json.Marshal(map[string]any{"alerts": []any{map[string]any{"labels": req.Labels, "startsAt": req.StartsAt, "status": "resolved"}}, "oscarNativeDeliveries": []any{map[string]any{"index": 0, "delivery": delivery}}})
	run(fmt.Sprintf("USE %s; INSERT INTO AM_NativeCallbackBatch VALUES ('batch-a',X'%s'); INSERT INTO AM_NativeCallbackReceipt VALUES ('callback-a','source-a',0,'batch-a','2026-12-01 12:00:00'); INSERT INTO AM_AlertHistoryWriteReceipt VALUES (1,'source-a',CONVERT(X'%s' USING utf8mb4),NULL,'complete','guarded','2026-12-01 12:00:01','2026-12-01 12:00:01');", schema, hex.EncodeToString(batch), hex.EncodeToString(binding)))
	run("USE " + schema + `; CREATE TABLE AM_AlertHistory(ID CHAR(36) PRIMARY KEY,alertname VARCHAR(255),fingerprint VARCHAR(64),status VARCHAR(16),resolution_source VARCHAR(32),created_at DATETIME(6),first_occurrence DATETIME(6),last_occurrence DATETIME(6),last_received_occurrence DATETIME(6),clear_distinct_count BIGINT,clear_evidence_created_at DATETIME(6)); CREATE TABLE AM_AlertHistoryLabel(AlertHistoryID CHAR(36),Label VARCHAR(255),Value VARCHAR(255),INDEX(AlertHistoryID)); CREATE TABLE AM_AlertHistoryDelivery(AlertHistoryID CHAR(36),am_fingerprint VARCHAR(64),starts_at DATETIME(3));
 INSERT INTO AM_AlertHistory VALUES ('h','CORRTEST_HISTORY_run419_compatible','fp','resolved','self_clear','2026-12-01 12:00:00','2026-12-01 12:00:00','2026-12-01 12:00:00','2026-12-01 12:00:00',1,'2026-12-01 12:00:00');
 INSERT INTO AM_AlertHistoryLabel VALUES ('h','oscar_test_run_id','run419'),('h','oscar_test_event_id','run419-compatible-clear'),('h','sysuptimeinstance','1000'); INSERT INTO AM_AlertHistoryDelivery VALUES ('h','fp','2026-12-01 12:00:00');`)
	run("USE " + schema + `; ALTER TABLE AM_AlertHistoryWriteReceipt ADD request_digest CHAR(64); ALTER TABLE AM_NativeCallbackReceipt ADD state VARCHAR(32), ADD source JSON, ADD manifest JSON, ADD INDEX ix_native_callback_source(source_delivery_id,delivery_id);`)
	for _, capability := range []bool{false, true} {
		query, err := historyqual.HistorySQL(p, capability, 100)
		if err != nil {
			t.Fatal(err)
		}
		output := strings.TrimSpace(run("USE " + schema + "; " + query))
		lines := strings.Split(output, "\n")
		if len(lines) != 3 {
			t.Fatal(output)
		}
		var row struct {
			Kind string              `json:"kind"`
			Row  historyqual.History `json:"row"`
		}
		if err := json.Unmarshal([]byte(lines[1]), &row); err != nil {
			t.Fatal(err)
		}
		if row.Row.ID != "h" || !row.Row.Clear || row.Row.Uptime != "1000" || !row.Row.First.Equal(p.Start) || (capability && row.Row.DistinctCount != 1) {
			t.Fatal(row)
		}
	}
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
	// AC-4/7: product drops intentionally omit native_binding, but retain the
	// atomic source/manifest identity chain. The real client must collect them.
	digest := strings.Repeat("a", 64)
	labels := []map[string]string{}
	for key, value := range req.Labels {
		if key != "alertname" && key != "severity" {
			labels = append(labels, map[string]string{"Label": key, "Value": value})
		}
	}
	labels = append(labels, map[string]string{"Label": "am_fingerprint", "Value": "fp"})
	source, _ := json.Marshal(map[string]any{"type": "HistoryWriteReceipt", "delivery_id": "source-a", "native_delivery_id": "callback-a", "request_digest": digest, "history_id": nil})
	manifest, _ := json.Marshal(map[string]any{"source_history_command": map[string]any{"delivery_id": "source-a", "delivery_digest": digest, "history": map[string]any{"sourceDeliveryId": "callback-a", "startsAt": req.StartsAt, "status": "resolved", "sourceStatus": "resolved", "alertname": req.Labels["alertname"], "labels": labels}}})
	run(fmt.Sprintf("USE %s; UPDATE AM_AlertHistoryWriteReceipt SET native_binding=NULL,request_digest='%s'; UPDATE AM_NativeCallbackReceipt SET state='source_dropped',source=CONVERT(X'%s' USING utf8mb4),manifest=CONVERT(X'%s' USING utf8mb4);", schema, digest, hex.EncodeToString(source), hex.EncodeToString(manifest)))
	for _, disposition := range []string{"guarded", "receipt_echo_guarded", "stale_echo_guarded"} {
		run("USE " + schema + "; UPDATE AM_AlertHistoryWriteReceipt SET disposition='" + disposition + "';")
		output = strings.TrimSpace(run("USE " + schema + "; " + query))
		lines = strings.Split(output, "\n")
		if len(lines) != 2 {
			t.Fatalf("NULL-binding %s receipt disappeared: %s", disposition, output)
		}
		rows, err := historyqual.DecodeReceipts(p, strings.NewReader(output), p.Start.Add(time.Minute), 100)
		if err != nil || len(rows) != 1 || rows[0].Disposition != disposition || rows[0].HistoryID != "" {
			t.Fatal(rows, err)
		}
	}
	// The source index is intentionally nonunique. A neighbor must not silently
	// replace the physical callback proved by source/command/member identities.
	run("USE " + schema + "; INSERT INTO AM_NativeCallbackReceipt SELECT 'neighbor',source_delivery_id,member_index,batch_digest,received_at,state,source,manifest FROM AM_NativeCallbackReceipt WHERE delivery_id='callback-a';")
	output = strings.TrimSpace(run("USE " + schema + "; " + query))
	if _, err := historyqual.DecodeReceipts(p, strings.NewReader(output), p.Start.Add(time.Minute), 100); err == nil {
		t.Fatal("nonunique source neighbor accepted")
	}
	// Fan-in uses the same exact raw-member chain plus the actual command policy.
	fan, _ := historyqual.CompileFanIn("fanin419", "lab", p.Start, 1, 1)
	frequest := fan.Events[0].Request(fan)
	delivery["state"] = "firing"
	fbind, _ := json.Marshal(map[string]any{"delivery": delivery, "index": 0})
	fbatch, _ := json.Marshal(map[string]any{"alerts": []any{map[string]any{"labels": frequest.Labels, "startsAt": frequest.StartsAt, "status": "firing"}}, "oscarNativeDeliveries": []any{map[string]any{"index": 0, "delivery": delivery}}})
	decision := map[string]any{"fingerprint": "oscarfp", "publication_id": "compatibility-baseline", "generation": 0, "serving_mode": "compatibility", "mode": "excluded", "used_fields": []string{"alertname", "correlation_key", "oscar_test_event_id", "oscar_test_harness", "oscar_test_run_id", "resolution_mode"}}
	fmanifest, _ := json.Marshal(map[string]any{"source_history_command": map[string]any{"delivery_id": "source-a", "delivery_digest": digest, "history": map[string]any{"sourceDeliveryId": "callback-a", "fingerprint": "oscarfp", "fingerprint_decision": decision}}})
	run(fmt.Sprintf("USE %s; DELETE FROM AM_NativeCallbackReceipt WHERE delivery_id='neighbor'; UPDATE AM_NativeCallbackReceipt SET state='bound',manifest=CONVERT(X'%s' USING utf8mb4); UPDATE AM_NativeCallbackBatch SET body=X'%s'; UPDATE AM_AlertHistoryWriteReceipt SET native_binding=CONVERT(X'%s' USING utf8mb4),history_id='h',disposition='updated';", schema, hex.EncodeToString(fmanifest), hex.EncodeToString(fbatch), hex.EncodeToString(fbind)))
	fquery, err := historyqual.ReceiptSQL(fan, fan.Start.Add(time.Minute), 100)
	if err != nil {
		t.Fatal(err)
	}
	projected := run("USE " + schema + "; " + fquery)
	facts, err := historyqual.DecodeReceipts(fan, strings.NewReader(projected), fan.Start.Add(time.Minute), 100)
	if err != nil || len(facts) != 1 || facts[0].Proof.FanIn == nil || facts[0].Proof.FanIn.CommandFingerprint != "oscarfp" {
		t.Fatalf("fan-in source policy projection failed: %v %+v", err, facts)
	}
	run("USE " + schema + "; UPDATE AM_NativeCallbackReceipt SET manifest=JSON_SET(manifest,'$.source_history_command.history.fingerprint_decision.used_fields',JSON_ARRAY('severity'));")
	if _, err := historyqual.DecodeReceipts(fan, strings.NewReader(run("USE "+schema+"; "+fquery)), fan.Start.Add(time.Minute), 100); err == nil {
		t.Fatal("real policy including severity accepted")
	}

	// AC-4/7: guarded variants prove the ordinary command, not managed/refire authority.
	guard, _ := historyqual.CompileGuards("guard419", "lab", p.Start)
	grequest := guard.Events[0].Request(guard)
	gbatch, _ := json.Marshal(map[string]any{"alerts": []any{map[string]any{"labels": grequest.Labels, "startsAt": grequest.StartsAt, "status": "firing"}}, "oscarNativeDeliveries": []any{map[string]any{"index": 0, "delivery": delivery}}})
	decision["used_fields"] = []string{"alertname", "correlation_key", "oscar_test_event_id", "oscar_test_harness", "oscar_test_run_id", "resolution_mode", "is_resolution"}
	gmanifest, _ := json.Marshal(map[string]any{"source_history_command": map[string]any{"delivery_id": "source-a", "delivery_digest": digest, "history": map[string]any{"sourceDeliveryId": "callback-a", "fingerprint": "oscarfp", "fingerprint_decision": decision}}})
	run(fmt.Sprintf("USE %s; ALTER TABLE AM_AlertHistoryWriteReceipt ADD managed_execution_id CHAR(36); UPDATE AM_NativeCallbackReceipt SET manifest=CONVERT(X'%s' USING utf8mb4); UPDATE AM_NativeCallbackBatch SET body=X'%s';", schema, hex.EncodeToString(gmanifest), hex.EncodeToString(gbatch)))
	gquery, err := historyqual.ReceiptSQL(guard, guard.Start.Add(time.Minute), 100)
	if err != nil {
		t.Fatal(err)
	}
	facts, err = historyqual.DecodeReceipts(guard, strings.NewReader(run("USE "+schema+"; "+gquery)), guard.Start.Add(time.Minute), 100)
	if err != nil || len(facts) != 1 || facts[0].Proof.GuardOrdinary == nil || !*facts[0].Proof.GuardOrdinary {
		t.Fatalf("ordinary guard projection: %v %+v", err, facts)
	}
	run("USE " + schema + "; UPDATE AM_AlertHistoryWriteReceipt SET managed_execution_id='managed-owner';")
	if _, err := historyqual.DecodeReceipts(guard, strings.NewReader(run("USE "+schema+"; "+gquery)), guard.Start.Add(time.Minute), 100); err == nil {
		t.Fatal("managed receipt presented as ordinary")
	}
	run("USE " + schema + "; ALTER TABLE AM_AlertHistory ADD notifier_id CHAR(36), ADD resolved_at DATETIME(6), ADD occurrence_count BIGINT DEFAULT 1, ADD severity VARCHAR(50) DEFAULT 'info'; UPDATE AM_AlertHistory SET alertname='CORRTEST_HISTORY_guard419_receipt-echo'; UPDATE AM_AlertHistoryLabel SET Value='guard419' WHERE Label='oscar_test_run_id'; INSERT INTO AM_AlertHistoryLabel VALUES('h','severity','info');")
	hquery, err := historyqual.HistorySQL(guard, true, 100)
	if err != nil {
		t.Fatal(err)
	}
	hlines := strings.Split(strings.TrimSpace(run("USE "+schema+"; "+hquery)), "\n")
	var hrow struct {
		Row map[string]any `json:"row"`
	}
	if err := json.Unmarshal([]byte(hlines[1]), &hrow); err != nil {
		t.Fatal(err)
	}
	state, ok := hrow.Row["guardState"].(map[string]any)
	if !ok || state["occurrenceCount"] != float64(1) || state["severity"] != "info" {
		t.Fatalf("guard state absent: %+v", hrow.Row)
	}
	encoded, ok := hrow.Row["identityLabels"].(string)
	if !ok || !strings.Contains(encoded, "severity") || !strings.Contains(encoded, "info") {
		t.Fatalf("full persisted labels absent: %+v", hrow.Row)
	}

}

// Exercise Collector's actual argument vector, including client initialization,
// through the real mysql client. The adapter only selects the disposable server
// and a read-only metadata schema; no fixture database or credentials are needed.
func TestCollectorActualMySQLClientInitialization(t *testing.T) {
	container := os.Getenv("HISTORYQUAL_TEST_MYSQL_CONTAINER")
	if container == "" {
		t.Skip("set HISTORYQUAL_TEST_MYSQL_CONTAINER to an owned disposable MySQL container")
	}
	if !regexp.MustCompile(`^[A-Za-z0-9_.-]+$`).MatchString(container) {
		t.Fatal("invalid disposable container name")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	host, err := exec.CommandContext(ctx, "docker", "exec", container, "mysql", "--batch", "--skip-column-names", "-uroot", "-e", "SELECT @@hostname").Output()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	defaults := filepath.Join(dir, "client.cnf")
	if err := os.WriteFile(defaults, []byte("[client]\n"), 0600); err != nil {
		t.Fatal(err)
	}
	binary := filepath.Join(dir, "mysql-adapter")
	script := "#!/bin/bash\nset -eu\nargs=()\nfor arg in \"$@\"; do\n case \"$arg\" in\n --defaults-file=*) args+=(--defaults-file=/dev/null);;\n --database=oscar) args+=(--database=information_schema);;\n *) args+=(\"$arg\");;\n esac\ndone\nexec docker exec -i " + container + " mysql \"${args[@]}\" -uroot\n"
	if err := os.WriteFile(binary, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	collector, err := historyqual.NewCollector(historyqual.CollectorOptions{DefaultsFile: defaults, ExpectedHost: strings.TrimSpace(string(host)), Binary: binary})
	if err != nil {
		t.Fatal(err)
	}
	info, err := collector.Inspect(ctx)
	if err != nil {
		t.Fatalf("actual mysql client rejected collector invocation: %v", err)
	}
	if info.ClearSchema || info.ServerID == "" {
		t.Fatal(info)
	}
}
