package snmpload

import (
	"testing"
	"time"
)

func TestReceiptProgressRequiresEveryRowInFixedWindows(t *testing.T) {
	start := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	p := NewReceiptProgress("run", "lab", []string{"hot", "control"})
	sample := func(seq int, at time.Time, hot, control int64) ReceiptSample {
		return ReceiptSample{RunID: "run", TargetHost: "lab", DatabaseHost: "db", DatabaseUptime: 1000 + int64(at.Sub(start).Seconds()), Sequence: seq, CapturedAt: at, Since: start.Add(-time.Minute), QueryMillis: 10, Rows: []ReceiptCount{{HistoryID: "hot", Completed: hot}, {HistoryID: "control", Completed: control}}}
	}
	if err := p.Add(sample(1, start, 0, 0), start); err != nil {
		t.Fatal(err)
	}
	if err := p.Start(start); err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= 24; i++ {
		at := start.Add(time.Duration(i) * 10 * time.Second)
		if err := p.Add(sample(i+1, at, int64(i), int64(i)), at); err != nil {
			t.Fatal(err)
		}
		if err := p.Check(at); err != nil {
			t.Fatal(err)
		}
	}
	if err := p.Finish(start.Add(240 * time.Second)); err != nil {
		t.Fatal(err)
	}
	if p.Rate() <= 0 {
		t.Fatal("missing measured receipt rate")
	}
}

func TestReceiptProgressRejectsSuppressionStaleResetAndForeignEvidence(t *testing.T) {
	now := time.Now().UTC()
	fresh := func() (*ReceiptProgress, ReceiptSample) {
		p := NewReceiptProgress("run", "lab", []string{"hot", "control"})
		s := ReceiptSample{RunID: "run", TargetHost: "lab", DatabaseHost: "db", DatabaseUptime: 1000, Sequence: 1, CapturedAt: now, Since: now.Add(-time.Minute), QueryMillis: 1, Rows: []ReceiptCount{{HistoryID: "hot", Completed: 1}, {HistoryID: "control", Completed: 1}}}
		if err := p.Add(s, now); err != nil {
			t.Fatal(err)
		}
		if err := p.Start(now); err != nil {
			t.Fatal(err)
		}
		return p, s
	}
	for _, kind := range []string{"foreign", "missing-control", "duplicate", "negative", "reset", "db-changed", "stale", "slow"} {
		t.Run(kind, func(t *testing.T) {
			p, s := fresh()
			s.Sequence = 2
			s.CapturedAt = now.Add(time.Second)
			switch kind {
			case "foreign":
				s.RunID = "other"
			case "missing-control":
				s.Rows = s.Rows[:1]
			case "duplicate":
				s.Sequence = 1
			case "negative":
				s.Rows[0].Completed = -1
			case "reset":
				s.Rows[0].Completed = 0
			case "db-changed":
				s.DatabaseHost = "new"
			case "stale":
				s.CapturedAt = now.Add(-time.Minute)
			case "slow":
				s.QueryMillis = 31000
			}
			if p.Add(s, now.Add(time.Second)) == nil {
				t.Fatal("invalid evidence accepted")
			}
		})
	}
	p, s := fresh()
	for i := 1; i <= 14; i++ {
		s.Sequence = i + 1
		s.DatabaseUptime = 1000 + int64(i*10)
		s.CapturedAt = now.Add(time.Duration(i) * 10 * time.Second)
		if err := p.Add(s, s.CapturedAt); err != nil {
			t.Fatal(err)
		}
	}
	if p.Check(now.Add(140*time.Second)) == nil {
		t.Fatal("suppressed repeats qualified")
	}
	p, _ = fresh()
	if p.Check(now.Add(31*time.Second)) == nil {
		t.Fatal("missing telemetry accepted")
	}
	if p.Finish(now.Add(time.Minute)) == nil {
		t.Fatal("short run qualified without full window")
	}
}

func TestReceiptProgressRejectsLateBurstAndDatabaseRestart(t *testing.T) {
	start := time.Now().UTC()
	p := NewReceiptProgress("run", "lab", []string{"hot"})
	for i := 0; i <= 26; i++ {
		count := int64(0)
		if i >= 12 {
			count = 100
		}
		at := start.Add(time.Duration(i) * 10 * time.Second)
		s := ReceiptSample{RunID: "run", TargetHost: "lab", DatabaseHost: "db", DatabaseUptime: 1000 + int64(i*10), Sequence: i + 1, Since: start, CapturedAt: at, Rows: []ReceiptCount{{HistoryID: "hot", Completed: count}}}
		if err := p.Add(s, at); err != nil {
			t.Fatal(err)
		}
		if i == 0 {
			if err := p.Start(start); err != nil {
				t.Fatal(err)
			}
		}
	}
	if p.Finish(start.Add(260*time.Second)) == nil {
		t.Fatal("one burst passed two windows")
	}
	latest := p.Samples()[26]
	latest.Sequence++
	latest.CapturedAt = latest.CapturedAt.Add(time.Second)
	latest.DatabaseUptime = 1
	if p.Add(latest, latest.CapturedAt) == nil {
		t.Fatal("database restart accepted")
	}
}

func TestReceiptProgressExcludesPreHoldWrites(t *testing.T) {
	start := time.Now().UTC()
	p := NewReceiptProgress("run", "lab", []string{"hot"})
	add := func(seq int, seconds int, count int64) {
		at := start.Add(time.Duration(seconds) * time.Second)
		if err := p.Add(ReceiptSample{RunID: "run", TargetHost: "lab", DatabaseHost: "db", DatabaseUptime: int64(1000 + seconds), Sequence: seq, Since: start.Add(-time.Minute), CapturedAt: at, Rows: []ReceiptCount{{HistoryID: "hot", Completed: count}}}, at); err != nil {
			t.Fatal(err)
		}
	}
	add(1, -20, 0)
	if err := p.Start(start); err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= 13; i++ {
		add(i+1, i*10, 1)
	}
	if p.Finish(start.Add(130*time.Second)) == nil {
		t.Fatal("pre-hold writes qualified")
	}
	if p.Rate() != 0 {
		t.Fatal("pre-hold writes included in rate")
	}
}
func TestReceiptProgressDetectsLowUptimeRestart(t *testing.T) {
	now := time.Now().UTC()
	p := NewReceiptProgress("run", "lab", []string{"hot"})
	s := ReceiptSample{RunID: "run", TargetHost: "lab", DatabaseHost: "db", DatabaseUptime: 5, Sequence: 1, Since: now, CapturedAt: now, Rows: []ReceiptCount{{HistoryID: "hot", Completed: 1}}}
	if err := p.Add(s, now); err != nil {
		t.Fatal(err)
	}
	s.Sequence++
	s.CapturedAt = now.Add(10 * time.Second)
	s.DatabaseUptime = 9
	s.Rows[0].Completed = 2
	if p.Add(s, s.CapturedAt) == nil {
		t.Fatal("restart with increasing uptime accepted")
	}
}

func TestReceiptProgressExcludesQueryStraddlingHoldStart(t *testing.T) {
	start := time.Now().UTC()
	p := NewReceiptProgress("run", "lab", []string{"hot"})
	add := func(seq, sec int, count int64, ms int64) {
		at := start.Add(time.Duration(sec) * time.Second)
		s := ReceiptSample{RunID: "run", TargetHost: "lab", DatabaseHost: "db", DatabaseUptime: int64(1000 + sec), Sequence: seq, Since: start.Add(-time.Minute), CapturedAt: at, QueryMillis: ms, Rows: []ReceiptCount{{HistoryID: "hot", Completed: count}}}
		if err := p.Add(s, at); err != nil {
			t.Fatal(err)
		}
	}
	add(1, -10, 0, 1)
	if err := p.Start(start); err != nil {
		t.Fatal(err)
	}
	add(2, 1, 0, 3000)
	for i := 1; i <= 14; i++ {
		add(i+2, i*10, 1, 1)
	}
	if p.Finish(start.Add(140*time.Second)) == nil {
		t.Fatal("query begun before hold qualified pre-hold writes")
	}
}
