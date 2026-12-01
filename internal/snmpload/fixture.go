package snmpload

import (
	"fmt"
	"github.com/google/uuid"
)

// FixtureManifest names only rows created and observed by this run.
type FixtureManifest struct {
	RunID      string       `json:"runId"`
	TargetHost string       `json:"targetHost"`
	Controls   []FixtureRow `json:"controls"`
	Rows       []FixtureRow `json:"rows"`
}
type FixtureRow struct {
	AlertName   string `json:"alertName"`
	AlertKey    string `json:"alertKey"`
	HistoryID   string `json:"historyId"`
	Fingerprint string `json:"fingerprint"`
	Token       string `json:"token"`
}
type FixtureEvidence struct {
	ResolvedRows       []FixtureCount `json:"resolvedRows"`
	RunID              string         `json:"runId"`
	TargetHost         string         `json:"targetHost"`
	Rows               []FixtureCount `json:"rows"`
	BackgroundReceipts int            `json:"backgroundReceipts"`
}
type FixtureCount struct {
	HistoryID string `json:"historyId"`
	Receipts  int    `json:"receipts"`
}

func (m FixtureManifest) ValidateEvidence(e FixtureEvidence) error {
	if m.RunID != e.RunID || m.TargetHost != e.TargetHost || len(m.Rows) == 0 || len(m.Rows) != len(e.Rows) || len(m.Rows) != len(e.ResolvedRows) {
		return fmt.Errorf("fixture evidence must match this run, target and exact hot History population")
	}
	expected := map[string]bool{}
	for _, r := range m.Rows {
		expected[r.HistoryID] = true
	}
	for _, r := range e.Rows {
		if !expected[r.HistoryID] || r.Receipts < 55000 {
			return fmt.Errorf("each hot History row requires at least 55000 receipts; foreign or duplicate IDs refused")
		}
		delete(expected, r.HistoryID)
	}
	for _, r := range m.Rows {
		expected[ResolvedFixtureID(m.RunID, r.HistoryID)] = true
	}
	for _, r := range e.ResolvedRows {
		if !expected[r.HistoryID] || r.Receipts < 55000 {
			return fmt.Errorf("resolved predecessors require exact IDs and at least 55000 receipts")
		}
		delete(expected, r.HistoryID)
	}
	return nil
}

func ResolvedFixtureID(runID, historyID string) string {
	return uuid.NewSHA1(uuid.NameSpaceURL, []byte("corrtest/OSC-409/"+runID+"/"+historyID+"/predecessor")).String()
}

// PinHistory refuses testing a replacement row that lacks the seeded receipts.
func PinHistory(before, after []Observation, state string) error {
	if len(before) != len(after) {
		return fmt.Errorf("owned History population changed")
	}
	for i, b := range before {
		a := after[i]
		if b.Fingerprint == "" || b.NativeFingerprint == "" || a.HistoryID == "" || a.HistoryID != b.HistoryID || a.Fingerprint != b.Fingerprint || a.NativeFingerprint != b.NativeFingerprint || a.State != state {
			return fmt.Errorf("owned History identity or lifecycle changed at fixture %d", i)
		}
	}
	return nil
}
