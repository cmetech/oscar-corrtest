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
	window := fmt.Sprintf("SELECT id,delivery_id,native_binding,history_id,state,disposition FROM AM_AlertHistoryWriteReceipt FORCE INDEX (ix_AM_AlertHistoryWriteReceipt_created_at) WHERE created_at >= '%s' AND created_at <= '%s' ORDER BY created_at,id LIMIT %d", p.Start.Add(-time.Minute).UTC().Format("2006-01-02 15:04:05.000000"), until.UTC().Format("2006-01-02 15:04:05.000000"), limit+1)
	fields := []string{"'receiptId',CAST(r.id AS CHAR)", "'deliveryId',r.delivery_id", "'callbackId',c.delivery_id", "'callbackSourceId',c.source_delivery_id", "'index',c.member_index", "'receiptState',r.state", "'disposition',r.disposition", "'historyId',COALESCE(r.history_id,'')"}
	binding := func(path string) string { return "JSON_EXTRACT(r.native_binding,'$." + path + "')" }
	member := func(path string) string {
		return "JSON_EXTRACT(CONVERT(b.body USING utf8mb4),CONCAT('$.oscarNativeDeliveries[',c.member_index,']." + path + "'))"
	}
	alert := func(path string) string {
		return "JSON_EXTRACT(CONVERT(b.body USING utf8mb4),CONCAT('$.alerts[',c.member_index,']." + path + "'))"
	}
	for _, f := range []struct{ name, path string }{{"bindingCallbackId", "delivery.delivery_id"}, {"bindingIndex", "index"}, {"nativeFingerprint", "delivery.native_variant.fingerprint"}, {"nativeStart", "delivery.native_variant.starts_at"}, {"nativeState", "delivery.state"}} {
		fields = append(fields, "'"+f.name+"',"+binding(f.path))
	}
	for _, f := range []struct{ name, path string }{{"memberCallbackId", "delivery.delivery_id"}, {"memberIndex", "index"}, {"memberFingerprint", "delivery.native_variant.fingerprint"}, {"memberStart", "delivery.native_variant.starts_at"}, {"memberState", "delivery.state"}} {
		fields = append(fields, "'"+f.name+"',"+member(f.path))
	}
	fields = append(fields, "'labels',"+alert("labels"), "'alertStart',"+alert("startsAt"))
	return "SET SESSION time_zone='+00:00';\nSTART TRANSACTION READ ONLY;\n" +
		"SELECT /*+ MAX_EXECUTION_TIME(5000) */ JSON_OBJECT('kind','window','rows',COUNT(*)) FROM (" + window + ") bounded;\n" +
		"SELECT /*+ MAX_EXECUTION_TIME(5000) */ JSON_OBJECT('kind','receipt','row',JSON_OBJECT(" + strings.Join(fields, ",") + ")) FROM (" + window + ") r JOIN AM_NativeCallbackReceipt c ON c.delivery_id=JSON_UNQUOTE(" + binding("delivery.delivery_id") + ") JOIN AM_NativeCallbackBatch b ON b.digest=c.batch_digest WHERE JSON_UNQUOTE(" + alert("labels.oscar_test_run_id") + ")='" + p.RunID + "' ORDER BY r.id;\nROLLBACK;\n", nil
}
