package historyqual_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"github.com/cmetech/oscar-corrtest/internal/historyqual"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestFanInClosedPlanPreservesSharedIdentity(t *testing.T) {
	p, err := historyqual.CompileFanIn("fanin419", "lab", time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC), 2, 3)
	if err != nil || p.Validate() != nil {
		t.Fatalf("compile: %v", err)
	}
	if len(p.Events) != 2+2*4*4 {
		t.Fatalf("events=%d", len(p.Events))
	}
	seen := map[string]map[string]string{}
	variants := map[string]bool{}
	for _, e := range p.Events {
		r := e.Request(p)
		severity := r.Labels["severity"]
		delete(r.Labels, "severity")
		if old, ok := seen[e.Case]; ok && !reflect.DeepEqual(old, r.Labels) {
			t.Fatal("variant changed OSCAR identity")
		}
		seen[e.Case] = r.Labels
		variants[severity] = true
	}
	if len(variants) != 4 {
		t.Fatal("need four real native severity variants")
	}
	p.Events[1].Severity = "cleared"
	if p.Validate() == nil {
		t.Fatal("hand edited plan accepted")
	}
}
func TestFanInBounds(t *testing.T) {
	for _, v := range [][2]int{{0, 3}, {17, 3}, {1, 0}, {1, 33}} {
		if _, err := historyqual.CompileFanIn("run", "lab", time.Now(), v[0], v[1]); err == nil {
			t.Fatalf("accepted %v", v)
		}
	}
}

func TestFanInRequiresEffectivePolicyAndExactVariant(t *testing.T) {
	p, _ := historyqual.CompileFanIn("run", "lab", time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC), 1, 1)
	e := p.Events[1]
	r := historyqual.ReceiptRow{Labels: e.Request(p).Labels, NativeStart: e.Request(p).StartsAt, NativeState: "firing"}
	if historyqual.ValidateFanInSource(p, r) == nil {
		t.Fatal("missing policy accepted")
	}
	r.FanIn = &historyqual.FanInProof{ReceiptDigest: strings.Repeat("d", 64), CommandDigest: strings.Repeat("d", 64), CommandFingerprint: "oscarfp", Decision: []byte(`{"fingerprint":"oscarfp","publication_id":"compatibility-baseline","generation":0,"serving_mode":"compatibility","mode":"excluded","used_fields":["alertname","correlation_key","oscar_test_event_id","oscar_test_harness","oscar_test_run_id","resolution_mode"]}`)}
	if historyqual.ValidateFanInSource(p, r) != nil {
		t.Fatal("valid generated variant rejected")
	}
	r.Labels["severity"] = "bogus"
	if historyqual.ValidateFanInSource(p, r) == nil {
		t.Fatal("unplanned variant accepted")
	}
	r.Labels["severity"] = "major"
	r.FanIn.Decision = []byte(`{"fingerprint":"oscarfp","publication_id":"p","used_fields":["severity"]}`)
	if historyqual.ValidateFanInSource(p, r) == nil {
		t.Fatal("severity policy accepted")
	}
}

func fanInSnapshot(t *testing.T, p historyqual.Plan, through int) historyqual.Snapshot {
	t.Helper()
	historyIDs := map[string]string{}
	for k := 0; k < p.FanInKeys; k++ {
		e := p.Events[k]
		id := e.Case
		if p.FixtureHoldSeconds > 0 {
			id = fmt.Sprintf("12345678-1234-5678-1234-%012d", k)
		}
		historyIDs[e.Case] = id
	}
	s := historyqual.Snapshot{RunID: p.RunID, Target: p.Target, CollectedAt: p.Start.Add(time.Duration((through+1)*15) * time.Second)}
	for _, e := range p.Events {
		if testFanInRound(p, e) > through {
			continue
		}
		q := e.Request(p)
		fp := e.Case + e.Severity
		id := e.ID
		policy := []byte(`{"fingerprint":"oscarfp","publication_id":"compatibility-baseline","generation":0,"serving_mode":"compatibility","mode":"excluded","used_fields":["alertname","correlation_key","oscar_test_event_id","oscar_test_harness","oscar_test_run_id","resolution_mode"]}`)
		ref := historyqual.EpisodeRef{Authority: "a", Episode: id, Generation: 1, Variant: 1}
		r := historyqual.ReceiptRow{ReceivedAt: q.StartsAt.Add(time.Second), CreatedAt: q.StartsAt.Add(time.Second), AdmittedAt: q.StartsAt.Add(2 * time.Second), LifecycleSeq: 1, MemberSeq: 1, EpisodeRef: ref, MemberRef: ref, ReceiptID: id, DeliveryID: id, CallbackID: id, CallbackSourceID: id, BindingCallbackID: id, MemberCallbackID: id, Index: indexPointer(0), BindingIndex: indexPointer(0), MemberIndex: indexPointer(0), Labels: q.Labels, NativeFingerprint: fp, MemberFingerprint: fp, NativeStart: q.StartsAt, MemberStart: q.StartsAt, AlertStart: q.StartsAt, NativeState: "firing", MemberState: "firing", ReceiptState: "complete", Disposition: "updated", HistoryID: historyIDs[e.Case], FanIn: &historyqual.FanInProof{ReceiptDigest: strings.Repeat("d", 64), CommandDigest: strings.Repeat("d", 64), CommandFingerprint: "oscarfp", Decision: policy}}
		r.FanIn.CommandDeliveryID = id
		r.FanIn.CommandCallbackID = id
		f, _, err := historyqual.AttributeReceipt(p, r, q.StartsAt.Add(3*time.Second))
		if err != nil {
			t.Fatal(err)
		}
		s.Receipts = append(s.Receipts, f)
		r.ReceiptID = id + "-end"
		r.CallbackID = id + "-end"
		r.BindingCallbackID = r.CallbackID
		r.MemberCallbackID = r.CallbackID
		copyProof := *r.FanIn
		r.FanIn = &copyProof
		r.FanIn.CommandCallbackID = r.CallbackID
		r.LifecycleSeq = 2
		r.MemberSeq = 2
		r.NativeState = "resolved"
		r.MemberState = "resolved"
		r.Disposition = "guarded"
		r.HistoryID = ""
		r.ReceivedAt = q.EndsAt
		r.CreatedAt = q.EndsAt
		r.AdmittedAt = q.EndsAt.Add(time.Second)
		f, _, err = historyqual.AttributeReceipt(p, r, q.EndsAt.Add(2*time.Second))
		if err != nil {
			t.Fatal(err)
		}
		s.Receipts = append(s.Receipts, f)
		s.Pairs = append(s.Pairs, historyqual.Pair{HistoryID: historyIDs[e.Case], Fingerprint: fp, Start: q.StartsAt})
	}
	for k := 0; k < p.FanInKeys; k++ {
		e := p.Events[k]
		s.Histories = append(s.Histories, historyqual.History{ID: historyIDs[e.Case], Source: e.Request(p).Labels["oscar_test_event_id"], Fingerprint: "oscarfp", Status: "firing"})
	}
	return s
}
func TestFanInCalibrationRequiresAllVariantsOnOneHistory(t *testing.T) {
	p, _ := historyqual.CompileFanIn("run", "lab", time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC), 1, 1)
	s := fanInSnapshot(t, p, 1)
	if err := historyqual.ProveFanInRound(p, s, 1); err != nil {
		t.Fatal(err)
	}
	s.Receipts[2].HistoryID = "split"
	if historyqual.ProveFanInRound(p, s, 1) == nil {
		t.Fatal("split History accepted")
	}
	s = fanInSnapshot(t, p, 1)
	s.Receipts = s.Receipts[:len(s.Receipts)-1]
	if historyqual.ProveFanInRound(p, s, 1) == nil {
		t.Fatal("missing variant terminal accepted")
	}
}
func TestFanInFixedWindowsExcludeCalibrationAndGuarded(t *testing.T) {
	p, _ := historyqual.CompileFanIn("run", "lab", time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC), 1, 8)
	s := fanInSnapshot(t, p, 9)
	m := historyqual.MeasureFanIn(p, s)
	if len(m.Windows) != 1 || m.Windows[0].FiringWrites != 32 || m.Windows[0].GuardedReceipts != 32 || m.Windows[0].Seconds != 120 {
		t.Fatalf("wrong fixed windows: %+v", m)
	}
	p, _ = historyqual.CompileFanIn("run", "lab", p.Start, 1, 1)
	if historyqual.MeasureFanIn(p, fanInSnapshot(t, p, 2)).SustainedVerdict == "PASS" {
		t.Fatal("one burst claimed sustained capacity")
	}
}

func TestFanInRunnerStopsBeforeCalibrationWithoutPrimeProof(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	origin := now
	p, _ := historyqual.CompileFanIn("run", "lab", now.Add(time.Second), 2, 1)
	input := &safeRecordingInput{}
	err := historyqual.RunQualification(context.Background(), historyqual.RunOptions{Plan: p, Directory: filepath.Join(t.TempDir(), "run"), ConfirmTarget: "lab", ExternalCleanup: true, Input: input, Observer: absentObserver{p: p, now: &now, origin: origin}, Now: func() time.Time { return now }, Wait: func(ctx context.Context, d time.Duration) error { now = now.Add(d); return nil }, Settle: time.Second})
	if err == nil || len(input.sent) != 2 {
		t.Fatalf("continued without prime: %v %v", err, input.sent)
	}
}

type safeRecordingInput struct {
	mu   sync.Mutex
	sent []string
}

func (i *safeRecordingInput) Send(ctx context.Context, p historyqual.Plan, e historyqual.Event, r historyqual.Recorder) error {
	i.mu.Lock()
	defer i.mu.Unlock()
	i.sent = append(i.sent, e.ID)
	return nil
}

func fanInLedger(t *testing.T, p historyqual.Plan) []historyqual.Entry {
	t.Helper()
	raw, _ := json.Marshal(p)
	digest := sha256.Sum256(raw)
	entries := []historyqual.Entry{}
	add := func(e historyqual.Entry) { e.Sequence = len(entries) + 1; entries = append(entries, e) }
	start := p.Start.Add(-time.Second)
	db := historyqual.DatabaseInfo{Host: "lab-db", ServerID: "uuid", ServerTime: start, Uptime: 100}
	add(historyqual.Entry{Kind: "start", At: start, PlanDigest: fmt.Sprintf("%x", digest)})
	add(historyqual.Entry{Kind: "cleanup-responsibility", At: start, Outcome: "external"})
	add(historyqual.Entry{Kind: "database-preflight", At: start, Database: &db})
	for round := 0; round < p.Repeats+2; round++ {
		offset := round * 15
		if round >= 2 {
			offset += p.FixtureHoldSeconds
		}
		at := p.Start.Add(time.Duration(offset) * time.Second)
		for _, e := range p.Events {
			if testFanInRound(p, e) == round {
				q := e.Request(p)
				add(historyqual.Entry{Kind: "offer", At: at, EventID: e.ID, Endpoint: "http://localhost/api/v1/webhookreceiver/webhook/corrtest_ordinary_v1", Request: &q})
			}
		}
		for _, e := range p.Events {
			if testFanInRound(p, e) == round {
				add(historyqual.Entry{Kind: "offer-result", At: at.Add(time.Second), EventID: e.ID, Outcome: "accepted", StatusCode: 200})
			}
		}
		s := fanInSnapshot(t, p, round)
		s.CollectedAt = at.Add(14 * time.Second)
		s.Database = historyqual.DatabaseInfo{Host: db.Host, ServerID: db.ServerID, ServerTime: s.CollectedAt, Uptime: db.Uptime + uint64(s.CollectedAt.Sub(start)/time.Second)}
		add(historyqual.Entry{Kind: "observation", At: s.CollectedAt, Snapshot: &s})
	}
	s := *entries[len(entries)-1].Snapshot
	s.CollectedAt = s.CollectedAt.Add(time.Second)
	s.Database.ServerTime = s.CollectedAt
	s.Database.Uptime++
	add(historyqual.Entry{Kind: "observation", At: s.CollectedAt, Snapshot: &s})
	add(historyqual.Entry{Kind: "run-finished", At: s.CollectedAt, Outcome: "complete"})
	return entries
}
func TestFanInConcurrentLedgerAndAllVariantCleanup(t *testing.T) {
	p, _ := historyqual.CompileFanIn("run", "lab", time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC), 1, 1)
	entries := fanInLedger(t, p)
	r := historyqual.EvaluateLedger(p, entries, nil)
	if !r.EvidenceValid || r.Verdict != "PASS" || r.Cleanup.Status != "DIRTY" {
		t.Fatalf("%+v", r)
	}
	last := *entries[len(entries)-2].Snapshot
	last.CollectedAt = last.CollectedAt.Add(time.Second)
	last.Database.ServerTime = last.CollectedAt
	last.Database.Uptime++
	last.Histories = append([]historyqual.History{}, last.Histories...)
	for i := range last.Histories {
		last.Histories[i].Status = "resolved"
	}
	entries = append(entries, historyqual.Entry{Sequence: len(entries) + 1, Kind: "cleanup-observation", At: last.CollectedAt, Snapshot: &last})
	r = historyqual.EvaluateLedger(p, entries, nil)
	if !r.EvidenceValid || r.Cleanup.Status != "CLEAN" || r.FanIn.SustainedVerdict == "PASS" {
		t.Fatalf("%+v", r)
	}
	// A new variant's uncertain offer cannot borrow a peer's terminal proof.
	entries = fanInLedger(t, p)
	entries[len(entries)-1].Outcome = "inconclusive"
	for i := range entries {
		if entries[i].Snapshot != nil {
			copy := *entries[i].Snapshot
			copy.Receipts = nil
			for _, receipt := range entries[i].Snapshot.Receipts {
				if receipt.Proof.Labels["severity"] != "critical" {
					copy.Receipts = append(copy.Receipts, receipt)
				}
			}
			entries[i].Snapshot = &copy
		}
	}
	r = historyqual.EvaluateLedger(p, entries, nil)
	if r.Cleanup.Status == "CLEAN" || r.Verdict == "PASS" {
		t.Fatal("missing critical variant accepted")
	}
}

type blockedFanInInput struct {
	active atomic.Int32
	peak   atomic.Int32
	ready  chan struct{}
	once   sync.Once
}

func (i *blockedFanInInput) Send(ctx context.Context, p historyqual.Plan, e historyqual.Event, record historyqual.Recorder) error {
	q := e.Request(p)
	if err := record(historyqual.Entry{Kind: "offer", EventID: e.ID, Endpoint: "http://localhost/api/v1/webhookreceiver/webhook/corrtest_ordinary_v1", Request: &q}); err != nil {
		return err
	}
	n := i.active.Add(1)
	defer i.active.Add(-1)
	for old := i.peak.Load(); n > old && !i.peak.CompareAndSwap(old, n); old = i.peak.Load() {
	}
	if n == 8 {
		i.once.Do(func() { close(i.ready) })
	}
	<-ctx.Done()
	if err := record(historyqual.Entry{Kind: "offer-result", EventID: e.ID, Outcome: "unknown"}); err != nil {
		return err
	}
	return ctx.Err()
}
func TestFanInBoundedBurstCancellationRetainsUnknownSources(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	origin := now
	p, _ := historyqual.CompileFanIn("run", "lab", now, 16, 1)
	input := &blockedFanInInput{ready: make(chan struct{})}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		select {
		case <-input.ready:
			cancel()
		case <-ctx.Done():
		}
	}()
	directory := filepath.Join(t.TempDir(), "run")
	err := historyqual.RunQualification(ctx, historyqual.RunOptions{Plan: p, Directory: directory, ConfirmTarget: "lab", ExternalCleanup: true, Input: input, Observer: absentObserver{p: p, now: &now, origin: origin}, Now: func() time.Time { return now }})
	if err == nil || input.peak.Load() != 8 || input.active.Load() != 0 {
		t.Fatalf("cancellation: %v peak=%d active=%d", err, input.peak.Load(), input.active.Load())
	}
	_, entries, err := historyqual.ReadLedger(directory)
	if err != nil {
		t.Fatal(err)
	}
	offers, unknown := 0, 0
	for _, e := range entries {
		if e.Kind == "offer" {
			offers++
		}
		if e.Kind == "offer-result" && e.Outcome == "unknown" {
			unknown++
		}
	}
	if offers != 8 || unknown != offers {
		t.Fatalf("lost source responsibility: offers=%d unknown=%d", offers, unknown)
	}
}

func TestFanInLateAdmissionDoesNotMoveIntoAnotherWindow(t *testing.T) {
	p, _ := historyqual.CompileFanIn("run", "lab", time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC), 1, 16)
	s := fanInSnapshot(t, p, 17)
	for i := range s.Receipts {
		r := &s.Receipts[i]
		if r.NativeState == "firing" && r.NativeStart.Equal(p.Start.Add(30*time.Second)) {
			r.AdmittedAt = p.Start.Add(151 * time.Second)
			break
		}
	}
	m := historyqual.MeasureFanIn(p, s)
	if m.LateFiringWrites != 1 || m.Windows[0].FiringWrites != 31 || m.Windows[1].FiringWrites != 32 || m.SustainedVerdict == "PASS" {
		t.Fatalf("late admission miscounted: %+v", m)
	}
}

func TestFanInPrivateSnapshotPathStillRejectsNativeProofMismatch(t *testing.T) {
	p, _ := historyqual.CompileFanIn("run", "lab", time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC), 1, 1)
	entries := fanInLedger(t, p)
	for i := range entries {
		if entries[i].Snapshot != nil && len(entries[i].Snapshot.Receipts) > 0 {
			entries[i].Snapshot.Receipts[0].Proof.MemberFingerprint = "neighbor"
			break
		}
	}
	if historyqual.EvaluateLedger(p, entries, nil).EvidenceValid {
		t.Fatal("prevalidated snapshot skipped native member proof")
	}
}

func TestFanInRepeatedNativePairDoesNotInflateFreshWriteRate(t *testing.T) {
	for _, offset := range []int{0, 3600} {
		t.Run(fmt.Sprintf("offset_%d", offset), func(t *testing.T) { checkFanInRepeatedNativePair(t, offset) })
	}
}
func checkFanInRepeatedNativePair(t *testing.T, offset int) {
	p, _ := historyqual.CompileFanIn("run", "lab", time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC), 1, 8)
	s := fanInSnapshot(t, p, 9)
	for _, r := range s.Receipts {
		if r.NativeState == "firing" && r.NativeStart.Equal(p.Start.Add(30*time.Second)) {
			extra := r
			proof := *r.Proof
			command := *proof.FanIn
			proof.FanIn = &command
			extra.Proof = &proof
			extra.NativeStart = extra.NativeStart.In(time.FixedZone("equivalent", offset))
			proof.NativeStart = extra.NativeStart
			proof.MemberStart = extra.NativeStart
			proof.AlertStart = extra.NativeStart
			extra.ID += "-again"
			extra.CallbackID += "-again"
			extra.LifecycleSeq = 3
			extra.AdmittedAt = extra.AdmittedAt.Add(time.Millisecond)
			proof.ReceiptID = extra.ID
			proof.CallbackID = extra.CallbackID
			proof.BindingCallbackID = extra.CallbackID
			proof.MemberCallbackID = extra.CallbackID
			proof.DeliveryID += "-again"
			proof.CallbackSourceID = proof.DeliveryID
			proof.LifecycleSeq = 3
			proof.MemberSeq = 3
			proof.AdmittedAt = extra.AdmittedAt
			command.CommandCallbackID = extra.CallbackID
			command.CommandDeliveryID = proof.DeliveryID
			s.Receipts = append(s.Receipts, extra)
			break
		}
	}
	m := historyqual.MeasureFanIn(p, s)
	if m.Windows[0].FiringWrites != 32 || m.Windows[0].RepeatedPairFiringReceipts != 1 {
		t.Fatalf("same pair raised fresh write count: %+v", m.Windows[0])
	}
}

func TestFanInCleanupRetainsDisappearedHistoryWithoutReceipt(t *testing.T) {
	p, _ := historyqual.CompileFanIn("run", "lab", time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC), 1, 1)
	entries := fanInLedger(t, p)
	old := *entries[len(entries)-2].Snapshot
	old.Histories = append([]historyqual.History{}, old.Histories...)
	orphan := old.Histories[0]
	orphan.ID = "orphan-history"
	old.Histories = append(old.Histories, orphan)
	entries[len(entries)-2].Snapshot = &old
	entries[len(entries)-1].Outcome = "inconclusive"
	latest := old
	latest.Histories = append([]historyqual.History{}, old.Histories[:1]...)
	latest.Histories[0].Status = "resolved"
	latest.CollectedAt = latest.CollectedAt.Add(time.Second)
	latest.Database.ServerTime = latest.CollectedAt
	latest.Database.Uptime++
	entries = append(entries, historyqual.Entry{Sequence: len(entries) + 1, At: latest.CollectedAt, Kind: "cleanup-observation", Snapshot: &latest})
	r := historyqual.EvaluateLedger(p, entries, nil)
	if !r.EvidenceValid || r.Cleanup.Status == "CLEAN" || len(r.Cleanup.MissingHistoryIDs) != 1 || r.Cleanup.MissingHistoryIDs[0] != "orphan-history" {
		t.Fatalf("lost unexpected owned History: %+v", r.Cleanup)
	}
}

type fanInRecollector struct{ snapshot historyqual.Snapshot }

func (o fanInRecollector) Inspect(context.Context) (historyqual.DatabaseInfo, error) {
	return o.snapshot.Database, nil
}
func (o fanInRecollector) Collect(context.Context, historyqual.Plan) (historyqual.Snapshot, error) {
	return o.snapshot, nil
}
func TestFanInLateNotSentPreservesReadOnlyCleanup(t *testing.T) {
	p, _ := historyqual.CompileFanIn("run", "lab", time.Now().UTC().Add(-time.Minute), 1, 1)
	entries := fanInLedger(t, p)
	cut := 0
	late := p.Events[5]
	for i, e := range entries {
		if e.Kind == "offer" && e.EventID == late.ID {
			cut = i
			break
		}
	}
	if cut == 0 {
		t.Fatal("missing measured burst")
	}
	entries = entries[:cut]
	q := late.Request(p)
	at := p.Start.Add(33 * time.Second)
	entries = append(entries, historyqual.Entry{Sequence: len(entries) + 1, At: at, Kind: "offer", EventID: late.ID, Endpoint: "http://localhost/api/v1/webhookreceiver/webhook/corrtest_ordinary_v1", Request: &q})
	entries = append(entries, historyqual.Entry{Sequence: len(entries) + 1, At: at, Kind: "offer-result", EventID: late.ID, Outcome: "not-sent"})
	entries = append(entries, historyqual.Entry{Sequence: len(entries) + 1, At: at, Kind: "run-finished", Outcome: "inconclusive"})
	r := historyqual.EvaluateLedger(p, entries, nil)
	if !r.EvidenceValid || r.Verdict == "PASS" {
		t.Fatalf("late unsent invalidated earlier sources: %+v", r)
	}
	beforeCleanupMeasurement := r.DatabaseMeasurement
	directory := t.TempDir()
	raw, _ := json.Marshal(p)
	if err := os.WriteFile(filepath.Join(directory, "plan.json"), raw, 0600); err != nil {
		t.Fatal(err)
	}
	var ledger bytes.Buffer
	for _, e := range entries {
		raw, _ := json.Marshal(e)
		ledger.Write(raw)
		ledger.WriteByte('\n')
	}
	if err := os.WriteFile(filepath.Join(directory, "events.jsonl"), ledger.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
	s := fanInSnapshot(t, p, 1)
	s.CollectedAt = time.Now().UTC()
	s.Database = historyqual.DatabaseInfo{Host: "lab-db", ServerID: "uuid", ServerTime: s.CollectedAt, Uptime: 100 + uint64(s.CollectedAt.Sub(p.Start.Add(-time.Second))/time.Second)}
	for i := range s.Histories {
		s.Histories[i].Status = "resolved"
	}
	r, err := historyqual.ObserveQualification(context.Background(), directory, p.Target, fanInRecollector{s})
	if err != nil || r.Cleanup.Status != "CLEAN" || r.Verdict == "PASS" {
		t.Fatalf("read-only cleanup failed: %v %+v", err, r)
	}
	if !reflect.DeepEqual(beforeCleanupMeasurement, r.DatabaseMeasurement) {
		t.Fatal("cleanup changed qualification measurement interval", beforeCleanupMeasurement, r.DatabaseMeasurement)
	}
}

type delayedFanInWave struct {
	count   atomic.Int32
	clock   *atomic.Int64
	release chan struct{}
	once    sync.Once
}

func (i *delayedFanInWave) Send(ctx context.Context, p historyqual.Plan, e historyqual.Event, record historyqual.Recorder) error {
	if i.count.Add(1) == 8 {
		i.once.Do(func() { i.clock.Add(int64(3 * time.Second)); close(i.release) })
	}
	select {
	case <-i.release:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
func TestFanInSlotWaitCannotDispatchLateSecondWave(t *testing.T) {
	origin := time.Now().UTC().Truncate(time.Second)
	var clock atomic.Int64
	clock.Store(origin.UnixNano())
	p, _ := historyqual.CompileFanIn("run", "lab", origin, 16, 1)
	input := &delayedFanInWave{clock: &clock, release: make(chan struct{})}
	err := historyqual.RunQualification(context.Background(), historyqual.RunOptions{Plan: p, Directory: filepath.Join(t.TempDir(), "run"), ConfirmTarget: "lab", ExternalCleanup: true, Input: input, Observer: absentObserver{p: p, now: &origin, origin: origin}, Now: func() time.Time { return time.Unix(0, clock.Load()).UTC() }})
	if err == nil || input.count.Load() != 8 {
		t.Fatalf("late second wave dispatched: %v count=%d", err, input.count.Load())
	}
}

func TestFanInAgedPlanHasFixedOperatorHold(t *testing.T) {
	p, err := historyqual.CompileAgedFanIn("run", "lab", time.Now(), 16, 32)
	if err != nil || p.Validate() != nil || p.FixtureHoldSeconds != 900 {
		t.Fatal(p, err)
	}
	if p.Events[0].Send != 0 || p.Events[16].Send != 15 || p.Events[80].Send != 930 || p.Events[len(p.Events)-1].End != 1405 {
		t.Fatal("hold changed source schedule")
	}
	p.FixtureHoldSeconds = 899
	if p.Validate() == nil {
		t.Fatal("arbitrary hold accepted")
	}
}

func testFanInRound(p historyqual.Plan, e historyqual.Event) int {
	offset := e.Send
	if offset >= 30+p.FixtureHoldSeconds {
		offset -= p.FixtureHoldSeconds
	}
	return offset / 15
}
func TestAgedFanInCannotPassWithoutOperatorHoldProof(t *testing.T) {
	p, _ := historyqual.CompileAgedFanIn("run", "lab", time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC), 1, 1)
	r := historyqual.EvaluateLedger(p, fanInLedger(t, p), nil)
	if r.Verdict == "PASS" {
		t.Fatal("aged qualification passed without hold/completion evidence")
	}
}
