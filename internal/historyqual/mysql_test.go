package historyqual_test

import (
	"context"
	"encoding/json"
	"github.com/cmetech/oscar-corrtest/internal/historyqual"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestOperatorCollectorUsesPrivateDefaultsAndChecksActualDatabaseHost(t *testing.T) {
	dir := t.TempDir()
	defaults := filepath.Join(dir, "mysql.cnf")
	if err := os.WriteFile(defaults, []byte("[client]\npassword=SECRET_VALUE\n"), 0600); err != nil {
		t.Fatal(err)
	}
	binary := filepath.Join(dir, "mysql")
	args := filepath.Join(dir, "args")
	sql := filepath.Join(dir, "sql")
	script := "#!/bin/sh\nprintf '%s\\n' \"$@\" > '" + args + "'\ncat > '" + sql + "'\nprintf '%s\\n' '{\"host\":\"lab-db\",\"serverId\":\"db-uuid\",\"clearColumns\":2,\"uptime\":100,\"serverTime\":\"2026-12-01T12:00:00Z\"}'\n"
	if err := os.WriteFile(binary, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	c, err := historyqual.NewCollector(historyqual.CollectorOptions{DefaultsFile: defaults, ExpectedHost: "lab-db", Binary: binary})
	if err != nil {
		t.Fatal(err)
	}
	info, err := c.Inspect(context.Background())
	if err != nil || info.Host != "lab-db" || !info.ClearSchema {
		t.Fatal(info, err)
	}
	raw, _ := os.ReadFile(args)
	if strings.Contains(string(raw), "SECRET_VALUE") || !strings.Contains(string(raw), "--defaults-file="+defaults) || !strings.Contains(string(raw), "--skip-reconnect") || !strings.Contains(string(raw), "--init-command=SET SESSION TRANSACTION READ ONLY") {
		t.Fatal("unsafe invocation", string(raw))
	}
	raw, _ = os.ReadFile(sql)
	if !strings.Contains(string(raw), "START TRANSACTION READ ONLY") {
		t.Fatal("not read only")
	}
	c, _ = historyqual.NewCollector(historyqual.CollectorOptions{DefaultsFile: defaults, ExpectedHost: "other-db", Binary: binary})
	if _, err := c.Inspect(context.Background()); err == nil {
		t.Fatal("wrong host accepted")
	}
	if err := os.Chmod(defaults, 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := historyqual.NewCollector(historyqual.CollectorOptions{DefaultsFile: defaults, ExpectedHost: "lab-db", Binary: binary}); err == nil {
		t.Fatal("public credential file accepted")
	}
}

func TestCollectorPollPreservesFirstCompletedObservation(t *testing.T) {
	dir := t.TempDir()
	defaults := filepath.Join(dir, "client.cnf")
	os.WriteFile(defaults, []byte("[client]\n"), 0600)
	p, _ := historyqual.Compile("run419", "lab", time.Now().UTC().Add(-time.Minute), 2, 15, 10)
	ref := historyqual.EpisodeRef{Authority: "a", Episode: "e", Generation: 1, Variant: 1}
	row := historyqual.ReceiptRow{ReceivedAt: p.Start, Index: indexPointer(0), BindingIndex: indexPointer(0), MemberIndex: indexPointer(0), ReceiptID: "r", DeliveryID: "s", CallbackID: "c", CallbackSourceID: "s", BindingCallbackID: "c", MemberCallbackID: "c", Labels: p.Events[0].Request(p).Labels, NativeFingerprint: "fp", MemberFingerprint: "fp", NativeStart: p.Start, MemberStart: p.Start, AlertStart: p.Start, NativeState: "resolved", MemberState: "resolved", ReceiptState: "complete", Disposition: "guarded", LifecycleSeq: 1, MemberSeq: 1, EpisodeRef: ref, MemberRef: ref}
	raw, _ := json.Marshal(map[string]any{"kind": "receipt", "row": row})
	os.WriteFile(filepath.Join(dir, "receipts"), append([]byte("{\"kind\":\"window\",\"rows\":1}\n"), raw...), 0600)
	os.WriteFile(filepath.Join(dir, "histories"), []byte("{\"kind\":\"historyWindow\",\"rows\":0}\n"), 0600)
	binary := filepath.Join(dir, "mysql")
	script := "#!/bin/sh\nquery=$(cat)\ncase \"$query\" in\n*information_schema*) printf '%s\\n' '{\"host\":\"lab-db\",\"serverId\":\"uuid\",\"clearColumns\":2,\"uptime\":100,\"serverTime\":\"2026-12-01T12:00:00Z\"}';;\n*AM_AlertHistoryWriteReceipt*) cat '" + filepath.Join(dir, "receipts") + "';;\n*) cat '" + filepath.Join(dir, "histories") + "';;\nesac\n"
	os.WriteFile(binary, []byte(script), 0700)
	c, err := historyqual.NewCollector(historyqual.CollectorOptions{DefaultsFile: defaults, ExpectedHost: "lab-db", Binary: binary})
	if err != nil {
		t.Fatal(err)
	}
	a, err := c.Collect(context.Background(), p)
	if err != nil {
		t.Fatal(err)
	}
	b, err := c.Collect(context.Background(), p)
	if err != nil {
		t.Fatal(err)
	}
	if len(a.Receipts) != 1 || len(b.Receipts) != 1 || a.Receipts[0].ObservedAt.IsZero() || !a.Receipts[0].ObservedAt.Equal(b.Receipts[0].ObservedAt) {
		t.Fatal("first completion moved", a, b)
	}
}

func TestCollectorRejectsRestartEvenWhenUptimeIncreases(t *testing.T) {
	dir := t.TempDir()
	defaults := filepath.Join(dir, "client.cnf")
	os.WriteFile(defaults, []byte("[client]\n"), 0600)
	binary := filepath.Join(dir, "mysql")
	metadata := filepath.Join(dir, "metadata")
	os.WriteFile(binary, []byte("#!/bin/sh\ncat >/dev/null\ncat '"+metadata+"'\n"), 0700)
	write := func(at string, uptime int) {
		t.Helper()
		raw, _ := json.Marshal(map[string]any{"host": "lab-db", "serverId": "uuid", "clearColumns": 2, "uptime": uptime, "serverTime": at})
		if err := os.WriteFile(metadata, raw, 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("2026-12-01T12:00:00Z", 100)
	c, err := historyqual.NewCollector(historyqual.CollectorOptions{DefaultsFile: defaults, ExpectedHost: "lab-db", Binary: binary})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Inspect(context.Background()); err != nil {
		t.Fatal(err)
	}
	// A restarted process can have MORE uptime at the next observation. Its boot
	// estimate moved twenty seconds despite persistent server_uuid and rising uptime.
	write("2026-12-01T12:00:30Z", 110)
	if _, err := c.Inspect(context.Background()); err == nil {
		t.Fatal("restart between collections accepted")
	}
}

func TestDatabaseBootComparisonCoversLowUptimeAndStableElapsedTime(t *testing.T) {
	at := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	a := historyqual.DatabaseInfo{Host: "lab", ServerID: "uuid", ServerTime: at, Uptime: 100, ClearSchema: true}
	b := a
	b.ServerTime = at.Add(30 * time.Second)
	b.Uptime = 130
	if !historyqual.SameDatabaseBoot(a, b) {
		t.Fatal("stable server rejected")
	}
	b.Uptime = 110
	if historyqual.SameDatabaseBoot(a, b) {
		t.Fatal("higher uptime after restart accepted")
	}
	a.Uptime = 3
	b.ServerTime = at.Add(20 * time.Second)
	b.Uptime = 15
	if historyqual.SameDatabaseBoot(a, b) {
		t.Fatal("ambiguous newly booted server accepted")
	}
}

func TestBootProofRejectsOverflowingUptime(t *testing.T) {
	a := historyqual.DatabaseInfo{Host: "lab", ServerID: "uuid", ServerTime: time.Now(), Uptime: ^uint64(0)}
	if historyqual.SameDatabaseBoot(a, a) {
		t.Fatal("overflowing uptime accepted")
	}
}
