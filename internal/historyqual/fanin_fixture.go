package historyqual

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"time"
)

const fixtureManifestFormat = "corrtest-fanin-fixture-v1"
const fixtureCompletionFormat = "corrtest-fanin-fixture-completion-v1"
const fixtureDepth = 55000

var fixtureHistoryID = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

type FixturePolicy struct {
	PublicationID string   `json:"publication_id"`
	Generation    int64    `json:"generation"`
	ServingMode   string   `json:"serving_mode"`
	Mode          string   `json:"mode"`
	UsedFields    []string `json:"used_fields"`
}
type FixtureCalibration struct {
	Severity          string     `json:"severity"`
	ReceiptID         string     `json:"receiptId"`
	DeliveryID        string     `json:"deliveryId"`
	CallbackID        string     `json:"callbackId"`
	RequestDigest     string     `json:"requestDigest"`
	NativeFingerprint string     `json:"nativeFingerprint"`
	NativeStart       time.Time  `json:"nativeStart"`
	EpisodeRef        EpisodeRef `json:"episodeRef"`
}
type FixturePin struct {
	HistoryID   string               `json:"historyId"`
	Fingerprint string               `json:"fingerprint"`
	Source      string               `json:"source"`
	AlertName   string               `json:"alertName"`
	Calibration []FixtureCalibration `json:"calibration"`
}
type FixtureManifest struct {
	Format             string        `json:"format"`
	RunID              string        `json:"runId"`
	Target             string        `json:"target"`
	PlanDigest         string        `json:"planDigest"`
	HoldStart          time.Time     `json:"holdStart"`
	CompletionDeadline time.Time     `json:"completionDeadline"`
	MeasuredStart      time.Time     `json:"measuredStart"`
	Database           DatabaseInfo  `json:"database"`
	Policy             FixturePolicy `json:"policy"`
	Rows               []FixturePin  `json:"rows"`
}
type FixtureDepthRow struct {
	HistoryID        string    `json:"historyId"`
	Fingerprint      string    `json:"fingerprint"`
	Source           string    `json:"source"`
	FixtureDigest    string    `json:"fixtureDigest"`
	FixtureReceipts  int64     `json:"fixtureReceipts"`
	OrdinaryReceipts int64     `json:"ordinaryReceipts"`
	OldestFixtureAt  time.Time `json:"oldestFixtureAt"`
	NewestFixtureAt  time.Time `json:"newestFixtureAt"`
}
type FixtureCompletion struct {
	Format                    string            `json:"format"`
	RunID                     string            `json:"runId"`
	Target                    string            `json:"target"`
	PlanDigest                string            `json:"planDigest"`
	ManifestDigest            string            `json:"manifestDigest"`
	MeasuredStart             time.Time         `json:"measuredStart"`
	Database                  DatabaseInfo      `json:"database"`
	ResumeVerifiedAt          time.Time         `json:"resumeVerifiedAt"`
	QueryStartedAt            time.Time         `json:"queryStartedAt"`
	QueryCompletedAt          time.Time         `json:"queryCompletedAt"`
	CapturedAt                time.Time         `json:"capturedAt"`
	QueryMillis               int64             `json:"queryMillis"`
	WritersRunning            bool              `json:"writersRunning"`
	RouteReady                bool              `json:"routeReady"`
	EnvironmentDigest         string            `json:"environmentDigest"`
	EnvironmentBaselineDigest string            `json:"environmentBaselineDigest"`
	SeedProofDigest           string            `json:"seedProofDigest"`
	DepthEvidence             string            `json:"depthEvidence"`
	Rows                      []FixtureDepthRow `json:"rows"`
}

func documentDigest(v any) string {
	raw, _ := json.Marshal(v)
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}
func fixtureRowDigest(plan, history string) string {
	sum := sha256.Sum256([]byte("corrtest/OSC-419/fanin/" + plan + "/" + history))
	return hex.EncodeToString(sum[:])
}

// BuildFanInFixtureManifest pins only proved open rows after all calibration
// native episodes are terminal. It grants no write or admission authority.
func BuildFanInFixtureManifest(p Plan, s Snapshot) (FixtureManifest, error) {
	m := FixtureManifest{}
	if p.FixtureHoldSeconds != 900 || s.Database.Host == "" || s.Database.ServerID == "" || validateSnapshot(p, s) != nil || ProveFanInRound(p, s, 1) != nil {
		return m, fmt.Errorf("aged fixture requires complete calibration")
	}
	measured := fanInMeasuredStart(p)
	m = FixtureManifest{Format: fixtureManifestFormat, RunID: p.RunID, Target: p.Target, PlanDigest: planDigest(p), HoldStart: p.Start.Add(30 * time.Second), CompletionDeadline: measured.Add(-15 * time.Second), MeasuredStart: measured, Database: s.Database, Rows: []FixturePin{}}
	positions := map[string]int{}
	for _, e := range p.Events {
		if fanInEventRound(p, e) != 1 {
			continue
		}
		r, err := fanInFiring(p, e, s.Receipts)
		if err != nil {
			return FixtureManifest{}, err
		}
		if !fixtureHistoryID.MatchString(r.HistoryID) {
			return FixtureManifest{}, fmt.Errorf("fixture History ID must be canonical UUID")
		}
		var policy fanInPolicy
		if json.Unmarshal(r.Proof.FanIn.Decision, &policy) != nil {
			return FixtureManifest{}, fmt.Errorf("missing fixture policy")
		}
		m.Policy = FixturePolicy{policy.Publication, policy.Generation, policy.Serving, policy.Mode, policy.Fields}
		index, ok := positions[e.Case]
		if !ok {
			index = len(m.Rows)
			positions[e.Case] = index
			m.Rows = append(m.Rows, FixturePin{HistoryID: r.HistoryID, Fingerprint: r.Proof.FanIn.CommandFingerprint, Source: r.Source, AlertName: e.Request(p).Labels["alertname"], Calibration: []FixtureCalibration{}})
		}
		m.Rows[index].Calibration = append(m.Rows[index].Calibration, FixtureCalibration{e.Severity, r.ID, r.Proof.DeliveryID, r.CallbackID, r.Proof.FanIn.ReceiptDigest, r.NativeFingerprint, r.NativeStart, r.EpisodeRef})
	}
	if len(m.Rows) != p.FanInKeys {
		return FixtureManifest{}, fmt.Errorf("incomplete fixture pin set")
	}
	return m, nil
}

func ValidateFanInFixtureCompletion(p Plan, m FixtureManifest, c FixtureCompletion, s Snapshot, now time.Time) error {
	bad := func() error { return fmt.Errorf("fixture completion is missing, stale, foreign or incomplete") }
	if p.Validate() != nil || p.FixtureHoldSeconds != 900 || m.Format != fixtureManifestFormat || m.PlanDigest != planDigest(p) || m.RunID != p.RunID || m.Target != p.Target || !m.MeasuredStart.Equal(fanInMeasuredStart(p)) || !m.HoldStart.Equal(p.Start.Add(30*time.Second)) || !m.CompletionDeadline.Equal(m.MeasuredStart.Add(-15*time.Second)) {
		return bad()
	}
	if c.Format != fixtureCompletionFormat || c.RunID != p.RunID || c.Target != p.Target || c.PlanDigest != m.PlanDigest || c.ManifestDigest != documentDigest(m) || !c.MeasuredStart.Equal(m.MeasuredStart) || !c.WritersRunning || !c.RouteReady || c.DepthEvidence != "OPERATOR_VERIFIED_DEPTH" {
		return bad()
	}
	if !receiptDigestPattern.MatchString(c.EnvironmentDigest) || !receiptDigestPattern.MatchString(c.EnvironmentBaselineDigest) || !receiptDigestPattern.MatchString(c.SeedProofDigest) {
		return bad()
	}
	if c.ResumeVerifiedAt.Before(m.HoldStart) || c.QueryStartedAt.Before(c.ResumeVerifiedAt) || c.QueryCompletedAt.Before(c.QueryStartedAt) || c.CapturedAt.Before(c.QueryCompletedAt) || c.CapturedAt.After(m.CompletionDeadline) || c.CapturedAt.After(now) || !now.Before(m.MeasuredStart) || now.Before(m.CompletionDeadline) {
		return bad()
	}
	duration := c.QueryCompletedAt.Sub(c.QueryStartedAt)
	difference := duration.Milliseconds() - c.QueryMillis
	if difference < 0 {
		difference = -difference
	}
	if c.QueryMillis < 0 || c.QueryMillis > 120000 || duration > 120*time.Second || difference > 1000 || c.QueryCompletedAt.Before(m.CompletionDeadline.Add(-60*time.Second)) || c.CapturedAt.Sub(c.QueryCompletedAt) > 30*time.Second {
		return bad()
	}
	if c.Database.ServerTime.Before(c.QueryStartedAt.Add(-2*time.Second)) || c.Database.ServerTime.After(c.QueryCompletedAt.Add(2*time.Second)) || !SameDatabaseBoot(m.Database, c.Database) || !SameDatabaseBoot(c.Database, s.Database) || !s.CollectedAt.Before(m.MeasuredStart) || s.CollectedAt.Before(c.QueryCompletedAt) {
		return bad()
	}
	if validateSnapshot(p, s) != nil || ProveFanInRound(p, s, 1) != nil {
		return bad()
	}
	current, err := BuildFanInFixtureManifest(p, s)
	if err != nil || !reflect.DeepEqual(current.Rows, m.Rows) || !reflect.DeepEqual(current.Policy, m.Policy) {
		return bad()
	}
	if len(c.Rows) != len(m.Rows) {
		return bad()
	}
	rows := map[string]FixtureDepthRow{}
	for _, r := range c.Rows {
		if _, exists := rows[r.HistoryID]; exists {
			return bad()
		}
		rows[r.HistoryID] = r
	}
	for _, pin := range m.Rows {
		row, ok := rows[pin.HistoryID]
		if !ok || row.Fingerprint != pin.Fingerprint || row.Source != pin.Source || row.FixtureDigest != fixtureRowDigest(m.PlanDigest, pin.HistoryID) || row.FixtureReceipts != fixtureDepth {
			return bad()
		}
		real := int64(0)
		for _, r := range s.Receipts {
			if r.HistoryID == pin.HistoryID && r.State == "complete" {
				real++
			}
		}
		if row.OrdinaryReceipts < fixtureDepth+real || row.OldestFixtureAt.IsZero() || row.NewestFixtureAt.Before(row.OldestFixtureAt) || !row.NewestFixtureAt.Before(p.Start.Add(-time.Minute)) {
			return bad()
		}
	}
	return nil
}

func readFixtureCompletion(path string) (FixtureCompletion, string, time.Time, error) {
	var c FixtureCompletion
	file, err := privateFile(path, 1<<20)
	if err != nil {
		return c, "", time.Time{}, err
	}
	info, statErr := file.Stat()
	raw, readErr := io.ReadAll(io.LimitReader(file, (1<<20)+1))
	closeErr := file.Close()
	if statErr != nil || readErr != nil || closeErr != nil || len(raw) > 1<<20 || decodeFixtureCompletion(raw, &c) != nil {
		return c, "", time.Time{}, fmt.Errorf("invalid private fixture completion")
	}
	return c, string(raw), info.ModTime().UTC(), nil
}
func consumeFixtureCompletion(path, document string) error {
	sum := sha256.Sum256([]byte(document))
	// #nosec G304 -- Exclusive marker beside the validated operator-owned private completion file.
	f, err := os.OpenFile(path+".consumed", os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return fmt.Errorf("fixture completion was already consumed or cannot be marked")
	}
	_, writeErr := fmt.Fprintf(f, "%x\n", sum)
	syncErr := f.Sync()
	closeErr := f.Close()
	if writeErr != nil || syncErr != nil || closeErr != nil {
		return fmt.Errorf("cannot durably consume fixture completion")
	}
	return nil
}
func writeFixtureManifest(directory string, m FixtureManifest) error {
	raw, err := json.Marshal(m)
	if err != nil || len(raw) > 1<<20 {
		return fmt.Errorf("invalid fixture manifest")
	}
	// #nosec G304 -- Fixed filename inside the newly created private run directory.
	f, err := os.OpenFile(filepath.Join(directory, "fixture-manifest.json"), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	_, writeErr := f.Write(raw)
	syncErr := f.Sync()
	closeErr := f.Close()
	if writeErr != nil || syncErr != nil || closeErr != nil {
		return fmt.Errorf("cannot durably save fixture manifest")
	}
	return nil
}

type FixtureAssessment struct {
	Status                string    `json:"status"`
	DepthEvidence         string    `json:"depthEvidence"`
	EnvironmentEvidence   string    `json:"environmentEvidence"`
	ManifestDigest        string    `json:"manifestDigest"`
	CompletionDigest      string    `json:"completionDigest"`
	Rows                  int       `json:"rows"`
	FixtureReceiptsPerRow int       `json:"fixtureReceiptsPerRow"`
	MeasuredStart         time.Time `json:"measuredStart"`
}

// Fixture attestations reject ambiguous object fields before Go's typed decoder
// can apply last-value-wins (including its case-insensitive field matching).
func decodeFixtureCompletion(raw []byte, completion *FixtureCompletion) error {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	var value func(int) error
	value = func(depth int) error {
		if depth > 64 {
			return fmt.Errorf("fixture document exceeds nesting bound")
		}
		token, err := decoder.Token()
		if err != nil {
			return err
		}
		delimiter, compound := token.(json.Delim)
		if !compound {
			return nil
		}
		switch delimiter {
		case '{':
			seen := map[string]bool{}
			for decoder.More() {
				key, err := decoder.Token()
				if err != nil {
					return err
				}
				name, ok := key.(string)
				if !ok {
					return fmt.Errorf("invalid fixture object key")
				}
				for _, char := range name {
					if char > 127 {
						return fmt.Errorf("fixture object keys must be ASCII")
					}
				}
				name = strings.ToLower(name)
				if seen[name] {
					return fmt.Errorf("duplicate fixture object field")
				}
				seen[name] = true
				if err := value(depth + 1); err != nil {
					return err
				}
			}
		case '[':
			for decoder.More() {
				if err := value(depth + 1); err != nil {
					return err
				}
			}
		default:
			return fmt.Errorf("invalid fixture delimiter")
		}
		_, err = decoder.Token()
		return err
	}
	if err := value(0); err != nil {
		return err
	}
	return strictJSON(raw, completion)
}
