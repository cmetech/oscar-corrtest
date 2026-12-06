package scenario

import (
	"encoding/json"
	"reflect"
	"strings"
)

// goDuration matches what time.ParseDuration accepts ("90s", "-2m30s", "0").
const goDuration = `^(0|[-+]?([0-9]*(\.[0-9]*)?(ns|us|µs|ms|s|m|h))+)$`

// GenerateFileSchema produces the closed JSON Schema of campaign scenario
// files from the File type, so the schema cannot drift from the decoder.
func GenerateFileSchema() ([]byte, error) {
	defs := map[string]any{}
	doc := schemaObject(reflect.TypeFor[File](), defs)
	doc["$schema"] = "https://json-schema.org/draft/2020-12/schema"
	doc["$id"] = "https://github.com/cmetech/oscar-corrtest/docs/schema/campaign-scenario.schema.json"
	doc["title"] = "CorrTest Campaign Scenario"
	doc["description"] = "Generated from the Go File type. Durations are Go duration strings. " +
		"The decoder also checks semantics: a scenario needs lanes or steps, unique phase names, a drain phase, phases that end after they start, resolvable correlation references and unique resend keys."
	doc["anyOf"] = []any{
		map[string]any{"required": []string{"lanes"}}, map[string]any{"required": []string{"setup"}},
		map[string]any{"required": []string{"checks"}}, map[string]any{"required": []string{"teardown"}},
	}
	doc["$defs"] = defs
	raw, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(raw, '\n'), nil
}

func schemaObject(t reflect.Type, defs map[string]any) map[string]any {
	props := map[string]any{}
	required := []string{}
	for i := range t.NumField() {
		sf := t.Field(i)
		name, _, req, enum := fieldInfo(sf)
		p := schemaOf(sf.Type, defs)
		if enum != nil {
			if p["type"] == "array" {
				p["items"] = map[string]any{"enum": enum}
			} else {
				p = map[string]any{"enum": enum}
			}
		}
		props[name] = p
		if req {
			required = append(required, name)
		}
	}
	obj := map[string]any{"type": "object", "additionalProperties": false, "properties": props}
	if len(required) > 0 {
		obj["required"] = required
	}
	if t == reflect.TypeFor[Lanes]() {
		obj["minProperties"] = 1
	}
	return obj
}

func schemaOf(t reflect.Type, defs map[string]any) map[string]any {
	switch {
	case t == durType:
		return map[string]any{"type": "string", "pattern": goDuration}
	case t.Kind() == reflect.Pointer:
		return schemaOf(t.Elem(), defs)
	case t.Kind() == reflect.Struct:
		name := strings.ToLower(t.Name()[:1]) + t.Name()[1:]
		if _, ok := defs[name]; !ok {
			defs[name] = nil // reserve: a recursive type stops here
			defs[name] = schemaObject(t, defs)
		}
		return map[string]any{"$ref": "#/$defs/" + name}
	case t.Kind() == reflect.Slice:
		return map[string]any{"type": "array", "items": schemaOf(t.Elem(), defs)}
	case t.Kind() == reflect.Map:
		return map[string]any{"type": "object", "additionalProperties": schemaOf(t.Elem(), defs)}
	case t.Kind() == reflect.Interface:
		return map[string]any{} // any JSON value (an api-call body)
	case t.Kind() == reflect.Float64:
		return map[string]any{"type": "number"}
	case t.Kind() == reflect.Bool:
		return map[string]any{"type": "boolean"}
	case t.Kind() == reflect.String:
		return map[string]any{"type": "string"}
	}
	return map[string]any{"type": "integer"}
}
