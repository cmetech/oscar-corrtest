package historyqual

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"time"
)

type CollectorOptions struct{ DefaultsFile, ExpectedHost, Binary string }
type Collector struct {
	options       CollectorOptions
	firstComplete map[string]Receipt
	baseline      *DatabaseInfo
}
type DatabaseInfo struct {
	Counters    DatabaseCounters `json:"counters"`
	ServerTime  time.Time        `json:"serverTime"`
	Host        string           `json:"host"`
	ServerID    string           `json:"serverId"`
	Uptime      uint64           `json:"uptime"`
	ClearSchema bool             `json:"clearSchema"`
}

func NewCollector(options CollectorOptions) (*Collector, error) {
	path, err := filepath.Abs(options.DefaultsFile)
	if err != nil || options.DefaultsFile == "" || options.ExpectedHost == "" {
		return nil, fmt.Errorf("collector requires private defaults and expected database hostname")
	}
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 {
		return nil, fmt.Errorf("database defaults must be a private regular file")
	}
	options.DefaultsFile = path
	if options.Binary == "" {
		options.Binary = "mysql"
	}
	binary, err := exec.LookPath(options.Binary)
	if err != nil {
		return nil, fmt.Errorf("mysql client unavailable")
	}
	options.Binary = binary
	return &Collector{options: options, firstComplete: map[string]Receipt{}}, nil
}

type boundedOutput struct{ bytes.Buffer }

func (b *boundedOutput) Write(p []byte) (int, error) {
	if b.Len()+len(p) > maxCollectionBytes {
		return 0, fmt.Errorf("collector output limit exceeded")
	}
	return b.Buffer.Write(p)
}

func (c *Collector) query(ctx context.Context, sql string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	// #nosec G204 -- Operator-selected mysql executable; fixed argument vector, no shell, private validated defaults file.
	cmd := exec.CommandContext(ctx, c.options.Binary, "--defaults-file="+c.options.DefaultsFile, "--batch", "--raw", "--skip-column-names", "--skip-reconnect", "--connect-timeout=5", "--local-infile=0", "--init-command=SET SESSION TRANSACTION READ ONLY", "--database=oscar")
	cmd.Stdin = strings.NewReader(sql)
	cmd.Stderr = io.Discard
	for _, entry := range os.Environ() {
		if !strings.HasPrefix(entry, "MYSQL_PWD=") && !strings.HasPrefix(entry, "MYSQL_HOST=") && !strings.HasPrefix(entry, "MYSQL_TCP_PORT=") {
			cmd.Env = append(cmd.Env, entry)
		}
	}
	var out boundedOutput
	cmd.Stdout = &out
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("bounded read-only database collection failed")
	}
	return out.Bytes(), nil
}

func (c *Collector) Inspect(ctx context.Context) (DatabaseInfo, error) {
	const sql = "START TRANSACTION READ ONLY; SELECT /*+ MAX_EXECUTION_TIME(5000) */ JSON_OBJECT('serverTime',DATE_FORMAT(UTC_TIMESTAMP(6),'%Y-%m-%dT%H:%i:%s.%fZ'),'host',@@hostname,'serverId',@@server_uuid,'uptime',CAST((SELECT VARIABLE_VALUE FROM performance_schema.global_status WHERE VARIABLE_NAME='Uptime') AS UNSIGNED),'counters',JSON_OBJECT('deadlocks',CAST((SELECT VARIABLE_VALUE FROM performance_schema.global_status WHERE VARIABLE_NAME='Innodb_deadlocks') AS UNSIGNED),'rowLockWaits',CAST((SELECT VARIABLE_VALUE FROM performance_schema.global_status WHERE VARIABLE_NAME='Innodb_row_lock_waits') AS UNSIGNED),'rowLockTimeMs',CAST((SELECT VARIABLE_VALUE FROM performance_schema.global_status WHERE VARIABLE_NAME='Innodb_row_lock_time') AS UNSIGNED),'currentRowLockWaits',CAST((SELECT VARIABLE_VALUE FROM performance_schema.global_status WHERE VARIABLE_NAME='Innodb_row_lock_current_waits') AS UNSIGNED)),'clearColumns',(SELECT COUNT(*) FROM information_schema.columns WHERE table_schema=DATABASE() AND table_name='AM_AlertHistory' AND column_name IN ('clear_evidence_created_at','clear_distinct_count'))); ROLLBACK;"
	raw, err := c.query(ctx, sql)
	if err != nil {
		return DatabaseInfo{}, err
	}
	var row struct {
		Counters     DatabaseCounters `json:"counters"`
		ServerTime   time.Time        `json:"serverTime"`
		Host         string           `json:"host"`
		ServerID     string           `json:"serverId"`
		ClearColumns int              `json:"clearColumns"`
		Uptime       uint64           `json:"uptime"`
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if d.Decode(&row) != nil || row.ServerTime.IsZero() || row.Uptime < 5 || row.Host != c.options.ExpectedHost || row.ServerID == "" || (row.ClearColumns != 0 && row.ClearColumns != 2) {
		return DatabaseInfo{}, fmt.Errorf("database identity or schema capability mismatch")
	}
	var extra any
	if d.Decode(&extra) != io.EOF {
		return DatabaseInfo{}, fmt.Errorf("unexpected database identity output")
	}
	info := DatabaseInfo{Counters: row.Counters, ServerTime: row.ServerTime, Host: row.Host, ServerID: row.ServerID, Uptime: row.Uptime, ClearSchema: row.ClearColumns == 2}
	if c.baseline != nil && !SameDatabaseBoot(*c.baseline, info) {
		return DatabaseInfo{}, fmt.Errorf("database boot identity changed during qualification")
	}
	if c.baseline == nil {
		c.baseline = &info
	}
	return info, nil
}

// Collect uses bounded independent read-only transactions. A concurrent change
// can yield incomplete facts, which the oracle refuses to turn into PASS.
func (c *Collector) Collect(ctx context.Context, p Plan) (Snapshot, error) {
	bad := func(err error) (Snapshot, error) { return Snapshot{}, err }
	info, err := c.Inspect(ctx)
	if err != nil {
		return bad(err)
	}
	query, err := ReceiptSQL(p, time.Now().UTC(), 10000)
	if err != nil {
		return bad(err)
	}
	raw, err := c.query(ctx, query)
	if err != nil {
		return bad(err)
	}
	receipts, err := DecodeReceipts(p, bytes.NewReader(raw), time.Now().UTC(), 10000)
	if err != nil {
		return bad(err)
	}
	query, err = HistorySQL(p, info.ClearSchema, 5000)
	if err != nil {
		return bad(err)
	}
	raw, err = c.query(ctx, query)
	if err != nil {
		return bad(err)
	}
	histories, pairs, err := DecodeHistories(p, bytes.NewReader(raw), 5000)
	if err != nil {
		return bad(err)
	}
	after, err := c.Inspect(ctx)
	if err != nil {
		return bad(err)
	}
	if after.Host != info.Host || after.ServerID != info.ServerID || after.ClearSchema != info.ClearSchema || after.Uptime < info.Uptime {
		return bad(fmt.Errorf("database identity, schema or uptime changed during collection"))
	}
	for i := range receipts {
		fact := receipts[i]
		if prior, ok := c.firstComplete[fact.ID]; ok {
			fact.ObservedAt = prior.ObservedAt
			if !reflect.DeepEqual(fact, prior) {
				return bad(fmt.Errorf("completed receipt facts changed between collections"))
			}
			receipts[i] = fact
		} else if fact.State == "complete" {
			c.firstComplete[fact.ID] = fact
		}
	}
	return Snapshot{RunID: p.RunID, Target: p.Target, Database: after, CollectedAt: time.Now().UTC(), SchemaClearSegments: after.ClearSchema, Receipts: receipts, Histories: histories, Pairs: pairs}, nil
}

// SameDatabaseBoot uses server clock and integer uptime together. A persistent
// UUID and increasing uptime alone cannot exclude a restart between observations.
func SameDatabaseBoot(a, b DatabaseInfo) bool {
	if a.Uptime > 3153600000 || b.Uptime > 3153600000 {
		return false
	} // Bound duration conversion to 100 years.
	if a.Host != b.Host || a.ServerID != b.ServerID || a.ClearSchema != b.ClearSchema || a.Uptime < 5 || b.Uptime < 5 || a.ServerTime.IsZero() || b.ServerTime.IsZero() || b.ServerTime.Before(a.ServerTime) {
		return false
	}
	bootA := a.ServerTime.Add(-time.Duration(a.Uptime) * time.Second)
	bootB := b.ServerTime.Add(-time.Duration(b.Uptime) * time.Second)
	delta := bootB.Sub(bootA)
	return delta >= -2*time.Second && delta <= 2*time.Second
}
