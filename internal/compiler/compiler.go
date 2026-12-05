// Package compiler turns declarative scenarios into immutable executable plans.
package compiler

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/cmetech/oscar-corrtest/internal/domain"
	"github.com/cmetech/oscar-corrtest/internal/scenario"
)

var roleCleaner = regexp.MustCompile(`[^A-Z0-9]+`)
var patternCodes = map[string]string{"co_occurrence": "COOCCURRENCE", "flood": "FLOOD", "sequence": "SEQUENCE", "persistence": "PERSISTENCE", "absence": "ABSENCE", "parent_child": "PARENTCHILD", "cross_source": "CROSSSOURCE", "threshold": "THRESHOLD"}

type Capabilities struct {
	PipelineMode string `json:"pipelineMode"`
	// Notifiers is the target's notifier list; nil means unknown and skips the check.
	Notifiers []string `json:"notifiers,omitempty"`
}
type MutationBudget struct{ Rules, Alerts int }
type Plan struct {
	APIVersion     string         `json:"apiVersion"`
	Scenario       string         `json:"scenario"`
	Suite          string         `json:"suite"`
	Pattern        string         `json:"pattern"`
	InputPath      string         `json:"inputPath"`
	RunID          string         `json:"runId"`
	ShortToken     string         `json:"shortToken"`
	MaxDuration    time.Duration  `json:"maxDuration"`
	MutationBudget MutationBudget `json:"mutationBudget"`
	Cases          []CasePlan     `json:"cases"`
	Digest         string         `json:"digest"`
}
type CasePlan struct {
	Control           string                `json:"control,omitempty"`
	EpisodeBase       time.Time             `json:"-"`
	Name              string                `json:"name"`
	Code              string                `json:"code"`
	Polarity          string                `json:"polarity"`
	Rule              RulePlan              `json:"rule"`
	Alerts            []AlertPlan           `json:"alerts"`
	Checkpoints       []scenario.Checkpoint `json:"checkpoints,omitempty"`
	Assertions        []scenario.Assertion  `json:"assertions"`
	ObservationWindow time.Duration         `json:"observationWindow"`
	Inspection        Inspection            `json:"inspection"`
}
type RulePlan struct {
	Name            string            `json:"name"`
	Pattern         string            `json:"pattern"`
	WindowSeconds   int               `json:"windowSeconds"`
	GroupBy         []string          `json:"groupByLabels"`
	MatchCriteria   map[string]any    `json:"matchCriteria"`
	EmitAlertName   string            `json:"emitAlertName"`
	EmitLabels      map[string]string `json:"emitLabels"`
	EmitAnnotations map[string]string `json:"emitAnnotations,omitempty"`
	Description     string            `json:"description"`
}
type AlertPlan struct {
	Source        string            `json:"source,omitempty"`
	Name          string            `json:"name"`
	Status        string            `json:"status"`
	Labels        map[string]string `json:"labels"`
	Annotations   map[string]string `json:"annotations"`
	Delay         time.Duration     `json:"delay"`
	EpisodeOffset *time.Duration    `json:"episodeOffset,omitempty"`
	StartsAt      time.Time         `json:"-"`
	EndsAt        time.Time         `json:"-"`
}
type Inspection struct {
	ExactRun        string            `json:"exactRun"`
	AlertNamePrefix string            `json:"alertNamePrefix"`
	AlertNames      []string          `json:"alertNames"`
	RuleName        string            `json:"ruleName"`
	Filters         map[string]string `json:"filters"`
}

func Compile(run domain.Run, input scenario.Scenario, capabilities Capabilities) (Plan, error) {
	if err := scenario.Validate(input); err != nil {
		return Plan{}, err
	}
	if input.InputPath == "receiver-admission" {
		return Plan{}, fmt.Errorf("receiver-admission input is unavailable; alert-engine ingress cannot prove receiver admission, native grouping or producer barriers")
	}
	if run.ID == "" || len(run.ShortToken) != 8 {
		return Plan{}, fmt.Errorf("run identity is invalid")
	}
	if capabilities.PipelineMode != "phase_a_audit_only" && capabilities.PipelineMode != "phase_b_dispatch" {
		return Plan{}, fmt.Errorf("pipeline mode %q cannot support correlation execution", capabilities.PipelineMode)
	}
	patternCode, supported := patternCodes[input.Pattern]
	if input.APIVersion != scenario.APIVersion || input.Kind != scenario.Kind || !supported || len(input.Cases) != scenario.RequiredCaseCount {
		return Plan{}, fmt.Errorf("unsupported or incomplete scenario")
	}
	if input.MaxDuration <= 0 || input.MaxDuration > scenario.MaxScenarioDuration {
		return Plan{}, fmt.Errorf("scenario maximum duration is outside the safe budget")
	}
	plan := Plan{APIVersion: input.APIVersion, Scenario: input.Name, Suite: input.Suite, Pattern: input.Pattern, InputPath: "alert-engine", RunID: run.ID, ShortToken: strings.ToUpper(run.ShortToken), MaxDuration: input.MaxDuration}
	if input.InputPath == "ordinary-webhook" {
		if input.Pattern != "flood" {
			return Plan{}, fmt.Errorf("ordinary webhook currently supports only basic Flood")
		}
		for _, item := range input.Cases {
			seen := map[string]bool{}
			if len(item.Events) == 0 {
				return Plan{}, fmt.Errorf("ordinary webhook requires explicit named firing sources")
			}
			for _, event := range item.Events {
				if event.Source == "" || event.Status != "firing" || seen[event.Source] {
					return Plan{}, fmt.Errorf("ordinary webhook supports unique named firing only; recovery/refire unsupported")
				}
				seen[event.Source] = true
			}
		}
		plan.InputPath = "ordinary-webhook"
	}
	coOccurrenceRoles := requiredCoOccurrenceRoles(input)
	for _, source := range input.Cases {
		events := source.Events
		if len(events) == 0 {
			for range source.Repeat {
				events = append(events, scenario.Event{Role: source.Role, Status: "firing"})
			}
		}
		if len(events) < 1 || len(events) > scenario.MaxEvents || source.Window <= 0 || source.Window > scenario.MaxCaseWindow {
			return Plan{}, fmt.Errorf("case %q exceeds the mutation or timing budget", source.Name)
		}
		for key := range source.Labels {
			if scenario.IsReservedLabel(key) {
				return Plan{}, fmt.Errorf("case %q overrides reserved label %q", source.Name, key)
			}
		}
		if len(source.SuppressForNotifiers) > scenario.MaxNotifierNames || len(source.TagForNotifiers) > scenario.MaxNotifierNames {
			return Plan{}, fmt.Errorf("case %q exceeds the notifier budget", source.Name)
		}
		for _, notifier := range append(append([]string{}, source.SuppressForNotifiers...), source.TagForNotifiers...) {
			if strings.TrimSpace(notifier) != notifier || notifier == "" || len(notifier) > scenario.MaxNotifierNameLength {
				return Plan{}, fmt.Errorf("case %q contains an invalid notifier name", source.Name)
			}
			if capabilities.Notifiers != nil && !slices.Contains(capabilities.Notifiers, notifier) {
				return Plan{}, fmt.Errorf("case %q names notifier %q, which the target does not have", source.Name, notifier)
			}
		}
		caseCode, short := strings.ToUpper(source.Code), strings.ToUpper(run.ShortToken)
		trigger := "TRIGGER"
		if source.Polarity == "negative" {
			trigger = "NON-TRIGGER"
		}
		ruleName := fmt.Sprintf("corrtest-%s-%s-%s", input.Pattern, strings.ToLower(caseCode), strings.ToLower(short))
		names := map[string]string{}
		for _, event := range events {
			if _, exists := names[event.Role]; !exists {
				names[event.Role] = physicalName(patternCode, caseCode, event.Role, short)
			}
		}
		requiredRoles := map[string][]string{"co_occurrence": coOccurrenceRoles, "sequence": {"login_failure", "privileged_command"}, "parent_child": {"parent", "child"}}
		if roles := requiredRoles[input.Pattern]; len(roles) > 0 {
			for _, role := range roles {
				if names[role] == "" {
					names[role] = physicalName(patternCode, caseCode, role, short)
				}
			}
		}
		syntheticName := physicalName(patternCode, caseCode, "synthetic", short)
		if input.Pattern == "parent_child" {
			syntheticName = ""
		}
		observationWindow := source.Window + 15*time.Second
		if input.Pattern == "absence" {
			observationWindow = 55 * time.Second
		}
		observationWindow = max(observationWindow, source.ObservationWindow)
		item := CasePlan{Control: source.Control, Name: source.Name, Code: caseCode, Polarity: source.Polarity, Checkpoints: source.Checkpoints, Assertions: source.Assertions, ObservationWindow: observationWindow}
		item.Rule = RulePlan{Name: ruleName, Pattern: input.Pattern, WindowSeconds: int(source.Window / time.Second), GroupBy: source.GroupBy, MatchCriteria: matchCriteria(input.Pattern, names, source), EmitAlertName: syntheticName, EmitLabels: identityLabels(run, input, source, ruleName, "synthetic", "synthetic_parent"), Description: fmt.Sprintf("Temporary OSCAR correlation test rule; run=%s scenario=%s case=%s", run.ID, input.Name, source.Name)}
		if syntheticName != "" {
			if source.ParentTicket && source.Polarity == "positive" {
				item.Rule.EmitLabels["create_ticket"] = "snow"
			}
			parentSummary := fmt.Sprintf("[CORRTEST][%s][%s][%s] %s: correlation parent", input.Pattern, trigger, short, source.Name)
			item.Rule.EmitAnnotations = map[string]string{"summary": parentSummary, "description": parentSummary}
		}
		activeByRole := map[string]map[string]string{}
		retainedSources := map[string]map[string]string{}
		episodeOffsets := map[string]time.Duration{}
		eventSequence := 0
		for index, event := range events {
			key := event.IdentityKey()
			var labels map[string]string
			if strings.EqualFold(event.Status, "resolved") {
				firing, ok := activeByRole[key]
				if !ok {
					return Plan{}, fmt.Errorf("case %q resolves role %q without a preceding firing event", source.Name, event.Role)
				}
				if len(event.Labels) != 0 {
					return Plan{}, fmt.Errorf("case %q resolution for role %q cannot change identity labels", source.Name, event.Role)
				}
				labels = cloneLabels(firing)
				delete(activeByRole, key)
			} else if event.Source != "" && retainedSources[key] != nil {
				labels = cloneLabels(retainedSources[key])
			} else {
				eventSequence++
				labels = identityLabels(run, input, source, ruleName, "source", event.Role)
				for key, value := range source.Labels {
					labels[key] = value
				}
				for key, value := range event.Labels {
					if scenario.IsReservedLabel(key) {
						return Plan{}, fmt.Errorf("case %q event overrides reserved label %q", source.Name, key)
					}
					labels[key] = value
				}
				labels["oscar_test_event_id"] = fmt.Sprintf("%s-%s-%03d", run.ID, caseCode, eventSequence)
				labels["oscar_test_event_index"] = strconv.Itoa(eventSequence)
			}
			name := names[event.Role]
			if source.Control == "downstream-unmatched" {
				name = physicalName(patternCode, caseCode, "unmatched_control", short)
			}
			labels["alertname"] = name
			if !strings.EqualFold(event.Status, "resolved") {
				activeByRole[key] = cloneLabels(labels)
				episodeOffsets[key] = event.Delay
				if event.Source != "" {
					retainedSources[key] = cloneLabels(labels)
				}
			}
			// Every event names its occurrence start: OSCAR rejects a resolve without
			// the original startsAt (HTTP 422) and stamps receipt time on a bare firing.
			value := episodeOffsets[key]
			episodeOffset := &value
			summary := fmt.Sprintf("[CORRTEST][%s][%s][%s] %s: source alert %d of %d", input.Pattern, trigger, short, source.Name, index+1, len(events))
			item.Alerts = append(item.Alerts, AlertPlan{Source: event.Source, EpisodeOffset: episodeOffset, Name: name, Status: event.Status, Labels: labels, Delay: event.Delay, Annotations: map[string]string{"oscar_test_event_id": labels["oscar_test_event_id"], "oscar_test_event_index": labels["oscar_test_event_index"], "oscar_test_attempt_index": strconv.Itoa(index + 1), "summary": summary, "description": summary}})
			if event.Delay > item.ObservationWindow || event.Delay > input.MaxDuration {
				return Plan{}, fmt.Errorf("case %q event delay exceeds its observation budget", source.Name)
			}
		}
		alertNames := uniqueNames(names)
		if source.Control == "downstream-unmatched" {
			alertNames = append(alertNames, item.Alerts[0].Name)
		}
		if syntheticName != "" {
			alertNames = append(alertNames, syntheticName)
		}
		item.Inspection = Inspection{ExactRun: run.ID, AlertNamePrefix: "CORRTEST_" + patternCode + "_" + caseCode, AlertNames: alertNames, RuleName: ruleName, Filters: map[string]string{"exactRun": "oscar_test_run_id = " + run.ID, "pattern": "category = corrtest_" + input.Pattern, "case": "oscar_test_run_id = " + run.ID + " AND oscar_test_case_code = " + caseCode, "nameFallback": "alertname contains CORRTEST_" + patternCode + "_" + caseCode}}
		plan.Cases = append(plan.Cases, item)
		plan.MutationBudget.Rules++
		plan.MutationBudget.Alerts += len(events)
	}
	if err := ValidateControlExclusion(plan); err != nil {
		return Plan{}, err
	}
	canonical, err := json.Marshal(plan)
	if err != nil {
		return Plan{}, fmt.Errorf("canonicalize compiled plan: %w", err)
	}
	digest := sha256.Sum256(canonical)
	plan.Digest = hex.EncodeToString(digest[:])
	return plan, nil
}

func requiredCoOccurrenceRoles(input scenario.Scenario) []string {
	if input.Pattern != "co_occurrence" {
		return nil
	}
	seen := map[string]bool{"disk_full": true, "cpu_high": true}
	for _, item := range input.Cases {
		if item.Role != "" {
			seen[item.Role] = true
		}
		for _, event := range item.Events {
			if event.Status == "firing" {
				seen[event.Role] = true
			}
		}
	}
	roles := make([]string, 0, len(seen))
	for role := range seen {
		roles = append(roles, role)
	}
	sort.Strings(roles)
	return roles
}

func physicalName(patternCode, caseCode, role, short string) string {
	role = strings.Trim(roleCleaner.ReplaceAllString(strings.ToUpper(role), ""), "_")
	if role == "" {
		role = "SOURCE"
	}
	if len(role) > 24 {
		role = role[:24]
	}
	return fmt.Sprintf("CORRTEST_%s_%s_%s_%s", patternCode, caseCode, role, short)
}
func matchCriteria(pattern string, names map[string]string, source scenario.Case) map[string]any {
	first := func() string {
		values := uniqueNames(names)
		if len(values) == 0 {
			return ""
		}
		return values[0]
	}
	switch pattern {
	case "flood":
		return map[string]any{"match": map[string]string{"alertname": first()}, "min_count": 5}
	case "co_occurrence":
		matches := make([]any, 0, len(names))
		for _, name := range uniqueNames(names) {
			matches = append(matches, map[string]string{"alertname": name})
		}
		return map[string]any{"required_matches": matches, "min_matches": len(matches)}
	case "sequence":
		return map[string]any{"sequence": []any{map[string]string{"alertname": names["login_failure"]}, map[string]string{"alertname": names["privileged_command"]}}}
	case "cross_source":
		return map[string]any{"required_sources": []any{
			map[string]any{"source": "snmp", "match": map[string]string{"alertname": first()}},
			map[string]any{"source": "api", "match": map[string]string{"alertname": first()}},
		}}
	case "threshold":
		return map[string]any{"match": map[string]string{"alertname": first()}, "distinct_label": "device", "min_distinct_count": 3}
	case "persistence":
		return map[string]any{"match": map[string]string{"alertname": first()}, "unresolved_for_seconds": 30}
	case "absence":
		return map[string]any{"expected_match": map[string]string{"alertname": first()}, "expected_every_seconds": 10, "absent_for_seconds": 30}
	case "parent_child":
		return map[string]any{"parent_match": map[string]string{"alertname": names["parent"]}, "child_matches": []any{map[string]string{"alertname": names["child"]}}, "suppress_children_for_notifiers": append(make([]string, 0, len(source.SuppressForNotifiers)), source.SuppressForNotifiers...), "tag_children_for_notifiers": append(make([]string, 0, len(source.TagForNotifiers)), source.TagForNotifiers...)}
	default:
		return nil
	}
}
func uniqueNames(names map[string]string) []string {
	result := make([]string, 0, len(names))
	seen := map[string]bool{}
	for _, value := range names {
		if value != "" && !seen[value] {
			seen[value] = true
			result = append(result, value)
		}
	}
	sort.Strings(result)
	return result
}
func identityLabels(run domain.Run, input scenario.Scenario, item scenario.Case, ruleName, class, role string) map[string]string {
	return map[string]string{"category": "corrtest_" + input.Pattern, "oscar_test": "true", "oscar_test_harness": "corrtest", "oscar_test_schema_version": "v1", "oscar_test_run_id": run.ID, "oscar_test_run_short": strings.ToUpper(run.ShortToken), "oscar_test_suite": input.Suite, "oscar_test_scenario": input.Name, "oscar_test_pattern": input.Pattern, "oscar_test_case": item.Name, "oscar_test_case_code": strings.ToUpper(item.Code), "oscar_test_polarity": item.Polarity, "oscar_test_alert_class": class, "oscar_test_alert_role": role, "oscar_test_rule_name": ruleName, "severity": "warning"}
}

func cloneLabels(input map[string]string) map[string]string {
	result := make(map[string]string, len(input))
	for key, value := range input {
		result[key] = value
	}
	return result
}
