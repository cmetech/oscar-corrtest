package snmpload_test

import (
	"github.com/cmetech/oscar-corrtest/internal/snmpload"
	"reflect"
	"testing"
)

func TestHotRepeatsKeepFixedIdentitiesAndControlsForSixHours(t *testing.T) {
	for _, keys := range []int{1, 10, 100} {
		o := snmpload.Options{Port: 162, Profile: "dhcp-limit", Workload: "hot-repeats", HotKeys: keys, Rate: 5, Duration: 21600, ClearDelay: 1, DrainTimeout: 30}
		p, err := snmpload.Compile("crt_hot", o)
		if err != nil {
			t.Fatal(err)
		}
		if len(p.Episodes) != keys+10 || p.OfferPackets != 108000 {
			t.Fatalf("wrong fixed population: %d", len(p.Episodes))
		}
		counts := map[int]int{}
		last := int64(-200)
		for i, v := range p.Packets {
			if v.AtMillis-last < 200 {
				t.Fatal("rate budget exceeded")
			}
			last = v.AtMillis
			if i < p.OfferPackets {
				if v.Kind != "repeat" {
					t.Fatal("new identity during hold")
				}
				counts[v.Episode]++
			} else if v.Kind != "clear" {
				t.Fatal("missing cleanup")
			}
		}
		for i := range p.Episodes {
			if counts[i] < 2 {
				t.Fatal("identity not sustained")
			}
		}
		q, _ := snmpload.Compile("crt_hot", o)
		if !reflect.DeepEqual(p, q) {
			t.Fatal("not deterministic")
		}
	}
}

func TestHotRepeatsBoundsAndLegacyIsolation(t *testing.T) {
	good := snmpload.Options{Port: 162, Profile: "mixed", Workload: "hot-repeats", HotKeys: 10, Rate: 5, Duration: 300, ClearDelay: 1, DrainTimeout: 30}
	for _, mutate := range []func(*snmpload.Options){func(o *snmpload.Options) { o.HotKeys = 2 }, func(o *snmpload.Options) { o.Duration = 21601 }, func(o *snmpload.Options) { o.Workload = "unknown" }, func(o *snmpload.Options) { o.Duration = 10 }, func(o *snmpload.Options) { o.Workload = "" }} {
		o := good
		mutate(&o)
		if o.Validate() == nil {
			t.Fatalf("accepted %+v", o)
		}
	}
}

func TestFixtureEvidenceRejectsWrongPopulationAndUnagedRows(t *testing.T) {
	m := snmpload.FixtureManifest{RunID: "crt_hot", TargetHost: "lab", Rows: []snmpload.FixtureRow{{HistoryID: "a", Fingerprint: "fp", Token: "ct-crt_hot-0"}}}
	good := snmpload.FixtureEvidence{RunID: "crt_hot", TargetHost: "lab", Rows: []snmpload.FixtureCount{{HistoryID: "a", Receipts: 55000}}}
	good.ResolvedRows = []snmpload.FixtureCount{{HistoryID: snmpload.ResolvedFixtureID("crt_hot", "a"), Receipts: 55000}}
	if err := m.ValidateEvidence(good); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []snmpload.FixtureEvidence{{RunID: "wrong", TargetHost: "lab", Rows: good.Rows}, {RunID: "crt_hot", TargetHost: "other", Rows: good.Rows}, {RunID: "crt_hot", TargetHost: "lab"}, {RunID: "crt_hot", TargetHost: "lab", Rows: []snmpload.FixtureCount{{HistoryID: "a", Receipts: 54999}}}, {RunID: "crt_hot", TargetHost: "lab", Rows: []snmpload.FixtureCount{{HistoryID: "b", Receipts: 55000}}}, {RunID: "crt_hot", TargetHost: "lab", Rows: append(good.Rows, good.Rows...)}} {
		if m.ValidateEvidence(bad) == nil {
			t.Fatal("accepted wrong or insufficient fixture")
		}
	}
}

func TestPinningRejectsReplacedHistoryAfterOperatorPause(t *testing.T) {
	before := []snmpload.Observation{{HistoryID: "aged", Fingerprint: "fp", State: "firing", NativeFingerprint: "native"}}
	after := append([]snmpload.Observation{}, before...)
	if err := snmpload.PinHistory(before, after, "firing"); err != nil {
		t.Fatal(err)
	}
	for _, mutate := range []func(*snmpload.Observation){func(o *snmpload.Observation) { o.HistoryID = "new-unaged" }, func(o *snmpload.Observation) { o.Fingerprint = "other" }, func(o *snmpload.Observation) { o.NativeFingerprint = "other" }, func(o *snmpload.Observation) { o.State = "resolved" }} {
		next := append([]snmpload.Observation{}, before...)
		mutate(&next[0])
		if snmpload.PinHistory(before, next, "firing") == nil {
			t.Fatal("identity drift admitted")
		}
	}
}
