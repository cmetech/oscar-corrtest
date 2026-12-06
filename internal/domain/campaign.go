package domain

import (
	"encoding/json"
	"time"
)

type CampaignStatus string

const (
	CampaignPrecheck    CampaignStatus = "PRECHECK"
	CampaignRunning     CampaignStatus = "RUNNING"
	CampaignStopping    CampaignStatus = "STOPPING"
	CampaignDraining    CampaignStatus = "DRAINING"
	CampaignCleaningUp  CampaignStatus = "CLEANING_UP"
	CampaignCompleted   CampaignStatus = "COMPLETED"
	CampaignInterrupted CampaignStatus = "INTERRUPTED"
	CampaignRecovering  CampaignStatus = "RECOVERING"
)

// Campaign is one alerting load campaign. Trigger is cli|ui|recovery; RunBy is
// agent|human (UI is always human). Zero EndedAt means not ended.
type Campaign struct {
	ID, ScenarioID, ScenarioHash string
	// ScenarioVersion and ScenarioVersionHash name exactly what ran: a saved
	// version's ledger number and file SHA-256, or a built-in's version and hash.
	ScenarioVersion, ScenarioVersionHash string
	// ReleaseLabel is the OSCAR release under test (YY.M.P[-rcN]); TargetID
	// the target the campaign reserved. Baseline is the saved scenario
	// comparison (score.BaselineReport), set when the run finishes or a
	// baseline is pinned.
	ReleaseLabel, TargetID string
	Baseline               json.RawMessage
	Custom                 bool
	Trigger, RunBy         string
	TriggerIdentity        string
	Status                 CampaignStatus
	Verdict                Verdict
	Cleanup                CleanupStatus
	Comparable             bool
	StartedAt, EndedAt     time.Time
	Scorecard, Report      json.RawMessage
}

// CampaignSummary is a Campaign without its Scorecard and Report, for lists.
// Field names match Campaign, so list items read the same in JSON.
type CampaignSummary struct {
	ID, ScenarioID, ScenarioHash string
	ReleaseLabel                 string
	Custom                       bool
	Trigger, RunBy               string
	TriggerIdentity              string
	Status                       CampaignStatus
	Verdict                      Verdict
	Cleanup                      CleanupStatus
	Comparable                   bool
	StartedAt, EndedAt           time.Time
}

func (c Campaign) Summary() CampaignSummary {
	return CampaignSummary{ID: c.ID, ScenarioID: c.ScenarioID, ScenarioHash: c.ScenarioHash, ReleaseLabel: c.ReleaseLabel, Custom: c.Custom, Trigger: c.Trigger, RunBy: c.RunBy,
		TriggerIdentity: c.TriggerIdentity, Status: c.Status, Verdict: c.Verdict, Cleanup: c.Cleanup, Comparable: c.Comparable, StartedAt: c.StartedAt, EndedAt: c.EndedAt}
}

// CampaignRole declares how an operator intends a run to be used.
type CampaignRole string

const (
	CampaignPreChangeControl          CampaignRole = "pre_change_control"
	CampaignPostChangeControl         CampaignRole = "post_change_control"
	CampaignConfiguredPolicyReference CampaignRole = "configured_policy_reference"
	CampaignConfiguredPolicyCandidate CampaignRole = "configured_policy_candidate"
)

// CampaignProvenance records the operator's immutable build and configuration identifiers.
type CampaignProvenance struct {
	Role           CampaignRole `json:"role"`
	TargetBuild    string       `json:"targetBuild"`
	CorrTestBuild  string       `json:"corrTestBuild"`
	WorkloadConfig string       `json:"workloadConfig"`
}

// CampaignOptionsEvent stores the run-start declaration independently of its outcome.
const CampaignOptionsEvent = "campaign.options"

type CampaignRecordedOptions struct {
	Acknowledged []string            `json:"acknowledged"`
	PrecheckOnly bool                `json:"precheckOnly"`
	RunBy        string              `json:"runBy"`
	Provenance   *CampaignProvenance `json:"provenance,omitempty"`
	// SkipLanes are lanes switched off for this run (--skip-lane, e.g. report).
	SkipLanes []string `json:"skipLanes,omitempty"`
	// Shared, NamePrefix and Labels record a step-only run admitted beside
	// others on its target (OSC-494); Effects is its classified path.
	Shared     bool              `json:"shared,omitempty"`
	NamePrefix string            `json:"namePrefix,omitempty"`
	Labels     map[string]string `json:"labels,omitempty"`
	Effects    []string          `json:"effects,omitempty"`
}

type CampaignFilter struct {
	Status CampaignStatus // empty = any
	Limit  int            // 0 = no limit
	Offset int            // newest campaigns to skip (paging)
}

type PrecheckResult struct {
	Passed bool
	Detail json.RawMessage
	At     time.Time
}

// CampaignMutation is an intent-log entry for a change the campaign made to the
// target; open until RestoredAt is set. Kind: notifier_disable|policy_create|
// policy_activate|sink_enable|incident_close.
type CampaignMutation struct {
	ID                     int64
	CampaignID, Kind       string
	ObjectID               string
	Prior                  json.RawMessage
	RecordedAt, RestoredAt time.Time
}

// LaneRow is one lane-ledger entry; Done is false until the outcome is recorded.
// CampaignRunLink ties a correlation run to a campaign.
type CampaignRunLink struct {
	RunID, Kind string
}

type LaneRow struct {
	LaneID              string
	Seq                 int
	Kind, Identity      string
	Severity, Instance  string
	Ticket              bool
	ScheduledAt, SentAt time.Time
	Done, Missed        bool
	Status              int
	ErrorClass          string
	LatencyMillis       int64
}

var campaignTransitions = map[CampaignStatus][]CampaignStatus{
	CampaignPrecheck:    {CampaignRunning, CampaignCompleted, CampaignInterrupted},
	CampaignRunning:     {CampaignStopping, CampaignDraining, CampaignInterrupted},
	CampaignStopping:    {CampaignDraining, CampaignInterrupted},
	CampaignDraining:    {CampaignCleaningUp, CampaignInterrupted},
	CampaignCleaningUp:  {CampaignCompleted, CampaignInterrupted},
	CampaignInterrupted: {CampaignRecovering},
	CampaignRecovering:  {CampaignCleaningUp, CampaignCompleted, CampaignInterrupted},
}

func CanTransitionCampaign(from, to CampaignStatus) bool {
	for _, n := range campaignTransitions[from] {
		if n == to {
			return true
		}
	}
	return false
}

// CampaignEvent is one append-only campaign timeline entry.
type CampaignEvent struct {
	CampaignID string
	Sequence   int
	Type       string
	Level      string
	OccurredAt time.Time
	Summary    string
	Detail     json.RawMessage
}

// CampaignScenarioVersion is one immutable saved campaign scenario version:
// the exact file bytes and the correlation documents resolved when saved.
type CampaignScenarioVersion struct {
	Name      string          `json:"name"`
	Version   int             `json:"version"`
	SHA256    string          `json:"sha256"`
	Source    []byte          `json:"-"`
	Documents json.RawMessage `json:"documents"`
	CreatedAt time.Time       `json:"createdAt"`
}

// CampaignReleaseLabelEvent audits a release label correction; reports
// already produced are never rewritten.
const CampaignReleaseLabelEvent = "campaign.release_label"

// CampaignSuiteMember is one ordered suite entry: a built-in id@version or
// saved name[@N], and whether the suite verdict depends on it.
type CampaignSuiteMember struct {
	Scenario string `json:"scenario"`
	Required bool   `json:"required"`
}

// CampaignSuite is a saved, named, ordered list of scenarios.
type CampaignSuite struct {
	Name      string                `json:"name"`
	Members   []CampaignSuiteMember `json:"members"`
	UpdatedAt time.Time             `json:"updatedAt"`
}

// FrozenSuiteMember is a member as frozen when its suite run started, plus
// its outcome. CampaignID is empty when the member never started.
type FrozenSuiteMember struct {
	Scenario            string        `json:"scenario"`
	Required            bool          `json:"required"`
	ScenarioID          string        `json:"scenarioId"`
	ScenarioVersion     string        `json:"scenarioVersion"`
	ScenarioVersionHash string        `json:"scenarioVersionHash"`
	CampaignID          string        `json:"campaignId,omitempty"`
	Verdict             Verdict       `json:"verdict,omitempty"`
	Cleanup             CleanupStatus `json:"cleanup,omitempty"`
	Error               string        `json:"error,omitempty"`
}

// CampaignSuiteRun is one run of a suite: one report, one verdict.
type CampaignSuiteRun struct {
	ID           string              `json:"id"`
	Suite        string              `json:"suite"`
	ReleaseLabel string              `json:"releaseLabel"`
	TargetID     string              `json:"targetId"`
	Status       string              `json:"status"` // RUNNING|COMPLETED|INTERRUPTED
	Verdict      Verdict             `json:"verdict,omitempty"`
	Members      []FrozenSuiteMember `json:"members"`
	Comparison   json.RawMessage     `json:"comparison,omitempty"`
	StartedAt    time.Time           `json:"startedAt"`
	EndedAt      time.Time           `json:"endedAt,omitzero"`
}
