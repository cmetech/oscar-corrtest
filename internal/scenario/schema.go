package scenario

import (
	"encoding/json"
	"fmt"
)

type jsonSchema struct {
	Schema               string                 `json:"$schema"`
	ID                   string                 `json:"$id"`
	Title                string                 `json:"title"`
	Description          string                 `json:"description,omitempty"`
	Type                 string                 `json:"type"`
	AdditionalProperties *bool                  `json:"additionalProperties,omitempty"`
	Required             []string               `json:"required,omitempty"`
	Properties           map[string]schemaValue `json:"properties,omitempty"`
	Defs                 map[string]schemaValue `json:"$defs,omitempty"`
	AllOf                []schemaValue          `json:"allOf,omitempty"`
}

type schemaValue struct {
	Ref                  string                 `json:"$ref,omitempty"`
	Type                 string                 `json:"type,omitempty"`
	Const                any                    `json:"const,omitempty"`
	Enum                 []string               `json:"enum,omitempty"`
	Title                string                 `json:"title,omitempty"`
	Description          string                 `json:"description,omitempty"`
	MinLength            *int                   `json:"minLength,omitempty"`
	MaxLength            *int                   `json:"maxLength,omitempty"`
	Minimum              *int                   `json:"minimum,omitempty"`
	Maximum              *int                   `json:"maximum,omitempty"`
	MinItems             *int                   `json:"minItems,omitempty"`
	MaxItems             *int                   `json:"maxItems,omitempty"`
	MinProperties        *int                   `json:"minProperties,omitempty"`
	MaxProperties        *int                   `json:"maxProperties,omitempty"`
	UniqueItems          bool                   `json:"uniqueItems,omitempty"`
	Pattern              string                 `json:"pattern,omitempty"`
	Format               string                 `json:"x-corrtest-format,omitempty"`
	MinimumDescription   string                 `json:"x-corrtest-minimum,omitempty"`
	MaximumDescription   string                 `json:"x-corrtest-maximum,omitempty"`
	AdditionalProperties any                    `json:"additionalProperties,omitempty"`
	PropertyNames        *schemaValue           `json:"propertyNames,omitempty"`
	Required             []string               `json:"required,omitempty"`
	Properties           map[string]schemaValue `json:"properties,omitempty"`
	Items                *schemaValue           `json:"items,omitempty"`
	Contains             *schemaValue           `json:"contains,omitempty"`
	MinContains          *int                   `json:"minContains,omitempty"`
	MaxContains          *int                   `json:"maxContains,omitempty"`
	AllOf                []schemaValue          `json:"allOf,omitempty"`
	AnyOf                []schemaValue          `json:"anyOf,omitempty"`
	OneOf                []schemaValue          `json:"oneOf,omitempty"`
	Not                  *schemaValue           `json:"not,omitempty"`
	If                   *schemaValue           `json:"if,omitempty"`
	Then                 *schemaValue           `json:"then,omitempty"`
}

func integer(value int) *int { return &value }
func closed() *bool          { value := false; return &value }

// GenerateJSONSchema deterministically produces the distributable scenario JSON Schema.
func GenerateJSONSchema() ([]byte, error) {
	schema := buildSchema(PublicContract())
	raw, err := json.MarshalIndent(schema, "", "  ")
	if err != nil {
		return nil, fmt.Errorf("marshal scenario schema: %w", err)
	}
	return append(raw, '\n'), nil
}

func buildSchema(contract Contract) jsonSchema {
	patterns := make([]string, 0, len(contract.Patterns))
	for _, pattern := range contract.Patterns {
		patterns = append(patterns, pattern.ID)
	}
	duration := func(minimum, maximum string) schemaValue {
		return schemaValue{Type: "string", MinLength: integer(1), Format: "go-duration", MinimumDescription: minimum, MaximumDescription: maximum}
	}
	labelNames := schemaValue{Type: "string", MinLength: integer(1), MaxLength: integer(MaxLabelNameLength), Pattern: "^[A-Za-z_][A-Za-z0-9_]*$"}
	labelPropertyNames := labelNames
	labelPropertyNames.Not = &schemaValue{Enum: ReservedLabels()}
	labels := schemaValue{Type: "object", MaxProperties: integer(MaxLabels), PropertyNames: &labelPropertyNames, AdditionalProperties: schemaValue{Type: "string", MaxLength: integer(MaxLabelValueLength), Pattern: "^[^\\r\\n\\u0000]*$"}}
	nonParentChildPatterns := make([]string, 0, len(patterns)-1)
	for _, pattern := range patterns {
		if pattern != "parent_child" {
			nonParentChildPatterns = append(nonParentChildPatterns, pattern)
		}
	}
	forbidNotifierFields := schemaValue{Not: &schemaValue{AnyOf: []schemaValue{
		{Required: []string{"suppressForNotifiers"}},
		{Required: []string{"tagForNotifiers"}},
	}}}
	casePositive := schemaValue{AllOf: []schemaValue{
		{Properties: map[string]schemaValue{"code": {Const: "P01"}}, Required: []string{"code"}},
		{Properties: map[string]schemaValue{"polarity": {Const: "positive"}}, Required: []string{"polarity"}},
	}}
	caseNegative := schemaValue{AllOf: []schemaValue{
		{Properties: map[string]schemaValue{"code": {Const: "N01"}}, Required: []string{"code"}},
		{Properties: map[string]schemaValue{"polarity": {Const: "negative"}}, Required: []string{"polarity"}},
	}}
	return jsonSchema{
		Schema:               "https://json-schema.org/draft/2020-12/schema",
		ID:                   "https://github.com/cmetech/oscar-corrtest/docs/schema/correlation-scenario.schema.json",
		Title:                "OSCAR Correlation Scenario",
		Description:          "Draft 2020-12 enforces closed objects, reserved label exclusion, pattern-restricted notifier fields, resolved-event labels, and conditional assertions. Cross-array notifier disjointness, event ordering and prior-firing identity, cross-field duration budgets, unique case names, YAML-only syntax protections, pattern semantics, and Flood N01 downstream-control identity/exclusion rules remain strict decoder checks.",
		Type:                 "object",
		AdditionalProperties: closed(),
		Required:             []string{"apiVersion", "kind", "name", "suite", "pattern", "maxDuration", "cases"},
		Properties: map[string]schemaValue{
			"apiVersion":  {Const: contract.APIVersion},
			"kind":        {Const: contract.Kind},
			"name":        {Type: "string", MinLength: integer(1), MaxLength: integer(MaxScenarioNameLength), Pattern: "^\\S(?:.*\\S)?$"},
			"suite":       {Type: "string", MinLength: integer(1), MaxLength: integer(MaxSuiteLength), Pattern: "^\\S(?:.*\\S)?$"},
			"pattern":     {Enum: patterns},
			"inputPath":   {Enum: []string{"alert-engine", "ordinary-webhook", "receiver-admission"}},
			"maxDuration": duration("> 0", MaxScenarioDuration.String()),
			"cases": {Type: "array", MinItems: integer(RequiredCaseCount), MaxItems: integer(RequiredCaseCount), Items: &schemaValue{Ref: "#/$defs/case"}, AllOf: []schemaValue{
				{Contains: &casePositive, MinContains: integer(1), MaxContains: integer(1)},
				{Contains: &caseNegative, MinContains: integer(1), MaxContains: integer(1)},
			}},
		},
		AllOf: []schemaValue{{
			If: &schemaValue{Properties: map[string]schemaValue{"pattern": {Enum: nonParentChildPatterns}}, Required: []string{"pattern"}},
			Then: &schemaValue{Properties: map[string]schemaValue{
				"cases": {Items: &forbidNotifierFields},
			}},
		}},
		Defs: map[string]schemaValue{
			"case": {
				Type: "object", AdditionalProperties: false, Required: []string{"name", "code", "polarity", "window", "assertions"},
				Properties: map[string]schemaValue{
					"name":                 {Type: "string", MinLength: integer(1), MaxLength: integer(MaxCaseNameLength)},
					"code":                 {Enum: []string{"P01", "N01"}},
					"control":              {Enum: []string{"downstream-unmatched"}},
					"polarity":             {Enum: []string{"positive", "negative"}},
					"role":                 {Type: "string", MinLength: integer(1), MaxLength: integer(MaxRoleLength)},
					"repeat":               {Type: "integer", Minimum: integer(1), Maximum: integer(MaxEvents)},
					"window":               duration("> 0", MaxCaseWindow.String()),
					"groupBy":              {Type: "array", MaxItems: integer(MaxGroupByLabels), UniqueItems: true, Items: &labelNames},
					"labels":               labels,
					"suppressForNotifiers": notifierSchema(),
					"tagForNotifiers":      notifierSchema(),
					"assertions":           {Type: "array", MinItems: integer(1), MaxItems: integer(MaxAssertions), Items: &schemaValue{Ref: "#/$defs/assertion"}},
					"checkpoints":          {Type: "array", MaxItems: integer(MaxCheckpoints), Items: &schemaValue{Ref: "#/$defs/checkpoint"}},
					"events":               {Type: "array", MinItems: integer(1), MaxItems: integer(MaxEvents), Items: &schemaValue{Ref: "#/$defs/event"}},
				},
				OneOf: []schemaValue{
					{Required: []string{"role", "repeat"}, Not: &schemaValue{Required: []string{"events"}}},
					{Required: []string{"events"}, Not: &schemaValue{AnyOf: []schemaValue{{Required: []string{"role"}}, {Required: []string{"repeat"}}}}},
				},
			},
			"checkpoint": {Type: "object", AdditionalProperties: false, Required: []string{"name", "afterEvent", "window", "assertions"}, Properties: map[string]schemaValue{
				"name":       {Type: "string", MinLength: integer(1), MaxLength: integer(MaxCaseNameLength)},
				"afterEvent": {Type: "integer", Minimum: integer(1), Maximum: integer(MaxEvents)},
				"window":     duration("> 0", MaxCaseWindow.String()),
				"assertions": {Type: "array", MinItems: integer(1), MaxItems: integer(MaxAssertions), Items: &schemaValue{Ref: "#/$defs/assertion"}},
			}},

			"event": {
				Type: "object", AdditionalProperties: false, Required: []string{"role", "status"},
				Properties: map[string]schemaValue{
					"role":   {Type: "string", MinLength: integer(1), MaxLength: integer(MaxRoleLength)},
					"source": {Type: "string", MinLength: integer(1), MaxLength: integer(MaxRoleLength), Pattern: "^[A-Za-z_][A-Za-z0-9_]*$"},
					"status": {Enum: []string{"firing", "resolved"}},
					"labels": labels,
					"delay":  duration(">= 0", "scenario and observation budgets"),
				},
				AllOf: []schemaValue{{
					If:   &schemaValue{Properties: map[string]schemaValue{"status": {Const: "resolved"}}, Required: []string{"status"}},
					Then: &schemaValue{Not: &schemaValue{Required: []string{"labels"}}},
				}},
			},
			"assertion": {
				Type: "object", AdditionalProperties: false, Required: []string{"kind"},
				Properties: map[string]schemaValue{
					"kind":    {Enum: []string{"synthetic-alert-count", "audit-count", "parent-link-count", "source-episode-state-count", "downstream-no-match-count"}},
					"outcome": {Type: "string", MinLength: integer(1), MaxLength: integer(MaxOutcomeLength), Pattern: "^\\S(?:.*\\S)?$"},
					"equals":  {Type: "integer", Minimum: integer(0), Maximum: integer(MaxExpectedCount)},
					"min":     {Type: "integer", Minimum: integer(0), Maximum: integer(MaxExpectedCount)},
					"max":     {Type: "integer", Minimum: integer(0), Maximum: integer(MaxExpectedCount)},
					"within":  duration("> 0", MaxScenarioDuration.String()),
					"match": {Type: "object", AdditionalProperties: false, Required: []string{"field"},
						Properties: map[string]schemaValue{
							"field":  {Type: "string", Pattern: "^(status|severity|outcome|reason|labels\\.[A-Za-z_][A-Za-z0-9_]*)$"},
							"equals": {Type: "string", MinLength: integer(1), MaxLength: integer(MaxOutcomeLength)},
							"regex":  {Type: "string", MinLength: integer(1), MaxLength: integer(MaxOutcomeLength)},
						},
						OneOf: []schemaValue{{Required: []string{"equals"}}, {Required: []string{"regex"}}},
					},
				},
				OneOf: []schemaValue{
					{Required: []string{"equals"}, Not: &schemaValue{AnyOf: []schemaValue{{Required: []string{"min"}}, {Required: []string{"max"}}}}},
					{AnyOf: []schemaValue{{Required: []string{"min"}}, {Required: []string{"max"}}}, Not: &schemaValue{Required: []string{"equals"}}},
				},
				AllOf: []schemaValue{
					{If: &schemaValue{Properties: map[string]schemaValue{"kind": {Enum: []string{"source-episode-state-count", "downstream-no-match-count"}}}, Required: []string{"kind"}}, Then: &schemaValue{Not: &schemaValue{AnyOf: []schemaValue{{Required: []string{"within"}}, {Required: []string{"match"}}}}}},
					{If: &schemaValue{Properties: map[string]schemaValue{"kind": {Const: "downstream-no-match-count"}}, Required: []string{"kind"}}, Then: &schemaValue{Required: []string{"equals"}}},
					{If: &schemaValue{Properties: map[string]schemaValue{"kind": {Const: "source-episode-state-count"}}, Required: []string{"kind"}}, Then: &schemaValue{Properties: map[string]schemaValue{"outcome": {Enum: []string{"firing", "resolved"}}}}},
					{If: &schemaValue{Properties: map[string]schemaValue{"kind": {Enum: []string{"synthetic-alert-count", "downstream-no-match-count"}}}, Required: []string{"kind"}}, Then: &schemaValue{Not: &schemaValue{Required: []string{"outcome"}}}},
					{If: &schemaValue{Properties: map[string]schemaValue{"kind": {Enum: []string{"audit-count", "parent-link-count", "source-episode-state-count"}}}, Required: []string{"kind"}}, Then: &schemaValue{Required: []string{"outcome"}}},
				},
			},
		},
	}
}

func notifierSchema() schemaValue {
	return schemaValue{Type: "array", MaxItems: integer(MaxNotifierNames), UniqueItems: true, Items: &schemaValue{Type: "string", MinLength: integer(1), MaxLength: integer(MaxNotifierNameLength), Pattern: "^\\S(?:.*\\S)?$"}}
}
