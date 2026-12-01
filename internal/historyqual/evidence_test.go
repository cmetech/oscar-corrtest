package historyqual_test

import (
	"fmt"
	"github.com/cmetech/oscar-corrtest/internal/historyqual"
	"testing"
	"time"
)

// AC-2/5: HTTP success or coalesced native pairs cannot prove repeated writes.
func TestSmokeRequiresFiringThenTerminalThenDistinctNativePair(t *testing.T) {
	p, _ := historyqual.Compile("run419", "lab", time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC), 2, 15, 10)
	source := p.Events[0].Request(p).Labels["oscar_test_event_id"]
	first := historyqual.Receipt{ID: "receipt-a", CallbackID: "callback-a", Source: source, NativeFingerprint: "native-a", NativeStart: p.Start, NativeState: "firing", State: "complete", Disposition: "created", HistoryID: "history-a", ObservedAt: p.Start.Add(time.Second), LifecycleSeq: 1, EpisodeRef: historyqual.EpisodeRef{Authority: "a", Episode: "e", Generation: 1, Variant: 1}}
	terminal := first
	terminal.ID = "receipt-b"
	terminal.CallbackID = "callback-b"
	terminal.NativeState = "resolved"
	terminal.LifecycleSeq = 2
	terminal.Disposition = "guarded"
	terminal.HistoryID = ""
	terminal.ObservedAt = p.Start.Add(11 * time.Second)
	next := first
	next.ID = "receipt-c"
	next.CallbackID = "callback-c"
	next.NativeStart = p.Start.Add(15 * time.Second)
	next.Disposition = "updated"
	next.ObservedAt = p.Start.Add(16 * time.Second)
	if historyqual.ProveSmoke(p, []historyqual.Receipt{first, terminal, next}) != nil {
		t.Fatal("actual distinct pair rejected")
	}
	if historyqual.ProveSmoke(p, []historyqual.Receipt{first, next}) == nil {
		t.Fatal("missing terminal predecessor accepted")
	}
	next.NativeStart = first.NativeStart
	if historyqual.ProveSmoke(p, []historyqual.Receipt{first, terminal, next}) == nil {
		t.Fatal("coalesced source counted as fresh")
	}
	first.State = "pending"
	if historyqual.ProveSmoke(p, []historyqual.Receipt{first, terminal}) == nil {
		t.Fatal("pending receipt counted as completed")
	}
}

// AC-2: old per-clear storage is a behavioral FAIL, whereas absent receipt facts
// are INCONCLUSIVE; neither is hidden behind a successful source send.
func TestCompatibleOracleSeparatesBaselineGrowthFromMissingEvidence(t *testing.T) {
	p, _ := historyqual.Compile("run419", "lab", time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC), 2, 15, 10)
	source := p.Events[0].Request(p).Labels["oscar_test_event_id"]
	snapshot := historyqual.Snapshot{RunID: p.RunID, Target: p.Target, SchemaClearSegments: true,
		Receipts: []historyqual.Receipt{
			{ID: "a", CallbackID: "ca", Source: source, NativeFingerprint: "fp", NativeStart: p.Start, NativeState: "firing", State: "complete", Disposition: "created", HistoryID: "h"},
			{ID: "b", CallbackID: "cb", Source: source, NativeFingerprint: "fp", NativeStart: p.Start.Add(15 * time.Second), NativeState: "firing", State: "complete", Disposition: "updated", HistoryID: "h"},
		},
		Histories: []historyqual.History{{ID: "h", Source: source, Fingerprint: "history-fp", Status: "resolved", Clear: true, DistinctCount: 2, First: p.Start, Last: p.Start.Add(15 * time.Second), Uptime: "2500"}},
		Pairs:     []historyqual.Pair{{HistoryID: "h", Fingerprint: "fp", Start: p.Start}, {HistoryID: "h", Fingerprint: "fp", Start: p.Start.Add(15 * time.Second)}},
	}
	if got := historyqual.AssessCase(p, "compatible", snapshot); got.Verdict != "PASS" {
		t.Fatal(got)
	}
	baseline := snapshot
	baseline.SchemaClearSegments = false
	baseline.Histories = append([]historyqual.History{}, snapshot.Histories...)
	baseline.Histories = append(baseline.Histories, historyqual.History{ID: "h2", Source: source, Fingerprint: "history-fp", Status: "resolved", Clear: true})
	if got := historyqual.AssessCase(p, "compatible", baseline); got.Verdict != "FAIL" {
		t.Fatal("baseline row growth not exposed", got)
	}
	snapshot.Receipts = snapshot.Receipts[:1]
	if got := historyqual.AssessCase(p, "compatible", snapshot); got.Verdict != "INCONCLUSIVE" {
		t.Fatal("missing receipt falsely passed", got)
	}
}

func TestCompatibleOracleRequiresSameHistoryLinkAndLatestDeviceClock(t *testing.T) {
	p, _ := historyqual.Compile("run419", "lab", time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC), 2, 15, 10)
	source := p.Events[0].Request(p).Labels["oscar_test_event_id"]
	s := historyqual.Snapshot{RunID: p.RunID, Target: p.Target, SchemaClearSegments: true,
		Receipts: []historyqual.Receipt{
			{ID: "a", CallbackID: "ca", Source: source, NativeFingerprint: "fp", NativeStart: p.Start, NativeState: "firing", State: "complete", Disposition: "created", HistoryID: "h"},
			{ID: "b", CallbackID: "cb", Source: source, NativeFingerprint: "fp", NativeStart: p.Start.Add(15 * time.Second), NativeState: "firing", State: "complete", Disposition: "updated", HistoryID: "missing-h"}},
		Histories: []historyqual.History{{ID: "h", Source: source, Status: "resolved", Clear: true, DistinctCount: 2, First: p.Start, Last: p.Start.Add(15 * time.Second), Uptime: "2500"}},
		Pairs:     []historyqual.Pair{{HistoryID: "h", Fingerprint: "fp", Start: p.Start}, {HistoryID: "missing-h", Fingerprint: "fp", Start: p.Start.Add(15 * time.Second)}}}
	if got := historyqual.AssessCase(p, "compatible", s); got.Verdict == "PASS" {
		t.Fatal("unobserved History target accepted", got)
	}
	s.Receipts[1].HistoryID = "h"
	s.Pairs[1].HistoryID = "h"
	s.Histories[0].Uptime = "1000"
	if got := historyqual.AssessCase(p, "compatible", s); got.Verdict != "FAIL" {
		t.Fatal("stale device clock not rejected", got)
	}
}

func TestSmokeKeepsFirstObservedCompletionAcrossRepeatedPolls(t *testing.T) {
	p, _ := historyqual.Compile("run419", "lab", time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC), 2, 15, 10)
	source := p.Events[0].Request(p).Labels["oscar_test_event_id"]
	first := historyqual.Receipt{ID: "a", CallbackID: "ca", Source: source, NativeFingerprint: "fp", NativeStart: p.Start, NativeState: "firing", State: "complete", Disposition: "created", HistoryID: "h", ObservedAt: p.Start.Add(time.Second), LifecycleSeq: 1, EpisodeRef: historyqual.EpisodeRef{Authority: "a", Episode: "e", Generation: 1, Variant: 1}}
	terminal := first
	terminal.ID = "b"
	terminal.CallbackID = "cb"
	terminal.NativeState = "resolved"
	terminal.LifecycleSeq = 2
	terminal.ObservedAt = p.Start.Add(11 * time.Second)
	next := first
	next.ID = "c"
	next.CallbackID = "cc"
	next.NativeStart = p.Start.Add(15 * time.Second)
	next.ObservedAt = p.Start.Add(16 * time.Second)
	late := first
	late.ID = "d"
	late.CallbackID = "cd"
	late.ObservedAt = p.Start.Add(30 * time.Second)
	if err := historyqual.ProveSmoke(p, []historyqual.Receipt{first, terminal, next, late}); err != nil {
		t.Fatal(err)
	}
}

func TestCompatibleOracleRejectsUnexpectedCommittedNativePair(t *testing.T) {
	p, _ := historyqual.Compile("run419", "lab", time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC), 2, 15, 10)
	source := p.Events[0].Request(p).Labels["oscar_test_event_id"]
	s := historyqual.Snapshot{RunID: p.RunID, Target: p.Target, SchemaClearSegments: true, Histories: []historyqual.History{{ID: "h", Source: source, Status: "resolved", Clear: true, DistinctCount: 2, First: p.Start, Last: p.Start.Add(15 * time.Second), Uptime: "2500"}}}
	for i, offset := range []int{0, 15, 30} {
		s.Receipts = append(s.Receipts, historyqual.Receipt{ID: fmt.Sprint(i), CallbackID: fmt.Sprint("c", i), Source: source, NativeFingerprint: "fp", NativeStart: p.Start.Add(time.Duration(offset) * time.Second), NativeState: "firing", State: "complete", Disposition: "updated", HistoryID: "h"})
		s.Pairs = append(s.Pairs, historyqual.Pair{HistoryID: "h", Fingerprint: "fp", Start: p.Start.Add(time.Duration(offset) * time.Second)})
	}
	if got := historyqual.AssessCase(p, "compatible", s); got.Verdict == "PASS" {
		t.Fatal("unexpected admitted pair passed", got)
	}
	s.Receipts = s.Receipts[:2]
	if got := historyqual.AssessCase(p, "compatible", s); got.Verdict == "PASS" {
		t.Fatal("unexpected stored pair passed", got)
	}
}

func TestSmokeSamePollRequiresVerifiedNativeLifecycleOrdering(t *testing.T) {
	p, _ := historyqual.Compile("run419", "lab", time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC), 2, 15, 10)
	source := p.Events[0].Request(p).Labels["oscar_test_event_id"]
	ref := historyqual.EpisodeRef{Authority: "authority", Episode: "episode", Generation: 1, Variant: 1}
	first := historyqual.Receipt{ID: "a", CallbackID: "ca", Source: source, NativeFingerprint: "fp", NativeStart: p.Start, NativeState: "firing", State: "complete", Disposition: "created", HistoryID: "h", ObservedAt: p.Start.Add(time.Second), LifecycleSeq: 1, EpisodeRef: ref}
	terminal := first
	terminal.ID = "b"
	terminal.CallbackID = "cb"
	terminal.NativeState = "resolved"
	terminal.LifecycleSeq = 2
	terminal.LifecycleSeq = 2
	next := first
	next.ID = "c"
	next.CallbackID = "cc"
	next.NativeStart = p.Start.Add(15 * time.Second)
	next.ObservedAt = p.Start.Add(16 * time.Second)
	if err := historyqual.ProveSmoke(p, []historyqual.Receipt{first, terminal, next}); err != nil {
		t.Fatal(err)
	}
	for _, seq := range []uint64{0, 1} {
		terminal.LifecycleSeq = seq
		if historyqual.ProveSmoke(p, []historyqual.Receipt{first, terminal, next}) == nil {
			t.Fatal("invalid sequence accepted", seq)
		}
	}
	terminal.LifecycleSeq = 2
	terminal.EpisodeRef.Generation = 2
	if historyqual.ProveSmoke(p, []historyqual.Receipt{first, terminal, next}) == nil {
		t.Fatal("cross-generation ordering accepted")
	}
	terminal.EpisodeRef = ref
	terminal.ObservedAt = p.Start.Add(16 * time.Second)
	next.ObservedAt = p.Start.Add(17 * time.Second)
	if historyqual.ProveSmoke(p, []historyqual.Receipt{first, terminal, next}) == nil {
		t.Fatal("predecessor terminal observed after next offer accepted")
	}
}

func TestGuardedTimeoutOracleRequiresCompletedNullHistoryOutcome(t *testing.T) {
	p, _ := historyqual.Compile("run419", "lab", time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC), 2, 15, 10)
	for _, name := range []string{"guarded-trap", "guarded-manual"} {
		t.Run(name, func(t *testing.T) {
			s := historyqual.Snapshot{RunID: p.RunID, Target: p.Target}
			for _, e := range p.Events {
				if e.Case != name {
					continue
				}
				req := e.Request(p)
				id := e.ID
				s.Receipts = append(s.Receipts, historyqual.Receipt{ID: id + "-f", CallbackID: id + "-cf", Source: req.Labels["oscar_test_event_id"], NativeFingerprint: "fp", NativeStart: req.StartsAt, NativeState: "firing", State: "complete", Disposition: "updated", HistoryID: "h"}, historyqual.Receipt{ID: id + "-r", CallbackID: id + "-cr", Source: req.Labels["oscar_test_event_id"], NativeFingerprint: "fp", NativeStart: req.StartsAt, NativeState: "resolved", State: "complete", Disposition: "guarded"})
				s.Pairs = append(s.Pairs, historyqual.Pair{HistoryID: "h", Fingerprint: "fp", Start: req.StartsAt})
				if len(s.Histories) == 0 {
					s.Histories = []historyqual.History{{ID: "h", Source: req.Labels["oscar_test_event_id"], Fingerprint: "hf", Status: "firing"}}
				}
			}
			if got := historyqual.AssessCase(p, name, s); got.Verdict != "PASS" {
				t.Fatal(got)
			}
			s.Receipts[1].State = "pending"
			if got := historyqual.AssessCase(p, name, s); got.Verdict != "INCONCLUSIVE" {
				t.Fatal("pending timeout accepted", got)
			}
			s.Receipts[1].State = "complete"
			s.Histories[0].Status = "resolved"
			if got := historyqual.AssessCase(p, name, s); got.Verdict != "FAIL" {
				t.Fatal("timeout cleared guarded History", got)
			}
		})
	}
}

func TestDelayedProblemOraclePreservesRealRefire(t *testing.T) {
	p, _ := historyqual.Compile("run419", "lab", time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC), 2, 15, 10)
	s := historyqual.Snapshot{RunID: p.RunID, Target: p.Target, SchemaClearSegments: true}
	index := 0
	for _, e := range p.Events {
		if e.Case != "delayed" {
			continue
		}
		req := e.Request(p)
		id := fmt.Sprint("h", index)
		fp := e.Source + "-fp"
		h := historyqual.History{ID: id, Source: req.Labels["oscar_test_event_id"], Fingerprint: fp, Status: "firing", First: req.StartsAt, Last: req.StartsAt, Uptime: fmt.Sprint(*e.Uptime)}
		if index == 0 {
			h.Status = "resolved"
			h.Clear = true
			h.DistinctCount = 1
			h.ResolutionSource = "self_clear"
		}
		if index == 1 {
			h.Status = "resolved"
			h.ResolutionSource = "trap_correlation_late"
		}
		s.Histories = append(s.Histories, h)
		s.Receipts = append(s.Receipts, historyqual.Receipt{ID: id + "-r", CallbackID: id + "-c", Source: h.Source, NativeFingerprint: fp, NativeStart: req.StartsAt, NativeState: "firing", State: "complete", Disposition: "created", HistoryID: id})
		if index != 1 {
			s.Pairs = append(s.Pairs, historyqual.Pair{HistoryID: id, Fingerprint: fp, Start: req.StartsAt})
		}
		index++
	}
	if got := historyqual.AssessCase(p, "delayed", s); got.Verdict != "PASS" {
		t.Fatal(got)
	}
	s.Pairs = append(s.Pairs, historyqual.Pair{HistoryID: s.Histories[1].ID, Fingerprint: s.Receipts[1].NativeFingerprint, Start: s.Receipts[1].NativeStart})
	if got := historyqual.AssessCase(p, "delayed", s); got.Verdict != "FAIL" {
		t.Fatal("born-cleared problem incorrectly retained occurrence pair", got)
	}
	s.Pairs = s.Pairs[:len(s.Pairs)-1]
	s.Histories[2].Status = "resolved"
	if got := historyqual.AssessCase(p, "delayed", s); got.Verdict != "FAIL" {
		t.Fatal("genuine refire incorrectly resolved", got)
	}
	s.Histories[2].Status = "firing"
	s.Histories[1].ResolutionSource = "manual"
	if got := historyqual.AssessCase(p, "delayed", s); got.Verdict != "FAIL" {
		t.Fatal("manual cleanup substituted for late pairing", got)
	}
	s.Histories[1].ResolutionSource = "trap_correlation_late"
	s.Histories[1].Uptime = ""
	if got := historyqual.AssessCase(p, "delayed", s); got.Verdict == "PASS" {
		t.Fatal("missing problem device clock accepted", got)
	}
	s.Histories[1].Uptime = "900"
	for i := range s.Histories {
		s.Histories[i].Fingerprint = "same"
	}
	for i := range s.Receipts {
		s.Receipts[i].NativeFingerprint = "same"
	}
	for i := range s.Pairs {
		s.Pairs[i].Fingerprint = "same"
	}
	if got := historyqual.AssessCase(p, "delayed", s); got.Verdict == "PASS" {
		t.Fatal("clear and problem identity collision accepted", got)
	}
}

func TestSegmentBoundariesPreserveRebootInterruptionAndUnknownClock(t *testing.T) {
	p, _ := historyqual.Compile("run419", "lab", time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC), 2, 15, 10)
	cases := []struct {
		name     string
		groups   []int
		resolved map[int]string
	}{
		{"reboot", []int{0, 1, 2, 3}, map[int]string{2: "trap_correlation_late"}},
		{"interrupted", []int{0, 1, 2}, map[int]string{1: "trap_correlation_late"}},
		{"older-clear", []int{0, 1}, nil},
		{"unknown-clock", []int{0, 0, 1}, nil},
		{"equal-clock", []int{0, 0}, nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := historyqual.Snapshot{RunID: p.RunID, Target: p.Target, SchemaClearSegments: true}
			histories := map[int]int{}
			i := 0
			for _, e := range p.Events {
				if e.Case != tc.name {
					continue
				}
				g := tc.groups[i]
				req := e.Request(p)
				id := fmt.Sprint("h", g)
				source := req.Labels["oscar_test_event_id"]
				fp := e.Source + "-fp"
				hindex, exists := histories[g]
				if !exists {
					hindex = len(s.Histories)
					histories[g] = hindex
					s.Histories = append(s.Histories, historyqual.History{ID: id, Source: source, Fingerprint: fp, First: req.StartsAt, Status: "firing"})
				}
				h := &s.Histories[hindex]
				h.Last = req.StartsAt
				if e.Uptime != nil {
					h.Uptime = fmt.Sprint(*e.Uptime)
				}
				if e.Clear {
					h.Clear = true
					h.Status = "resolved"
					h.DistinctCount++
					h.ResolutionSource = "self_clear"
				} else if reason := tc.resolved[g]; reason != "" {
					h.Status = "resolved"
					h.ResolutionSource = reason
				}
				s.Receipts = append(s.Receipts, historyqual.Receipt{ID: e.ID, CallbackID: e.ID + "-c", Source: source, NativeFingerprint: fp, NativeStart: req.StartsAt, NativeState: "firing", State: "complete", Disposition: "updated", HistoryID: id})
				if !(tc.name == "reboot" && g == 2) {
					s.Pairs = append(s.Pairs, historyqual.Pair{HistoryID: id, Fingerprint: fp, Start: req.StartsAt})
				}
				i++
			}
			if got := historyqual.AssessCase(p, tc.name, s); got.Verdict != "PASS" {
				t.Fatal(got)
			}
			s.Histories = s.Histories[:len(s.Histories)-1]
			if got := historyqual.AssessCase(p, tc.name, s); got.Verdict == "PASS" {
				t.Fatal("missing boundary evidence passed", got)
			}
		})
	}
}

func TestEchoOracleNeedsActualDispositionAndUnchangedCheckpoint(t *testing.T) {
	p, _ := historyqual.Compile("run419", "lab", time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC), 2, 15, 10)
	for _, name := range []string{"receipt-echo", "stale-echo"} {
		t.Run(name, func(t *testing.T) {
			var event historyqual.Event
			for _, e := range p.Events {
				if e.Case == name {
					event = e
					break
				}
			}
			req := event.Request(p)
			source := req.Labels["oscar_test_event_id"]
			h := historyqual.History{ID: "h", Source: source, Fingerprint: "hf", Status: "resolved", Clear: event.Clear, DistinctCount: 1, First: req.StartsAt, Last: req.StartsAt}
			firing := historyqual.Receipt{ID: "f", CallbackID: "cf", Source: source, NativeFingerprint: "fp", NativeStart: req.StartsAt, NativeState: "firing", State: "complete", Disposition: "created", HistoryID: "h"}
			before := historyqual.Snapshot{RunID: p.RunID, Target: p.Target, SchemaClearSegments: true, Histories: []historyqual.History{h}, Receipts: []historyqual.Receipt{firing}}
			before.Pairs = []historyqual.Pair{{HistoryID: "h", Fingerprint: "fp", Start: req.StartsAt}}
			if name == "stale-echo" {
				before.Histories[0].ResolutionSource = "trap_correlation_late"
				for _, e := range p.Events {
					if e.Case == name && e.Clear {
						clear := e.Request(p)
						before.Histories = append(before.Histories, historyqual.History{ID: "hc", Source: clear.Labels["oscar_test_event_id"], Fingerprint: "clear-hf", Status: "resolved", Clear: true, DistinctCount: 1, First: clear.StartsAt, Last: clear.StartsAt})
						before.Receipts = append(before.Receipts, historyqual.Receipt{ID: "clear", CallbackID: "cclear", Source: clear.Labels["oscar_test_event_id"], NativeFingerprint: "clear-fp", NativeStart: clear.StartsAt, NativeState: "firing", State: "complete", Disposition: "created", HistoryID: "hc"})
						before.Pairs = append(before.Pairs, historyqual.Pair{HistoryID: "hc", Fingerprint: "clear-fp", Start: clear.StartsAt})
					}
				}
			}
			after := before
			after.Histories = append([]historyqual.History{}, before.Histories...)
			echo := firing
			echo.ID = "echo"
			echo.CallbackID = "cecho"
			echo.HistoryID = ""
			echo.Disposition = "receipt_echo_guarded"
			if name == "stale-echo" {
				echo.Disposition = "stale_echo_guarded"
			}
			after.Receipts = append(append([]historyqual.Receipt{}, before.Receipts...), echo)
			if got := historyqual.AssessEcho(p, name, before, after); got.Verdict != "PASS" {
				t.Fatal(got)
			}
			after.Receipts = after.Receipts[:len(before.Receipts)]
			if got := historyqual.AssessEcho(p, name, before, after); got.Verdict != "INCONCLUSIVE" {
				t.Fatal("unobserved echo branch passed", got)
			}
			after.Receipts = append(after.Receipts, echo)
			after.Histories[0].DistinctCount++
			if got := historyqual.AssessEcho(p, name, before, after); got.Verdict != "FAIL" {
				t.Fatal("echo changed immutable checkpoint", got)
			}
		})
	}
}
