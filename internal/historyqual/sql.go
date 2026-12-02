package historyqual

import (
	"fmt"
	"strings"
	"time"
)

// ReceiptSQL rereads the bounded window, including still-pending receipts. It
// deliberately does not advance an ID cursor past a transaction completing late.
func ReceiptSQL(p Plan, until time.Time, limit int) (string, error) {
	if p.Validate() != nil || limit < 1 || limit > 50000 || until.Before(p.Start) || until.After(p.Start.Add(7*time.Hour)) {
		return "", fmt.Errorf("invalid receipt collection bounds")
	}
	// Identity was restricted to alphanumeric/underscore/hyphen by Validate;
	// timestamps and limits are generated here, never arbitrary SQL input.
	extraWindow := ""
	if p.Format == GuardFormat {
		extraWindow = ",managed_execution_id"
	}
	window := fmt.Sprintf("SELECT id,delivery_id,request_digest,native_binding,history_id,state,disposition,created_at,admitted_at%s FROM AM_AlertHistoryWriteReceipt FORCE INDEX (ix_AM_AlertHistoryWriteReceipt_created_at) WHERE created_at >= '%s' AND created_at <= '%s' ORDER BY created_at,id LIMIT %d", extraWindow, p.Start.Add(-time.Minute).UTC().Format("2006-01-02 15:04:05.000000"), until.UTC().Format("2006-01-02 15:04:05.000000"), limit+1)
	fields := []string{"'receivedAt',DATE_FORMAT(c.received_at,'%Y-%m-%dT%H:%i:%s.%fZ')", "'createdAt',DATE_FORMAT(r.created_at,'%Y-%m-%dT%H:%i:%s.%fZ')", "'admittedAt',DATE_FORMAT(r.admitted_at,'%Y-%m-%dT%H:%i:%s.%fZ')", "'receiptId',CAST(r.id AS CHAR)", "'deliveryId',r.delivery_id", "'callbackId',c.delivery_id", "'callbackSourceId',c.source_delivery_id", "'index',c.member_index", "'receiptState',r.state", "'disposition',r.disposition", "'historyId',COALESCE(r.history_id,'')"}
	binding := func(path string) string { return "JSON_EXTRACT(r.native_binding,'$." + path + "')" }
	member := func(path string) string {
		return "JSON_EXTRACT(CONVERT(b.body USING utf8mb4),CONCAT('$.oscarNativeDeliveries[',c.member_index,']." + path + "'))"
	}
	alert := func(path string) string {
		return "JSON_EXTRACT(CONVERT(b.body USING utf8mb4),CONCAT('$.alerts[',c.member_index,']." + path + "'))"
	}
	for _, f := range []struct{ name, path string }{{"lifecycleSeq", "delivery.lifecycle_seq"}, {"episodeRef", "delivery.episode_ref"}, {"bindingCallbackId", "delivery.delivery_id"}, {"bindingIndex", "index"}, {"nativeFingerprint", "delivery.native_variant.fingerprint"}, {"nativeStart", "delivery.native_variant.starts_at"}, {"nativeState", "delivery.state"}} {
		fields = append(fields, "'"+f.name+"',"+binding(f.path))
	}
	for _, f := range []struct{ name, path string }{{"memberSeq", "delivery.lifecycle_seq"}, {"memberRef", "delivery.episode_ref"}, {"memberCallbackId", "delivery.delivery_id"}, {"memberIndex", "index"}, {"memberFingerprint", "delivery.native_variant.fingerprint"}, {"memberStart", "delivery.native_variant.starts_at"}, {"memberState", "delivery.state"}} {
		fields = append(fields, "'"+f.name+"',"+member(f.path))
	}
	fields = append(fields, "'labels',"+alert("labels"), "'alertStart',"+alert("startsAt"))
	source := func(path string) string { return "JSON_EXTRACT(c.source,'$." + path + "')" }
	command := func(path string) string { return "JSON_EXTRACT(c.manifest,'$.source_history_command." + path + "')" }
	if p.Format == FanInFormat || p.Format == GuardFormat {
		fields = append(fields, "'fanIn',JSON_OBJECT('commandDeliveryId',"+command("delivery_id")+",'commandCallbackId',"+command("history.sourceDeliveryId")+",'receiptDigest',r.request_digest,'commandDigest',"+command("delivery_digest")+",'commandFingerprint',"+command("history.fingerprint")+",'decision',"+command("history.fingerprint_decision")+")")
	}
	if p.Format == GuardFormat {
		absent := func(expr string) string { return "(" + expr + " IS NULL OR JSON_TYPE(" + expr + ")='NULL')" }
		ordinary := "JSON_TYPE(JSON_EXTRACT(c.manifest,'$.source_history_command'))='OBJECT' AND r.managed_execution_id IS NULL"
		for _, path := range []string{"managed", "managed_resolution", "intent"} {
			ordinary += " AND " + absent(command(path))
		}
		ordinary += " AND " + absent(member("delivery.operation_id"))
		fields = append(fields, "'guardOrdinary',IF("+ordinary+",CAST('true' AS JSON),CAST('false' AS JSON))")
	}
	dropFields := []string{"'callbackState',c.state", "'receiptDigest',r.request_digest", "'sourceHistoryNull',IF(JSON_TYPE(" + source("history_id") + ")='NULL',CAST('true' AS JSON),CAST('false' AS JSON))"}
	for _, f := range []struct{ name, path string }{{"sourceType", "type"}, {"sourceDeliveryId", "delivery_id"}, {"sourceCallbackId", "native_delivery_id"}, {"sourceDigest", "request_digest"}} {
		dropFields = append(dropFields, "'"+f.name+"',"+source(f.path))
	}
	for _, f := range []struct{ name, path string }{{"commandDeliveryId", "delivery_id"}, {"commandDigest", "delivery_digest"}, {"commandCallbackId", "history.sourceDeliveryId"}, {"commandStart", "history.startsAt"}, {"commandStatus", "history.status"}, {"commandSourceStatus", "history.sourceStatus"}, {"commandAlertName", "history.alertname"}, {"commandLabels", "history.labels"}} {
		dropFields = append(dropFields, "'"+f.name+"',"+command(f.path))
	}
	dropped := append(append([]string{}, fields...), "'alertState',"+alert("status"), "'droppedSource',JSON_OBJECT("+strings.Join(dropFields, ",")+")")
	project := func(columns []string) string {
		return "SELECT r.id AS receipt_id,JSON_OBJECT('kind','receipt','row',JSON_OBJECT(" + strings.Join(columns, ",") + ")) AS payload FROM (" + window + ") r "
	}
	owned := "JSON_UNQUOTE(" + alert("labels.oscar_test_run_id") + ")='" + p.RunID + "'"
	bound := project(fields) + "JOIN AM_NativeCallbackReceipt c ON c.delivery_id=JSON_UNQUOTE(" + binding("delivery.delivery_id") + ") JOIN AM_NativeCallbackBatch b ON b.digest=c.batch_digest WHERE r.native_binding IS NOT NULL AND " + owned
	unbound := project(dropped) + "JOIN AM_NativeCallbackReceipt c ON c.source_delivery_id=r.delivery_id JOIN AM_NativeCallbackBatch b ON b.digest=c.batch_digest WHERE r.native_binding IS NULL AND r.history_id IS NULL AND r.state='complete' AND r.disposition IN ('guarded','receipt_echo_guarded','stale_echo_guarded') AND " + owned
	return "SET SESSION time_zone='+00:00';\nSTART TRANSACTION READ ONLY;\n" +
		"SELECT /*+ MAX_EXECUTION_TIME(5000) */ JSON_OBJECT('kind','window','rows',COUNT(*)) FROM (" + window + ") bounded;\n" +
		fmt.Sprintf("SELECT /*+ MAX_EXECUTION_TIME(5000) */ payload FROM (%s UNION ALL %s) attributed ORDER BY receipt_id LIMIT %d;\nROLLBACK;\n", bound, unbound, limit+1), nil
}

// HistorySQL discovers only exact generated alert names carrying this run label.
// The old schema path remains useful for measuring baseline row growth.
func HistorySQL(p Plan, clearSchema bool, limit int) (string, error) {
	if p.Validate() != nil || limit < 1 || limit > 5000 {
		return "", fmt.Errorf("invalid History collection bounds")
	}
	names := []string{}
	seen := map[string]bool{}
	for _, e := range p.Events {
		name := e.Request(p).Labels["alertname"]
		if !seen[name] {
			names = append(names, "'"+name+"'")
			seen[name] = true
		}
	}
	owned := fmt.Sprintf("SELECT h.ID FROM AM_AlertHistory h WHERE h.alertname IN (%s) AND h.created_at >= '%s' AND h.created_at <= '%s' AND EXISTS (SELECT 1 FROM AM_AlertHistoryLabel owned WHERE owned.AlertHistoryID=h.ID AND owned.Label='oscar_test_run_id' AND owned.Value='%s') ORDER BY h.ID LIMIT %d", strings.Join(names, ","), p.Start.Add(-time.Minute).Format("2006-01-02 15:04:05"), p.Start.Add(7*time.Hour).Format("2006-01-02 15:04:05"), p.RunID, limit+1)
	label := func(name string) string {
		return "(SELECT l.Value FROM AM_AlertHistoryLabel l WHERE l.AlertHistoryID=h.ID AND BINARY l.Label='" + name + "')"
	}
	stamp := func(expr string) string { return "DATE_FORMAT(" + expr + ",'%Y-%m-%dT%H:%i:%s.%fZ')" }
	evidenceClock := "NULL"
	count := "0"
	if clearSchema {
		count = "h.clear_distinct_count"
		evidenceClock = stamp("h.clear_evidence_created_at")
	}
	identityFields := ""
	if p.Format == GuardFormat {
		identityFields = ",'guardState',JSON_OBJECT('resolvedAt'," + stamp("h.resolved_at") + ",'occurrenceCount',h.occurrence_count,'severity',h.severity),'notifierId',COALESCE(h.notifier_id,''),'identityLabels',CAST((SELECT IF(COUNT(*)>128,NULL,JSON_ARRAYAGG(JSON_ARRAY(all_labels.Label,all_labels.Value))) FROM AM_AlertHistoryLabel all_labels WHERE all_labels.AlertHistoryID=h.ID) AS CHAR)"
	}
	return "SET SESSION time_zone='+00:00';\nSTART TRANSACTION READ ONLY;\n" +
		"SELECT /*+ MAX_EXECUTION_TIME(5000) */ JSON_OBJECT('kind','historyWindow','rows',COUNT(*)) FROM (" + owned + ") ids;\n" +
		"SELECT /*+ MAX_EXECUTION_TIME(5000) */ JSON_OBJECT('kind','history','row',JSON_OBJECT('id',h.ID,'source'," + label("oscar_test_event_id") + ",'fingerprint',h.fingerprint,'status',h.status,'resolutionSource',COALESCE(h.resolution_source,''),'clear',IF(h.resolution_source='self_clear',CAST('true' AS JSON),CAST('false' AS JSON)),'clearEvidenceCreatedAt'," + evidenceClock + ",'distinctCount'," + count + ",'first'," + stamp("h.first_occurrence") + ",'last'," + stamp("COALESCE(h.last_received_occurrence,h.last_occurrence)") + ",'uptime',COALESCE(" + label("sysuptimeinstance") + ",'')" + identityFields + ")) FROM (" + owned + ") ids JOIN AM_AlertHistory h ON h.ID=ids.ID ORDER BY h.ID;\n" +
		"SELECT /*+ MAX_EXECUTION_TIME(5000) */ JSON_OBJECT('kind','pair','row',JSON_OBJECT('historyId',d.AlertHistoryID,'fingerprint',d.am_fingerprint,'start'," + stamp("d.starts_at") + ")) FROM (" + owned + ") ids JOIN AM_AlertHistoryDelivery d ON d.AlertHistoryID=ids.ID ORDER BY d.AlertHistoryID,d.am_fingerprint,d.starts_at LIMIT 50001;\nROLLBACK;\n", nil
}
