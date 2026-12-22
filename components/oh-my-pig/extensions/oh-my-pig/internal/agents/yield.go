package agents

import (
	"encoding/json"
	"fmt"
	"math"
	"reflect"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"

	sdk "github.com/MichaelKinsy/PiG/extensions/sdk"
)

// upstream: packages/coding-agent/src/tools/yield.ts,
// packages/tui/src/tools/task-yield-assembly.ts,
// packages/coding-agent/src/task/workpool-yield.ts

const (
	SubagentWarningSchemaOverridden = "SYSTEM WARNING: Subagent exhausted schema-retry budget; result was accepted despite failing the output schema."
	SubagentWarningNullYield        = "SYSTEM WARNING: Subagent called yield with null data."
	SubagentWarningMissingYield     = "SYSTEM WARNING: Subagent exited without calling yield tool after 3 reminders."
	SubagentWarningEmptyMessage     = "SYSTEM WARNING: Subagent ended without a final message."
)

// WorkPoolYieldItem identifies one item in a workpool worker's batch.
// upstream: packages/coding-agent/src/task/workpool-yield.ts:2
type WorkPoolYieldItem struct {
	ID    string
	Index int
}

// BuildWorkPoolOutputSchema creates the per-batch schema for workpool turns.
// upstream: packages/coding-agent/src/task/workpool-yield.ts:8
func BuildWorkPoolOutputSchema(items []WorkPoolYieldItem) map[string]any {
	props := make(map[string]any, len(items))
	req := make([]string, 0, len(items))
	for _, it := range items {
		props[it.ID] = map[string]any{}
		req = append(req, it.ID)
	}
	return map[string]any{
		"type":                 "object",
		"properties":           props,
		"required":             req,
		"additionalProperties": false,
	}
}

// UsesYield reports whether a subagent run uses the `yield` tool.
// upstream: packages/coding-agent/src/task/executor.ts:764
func UsesYield(outputSchema any) bool {
	return outputSchema != nil
}

// AssembledYieldResult is the folded output of a run's yield calls.
// upstream: packages/tui/src/tools/task-yield-assembly.ts:12
type AssembledYieldResult struct {
	Data             any
	SchemaOverridden bool
	MissingData      bool
}

func isIncrementalYieldType(t any) ([]string, bool) {
	switch tv := t.(type) {
	case []string:
		if len(tv) > 0 {
			return tv, true
		}
	case []any:
		if len(tv) == 0 {
			return nil, false
		}
		out := make([]string, 0, len(tv))
		for _, item := range tv {
			if s, ok := item.(string); ok {
				if trimmed := strings.TrimSpace(s); trimmed != "" {
					out = append(out, trimmed)
				}
			}
		}
		return out, true
	}
	return nil, false
}

// AssembleYieldResult folds terminal and incremental yield calls into one payload.
// A terminal yield carrying `data` is a complete result: it replaces every yield
// before it, and incremental sections sent after it replace it in turn.
// sectionShapes maps top-level field names to "array" or "scalar".
// upstream: packages/coding-agent/src/task/yield-sections.ts (#22458)
func AssembleYieldResult(yieldItems []YieldItem, sectionShapes map[string]string) *AssembledYieldResult {
	if len(yieldItems) == 0 {
		return nil
	}

	completeIdx := -1
	for i := len(yieldItems) - 1; i >= 0; i-- {
		if _, inc := isIncrementalYieldType(yieldItems[i].Type); !inc && yieldItems[i].HasData {
			completeIdx = i
			break
		}
	}

	sections := map[string]any{}
	sectionCounts := map[string]int{}
	overriddenScalars := map[string]bool{}
	schemaOverridden := false
	missingData := false
	hasSections := false

	for _, item := range yieldItems[completeIdx+1:] {
		if item.Status == "aborted" {
			continue
		}
		labels, inc := isIncrementalYieldType(item.Type)
		if !inc {
			continue
		}
		if !item.HasData || item.Data == nil {
			missingData = true
		}
		if len(labels) == 0 && item.SchemaOverridden {
			schemaOverridden = true
		}
		for _, label := range labels {
			shape := sectionShapes[label]
			count := sectionCounts[label]
			switch {
			case shape == "scalar":
				sections[label] = item.Data
				if item.SchemaOverridden {
					overriddenScalars[label] = true
				} else {
					delete(overriddenScalars, label)
				}
			case count == 0:
				if shape == "array" {
					sections[label] = []any{item.Data}
				} else {
					sections[label] = item.Data
				}
				if item.SchemaOverridden {
					schemaOverridden = true
				}
			default:
				if existing, ok := sections[label].([]any); ok {
					sections[label] = append(existing, item.Data)
				} else {
					sections[label] = []any{sections[label], item.Data}
				}
				if item.SchemaOverridden {
					schemaOverridden = true
				}
			}
			sectionCounts[label] = count + 1
			hasSections = true
		}
	}

	if hasSections {
		return &AssembledYieldResult{
			Data:             sections,
			SchemaOverridden: schemaOverridden || len(overriddenScalars) > 0,
			MissingData:      missingData,
		}
	}

	if completeIdx >= 0 {
		complete := yieldItems[completeIdx]
		return &AssembledYieldResult{
			Data:             complete.Data,
			SchemaOverridden: complete.SchemaOverridden,
			MissingData:      complete.Data == nil,
		}
	}

	// Only data-less terminal yields exist.
	for i := len(yieldItems) - 1; i >= 0; i-- {
		if _, inc := isIncrementalYieldType(yieldItems[i].Type); !inc {
			return &AssembledYieldResult{
				Data:             yieldItems[i].Data,
				SchemaOverridden: yieldItems[i].SchemaOverridden,
				MissingData:      true,
			}
		}
	}
	return nil
}

// normalizeYieldSchema parses JSON-string schemas matching omp's `normalizeSchema`
// (`tools/jtd-to-json-schema.ts:196-204`).
func normalizeYieldSchema(schema any) (any, error) {
	if schema == nil {
		return nil, nil
	}
	s, ok := schema.(string)
	if !ok {
		return schema, nil
	}
	var parsed any
	if err := json.Unmarshal([]byte(s), &parsed); err != nil {
		return nil, err
	}
	return parsed, nil
}

func isArrayTypedYieldSchema(v any, depth int) bool {
	if depth > 32 {
		return false
	}
	m, ok := v.(map[string]any)
	if !ok {
		return false
	}
	if t, ok := m["type"].(string); ok && t == "array" {
		return true
	}
	switch tv := m["type"].(type) {
	case []any:
		for _, item := range tv {
			if s, ok := item.(string); ok && s == "array" {
				return true
			}
		}
	case []string:
		if slices.Contains(tv, "array") {
			return true
		}
	}
	for _, key := range []string{"anyOf", "oneOf", "allOf"} {
		if arr, ok := m[key].([]any); ok {
			for _, branch := range arr {
				if isArrayTypedYieldSchema(branch, depth+1) {
					return true
				}
			}
		}
	}
	return false
}

func collectYieldPropertyShapes(m map[string]any, shapes map[string]string, depth int) {
	if m == nil || depth > 32 {
		return
	}
	if props, ok := m["properties"].(map[string]any); ok {
		for k, v := range props {
			shape := "scalar"
			if isArrayTypedYieldSchema(v, 0) {
				shape = "array"
			}
			existing, seen := shapes[k]
			if !seen || existing == shape {
				shapes[k] = shape
			} else {
				shapes[k] = "mixed"
			}
		}
	}
	for _, key := range []string{"allOf", "oneOf", "anyOf"} {
		if arr, ok := m[key].([]any); ok {
			for _, branch := range arr {
				if bm, ok := branch.(map[string]any); ok {
					collectYieldPropertyShapes(bm, shapes, depth+1)
				}
			}
		}
	}
}

// ExtractSectionShapes inspects a JSON Schema or JTD output schema and reports
// which top-level properties are arrays vs scalars, traversing `$ref`, JTD
// conversions, and `allOf`/`oneOf`/`anyOf` branches.
// upstream: packages/coding-agent/src/task/yield-assembly.ts
func ExtractSectionShapes(schema any) map[string]string {
	res := buildYieldOutputValidator(schema)
	if res.jsonSchema == nil {
		return nil
	}
	jm, ok := res.jsonSchema.(map[string]any)
	if !ok {
		return nil
	}
	labelSchema := dereferenceYieldSchema(jm)
	collected := map[string]string{}
	collectYieldPropertyShapes(labelSchema, collected, 0)
	out := map[string]string{}
	for k, shape := range collected {
		if shape != "mixed" {
			out[k] = shape
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

var validJSONSchemaTypes = map[string]bool{
	"object":  true,
	"array":   true,
	"string":  true,
	"number":  true,
	"integer": true,
	"boolean": true,
	"null":    true,
}

var constrainingJSONSchemaKeys = []string{
	"type", "enum", "const", "properties", "required", "additionalProperties",
	"items", "prefixItems", "contains", "patternProperties", "propertyNames",
	"dependentRequired", "dependentSchemas", "if", "unevaluatedProperties", "unevaluatedItems",
	"minLength", "maxLength", "pattern",
	"minimum", "maximum", "exclusiveMinimum", "exclusiveMaximum", "multipleOf",
	"minItems", "maxItems", "uniqueItems", "minProperties", "maxProperties",
	"anyOf", "oneOf", "allOf", "not", "$ref",
}

// ValidateOutputSchemaDecl validates a JTD or JSON Schema declaration for
// `--output-schema`, rejecting invalid schemas and unconstrained schemas (`true`, `{}`).
// upstream: packages/coding-agent/src/cli/output-schema.ts + tools/output-schema-validator.ts (#22397)
func ValidateOutputSchemaDecl(schema any) (errMsg string, unconstrained bool) {
	normalized, parseErr := normalizeYieldSchema(schema)
	if parseErr != nil {
		return parseErr.Error(), false
	}
	if normalized == nil {
		return "", true
	}
	if b, ok := normalized.(bool); ok {
		if b {
			return "", true
		}
		return "boolean false schema rejects all outputs", false
	}
	m, ok := normalized.(map[string]any)
	if !ok {
		return "invalid JSON schema", false
	}
	converted := convertYieldJTDToJSONSchema(m)
	if b, ok := converted.(bool); ok {
		if b {
			return "", true
		}
		return "boolean false schema rejects all outputs", false
	}
	cm, ok := converted.(map[string]any)
	if !ok {
		return "invalid JSON schema", false
	}
	if len(cm) == 0 {
		return "", true
	}
	if err := validateSchemaNodeSyntax(cm, map[uintptr]bool{}); err != nil {
		return err.Error(), false
	}
	derefed := dereferenceYieldSchema(cm)
	hasConstraint := false
	for _, k := range constrainingJSONSchemaKeys {
		if _, ok := derefed[k]; ok {
			hasConstraint = true
			break
		}
	}
	if !hasConstraint {
		return "", true
	}
	return "", false
}

func isNonNegativeIntValue(v any) bool {
	f, ok := jsonNumberFloat(v)
	return ok && !math.IsNaN(f) && !math.IsInf(f, 0) && f >= 0 && math.Trunc(f) == f
}

func hasUniqueJSONValues(vals []any) bool {
	for i := 0; i < len(vals); i++ {
		for j := i + 1; j < len(vals); j++ {
			if jsonValuesEqual(vals[i], vals[j]) {
				return false
			}
		}
	}
	return true
}

func validateSubschemaSyntax(v any, seen map[uintptr]bool) error {
	if _, ok := v.(bool); ok {
		return nil
	}
	m, ok := v.(map[string]any)
	if !ok {
		return fmt.Errorf("invalid JSON schema")
	}
	return validateSchemaNodeSyntax(m, seen)
}

func validateSchemaNodeSyntax(m map[string]any, seen map[uintptr]bool) error {
	if m == nil {
		return fmt.Errorf("invalid JSON schema")
	}
	ptr := reflect.ValueOf(m).Pointer()
	if ptr != 0 {
		if seen[ptr] {
			return nil
		}
		seen[ptr] = true
	}

	if rawT, hasT := m["type"]; hasT {
		switch tv := rawT.(type) {
		case string:
			if !validJSONSchemaTypes[tv] {
				return fmt.Errorf("invalid JSON schema type %q", tv)
			}
		case []any:
			if len(tv) == 0 {
				return fmt.Errorf("invalid JSON schema type array")
			}
			used := make(map[string]bool, len(tv))
			for _, item := range tv {
				s, ok := item.(string)
				if !ok || !validJSONSchemaTypes[s] || used[s] {
					return fmt.Errorf("invalid JSON schema type %v", item)
				}
				used[s] = true
			}
		case []string:
			if len(tv) == 0 {
				return fmt.Errorf("invalid JSON schema type array")
			}
			used := make(map[string]bool, len(tv))
			for _, s := range tv {
				if !validJSONSchemaTypes[s] || used[s] {
					return fmt.Errorf("invalid JSON schema type %q", s)
				}
				used[s] = true
			}
		default:
			return fmt.Errorf("invalid JSON schema type")
		}
	}

	for _, comb := range []string{"anyOf", "oneOf", "allOf", "prefixItems"} {
		if raw, has := m[comb]; has {
			arr, ok := raw.([]any)
			if !ok {
				return fmt.Errorf("invalid JSON schema %s", comb)
			}
			for _, item := range arr {
				if err := validateSubschemaSyntax(item, seen); err != nil {
					return err
				}
			}
		}
	}

	for _, key := range []string{"not", "if", "then", "else", "propertyNames", "contains"} {
		if raw, has := m[key]; has {
			if err := validateSubschemaSyntax(raw, seen); err != nil {
				return err
			}
		}
	}

	for _, key := range []string{"properties", "patternProperties", "$defs", "definitions", "dependentSchemas"} {
		if raw, has := m[key]; has {
			subMap, ok := raw.(map[string]any)
			if !ok {
				return fmt.Errorf("invalid JSON schema %s", key)
			}
			for _, v := range subMap {
				if err := validateSubschemaSyntax(v, seen); err != nil {
					return err
				}
			}
		}
	}

	if rawReq, hasReq := m["required"]; hasReq {
		switch rv := rawReq.(type) {
		case []any:
			used := make(map[string]bool, len(rv))
			for _, entry := range rv {
				s, ok := entry.(string)
				if !ok || used[s] {
					return fmt.Errorf("invalid JSON schema required")
				}
				used[s] = true
			}
		case []string:
			used := make(map[string]bool, len(rv))
			for _, s := range rv {
				if used[s] {
					return fmt.Errorf("invalid JSON schema required")
				}
				used[s] = true
			}
		default:
			return fmt.Errorf("invalid JSON schema required")
		}
	}

	if rawItems, hasItems := m["items"]; hasItems {
		if _, isArr := rawItems.([]any); isArr {
			return fmt.Errorf("invalid JSON schema items")
		}
		if err := validateSubschemaSyntax(rawItems, seen); err != nil {
			return err
		}
	}

	if _, has := m["additionalItems"]; has {
		return fmt.Errorf("invalid JSON schema: additionalItems is not valid in draft 2020-12")
	}
	if _, has := m["dependencies"]; has {
		return fmt.Errorf("invalid JSON schema: dependencies is not valid in draft 2020-12")
	}

	for _, key := range []string{"additionalProperties", "unevaluatedProperties", "unevaluatedItems"} {
		if raw, has := m[key]; has {
			if _, isBool := raw.(bool); !isBool {
				if err := validateSubschemaSyntax(raw, seen); err != nil {
					return err
				}
			}
		}
	}

	if rawDR, has := m["dependentRequired"]; has {
		drMap, ok := rawDR.(map[string]any)
		if !ok {
			return fmt.Errorf("invalid JSON schema dependentRequired")
		}
		for _, v := range drMap {
			switch rv := v.(type) {
			case []any:
				for _, entry := range rv {
					if _, ok := entry.(string); !ok {
						return fmt.Errorf("invalid JSON schema dependentRequired")
					}
				}
			case []string:
			default:
				return fmt.Errorf("invalid JSON schema dependentRequired")
			}
		}
	}

	if rawEnum, has := m["enum"]; has {
		switch ev := rawEnum.(type) {
		case []any:
			if len(ev) == 0 || !hasUniqueJSONValues(ev) {
				return fmt.Errorf("invalid JSON schema enum")
			}
		case []string:
			if len(ev) == 0 {
				return fmt.Errorf("invalid JSON schema enum")
			}
			used := make(map[string]bool, len(ev))
			for _, s := range ev {
				if used[s] {
					return fmt.Errorf("invalid JSON schema enum")
				}
				used[s] = true
			}
		default:
			return fmt.Errorf("invalid JSON schema enum")
		}
	}

	for _, key := range []string{"minimum", "maximum", "multipleOf"} {
		if raw, has := m[key]; has {
			f, ok := jsonNumberFloat(raw)
			if !ok || math.IsNaN(f) || math.IsInf(f, 0) {
				return fmt.Errorf("invalid JSON schema %s", key)
			}
			if key == "multipleOf" && f <= 0 {
				return fmt.Errorf("invalid JSON schema multipleOf")
			}
		}
	}
	for _, key := range []string{"exclusiveMinimum", "exclusiveMaximum"} {
		if raw, has := m[key]; has {
			if _, isBool := raw.(bool); !isBool {
				f, ok := jsonNumberFloat(raw)
				if !ok || math.IsNaN(f) || math.IsInf(f, 0) {
					return fmt.Errorf("invalid JSON schema %s", key)
				}
			}
		}
	}
	for _, key := range []string{"minLength", "maxLength", "minItems", "maxItems", "minProperties", "maxProperties", "minContains", "maxContains"} {
		if raw, has := m[key]; has && !isNonNegativeIntValue(raw) {
			return fmt.Errorf("invalid JSON schema %s", key)
		}
	}
	for _, key := range []string{"uniqueItems", "nullable", "readOnly", "writeOnly", "deprecated"} {
		if raw, has := m[key]; has {
			if _, ok := raw.(bool); !ok {
				return fmt.Errorf("invalid JSON schema %s", key)
			}
		}
	}
	if rawFmt, has := m["format"]; has {
		if _, ok := rawFmt.(string); !ok {
			return fmt.Errorf("invalid JSON schema format")
		}
	}
	if rawPat, has := m["pattern"]; has {
		pat, ok := rawPat.(string)
		if !ok {
			return fmt.Errorf("invalid JSON schema pattern")
		}
		if _, err := regexp.Compile(pat); err != nil {
			return fmt.Errorf("invalid JSON schema pattern %q: %w", pat, err)
		}
	}
	return nil
}

type validationIssue struct {
	Path            []any
	Message         string
	ExpectedTypes   []string
	Keyword         string
	FromUnionBranch bool
}

type jsonSchemaValidationCtx struct {
	root      any
	seenPairs map[string]bool
	refDepth  int
}

const maxYieldRefDepth = 64

type yieldOutputValidator struct {
	jsonSchema            any
	labelSchema           map[string]any
	requiredFields        []string
	sectionSchemas        map[string]any
	rejectUnknownSections bool
	knownSectionLabels    []string
	closedConjuncts       []map[string]any
	closedUnions          [][][]map[string]any
}

type yieldOutputValidatorResult struct {
	validator     *yieldOutputValidator
	jsonSchema    any
	normalized    any
	errMsg        string
	unconstrained bool
}

func buildYieldOutputValidator(schema any) yieldOutputValidatorResult {
	normalized, parseErr := normalizeYieldSchema(schema)
	if parseErr != nil {
		return yieldOutputValidatorResult{errMsg: parseErr.Error()}
	}
	if normalized == nil {
		return yieldOutputValidatorResult{unconstrained: true}
	}
	if b, ok := normalized.(bool); ok {
		if b {
			return yieldOutputValidatorResult{normalized: true, unconstrained: true}
		}
		return yieldOutputValidatorResult{normalized: false, errMsg: "boolean false schema rejects all outputs"}
	}
	m, ok := normalized.(map[string]any)
	if !ok {
		return yieldOutputValidatorResult{normalized: normalized, errMsg: "invalid JSON schema"}
	}
	jsonSchema := convertYieldJTDToJSONSchema(m)
	if b, ok := jsonSchema.(bool); ok {
		if b {
			return yieldOutputValidatorResult{normalized: normalized, unconstrained: true}
		}
		return yieldOutputValidatorResult{normalized: normalized, errMsg: "boolean false schema rejects all outputs"}
	}
	jm, ok := jsonSchema.(map[string]any)
	if !ok {
		return yieldOutputValidatorResult{normalized: normalized, errMsg: "invalid JSON schema"}
	}
	if err := validateSchemaNodeSyntax(jm, map[uintptr]bool{}); err != nil {
		return yieldOutputValidatorResult{normalized: normalized, errMsg: err.Error()}
	}
	derefed := dereferenceYieldSchema(jm)
	if len(jm) == 0 {
		return yieldOutputValidatorResult{normalized: normalized, jsonSchema: jm, unconstrained: true}
	}
	hasConstraint := false
	for _, k := range constrainingJSONSchemaKeys {
		if _, ok := derefed[k]; ok {
			hasConstraint = true
			break
		}
	}
	if !hasConstraint {
		return yieldOutputValidatorResult{normalized: normalized, jsonSchema: jm, unconstrained: true}
	}

	sectionSchemas := map[string]any{}
	if props, ok := derefed["properties"].(map[string]any); ok {
		for label, raw := range props {
			sectionSchema := raw
			if rm, ok := raw.(map[string]any); ok {
				if t, _ := rm["type"].(string); t == "array" && rm["items"] != nil {
					sectionSchema = rm["items"]
				}
			}
			sectionSchemas[label] = sectionSchema
		}
	}

	closedConjuncts := collectClosedTopLevelSchemas(derefed)
	closedUnions := collectClosedTopLevelUnions(derefed)
	closed := len(closedConjuncts) > 0 || len(closedUnions) > 0

	labelSet := map[string]bool{}
	var labels []string
	addLabel := func(l string) {
		if !labelSet[l] {
			labelSet[l] = true
			labels = append(labels, l)
		}
	}
	for _, c := range closedConjuncts {
		if props, ok := c["properties"].(map[string]any); ok {
			keys := make([]string, 0, len(props))
			for k := range props {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			for _, k := range keys {
				addLabel(k)
			}
		}
	}
	for _, union := range closedUnions {
		for _, variant := range union {
			for _, c := range variant {
				if props, ok := c["properties"].(map[string]any); ok {
					keys := make([]string, 0, len(props))
					for k := range props {
						keys = append(keys, k)
					}
					sort.Strings(keys)
					for _, k := range keys {
						addLabel(k)
					}
				}
			}
		}
	}

	return yieldOutputValidatorResult{
		validator: &yieldOutputValidator{
			jsonSchema:            jm,
			labelSchema:           derefed,
			requiredFields:        extractRequiredKeys(derefed),
			sectionSchemas:        sectionSchemas,
			rejectUnknownSections: closed,
			knownSectionLabels:    labels,
			closedConjuncts:       closedConjuncts,
			closedUnions:          closedUnions,
		},
		jsonSchema: jm,
		normalized: normalized,
	}
}

func (v *yieldOutputValidator) validate(value any) []validationIssue {
	return validateJSONSchema(v.jsonSchema, value, v.jsonSchema)
}

func (v *yieldOutputValidator) validateSection(labels []string, value any) ([]validationIssue, bool) {
	if len(v.sectionSchemas) == 0 && !v.hasPatternProperties() {
		return nil, false
	}
	var patProps map[string]any
	if v.labelSchema != nil {
		patProps, _ = v.labelSchema["patternProperties"].(map[string]any)
	}
	for _, label := range labels {
		if sub, ok := v.sectionSchemas[label]; ok {
			issues := validateJSONSchema(sub, value, v.jsonSchema)
			if len(issues) > 0 {
				return issues, true
			}
			continue
		}
		for pat, patSchema := range patProps {
			re, err := regexp.Compile(pat)
			if err != nil || !re.MatchString(label) {
				continue
			}
			target := patSchema
			if pm, ok := patSchema.(map[string]any); ok {
				if t, _ := pm["type"].(string); t == "array" && pm["items"] != nil {
					target = pm["items"]
				}
			}
			issues := validateJSONSchema(target, value, v.jsonSchema)
			if len(issues) > 0 {
				return issues, true
			}
		}
	}
	return nil, true
}

func (v *yieldOutputValidator) hasPatternProperties() bool {
	if v.labelSchema == nil {
		return false
	}
	pp, ok := v.labelSchema["patternProperties"].(map[string]any)
	return ok && len(pp) > 0
}

func (v *yieldOutputValidator) isKnownSection(label string) bool {
	if !v.rejectUnknownSections {
		return true
	}
	acceptedByAll := func(conjuncts []map[string]any) bool {
		for _, c := range conjuncts {
			if !schemaAcceptsSectionLabel(c, label) {
				return false
			}
		}
		return true
	}
	if !acceptedByAll(v.closedConjuncts) {
		return false
	}
	for _, variants := range v.closedUnions {
		anyVariant := false
		for _, conjuncts := range variants {
			if acceptedByAll(conjuncts) {
				anyVariant = true
				break
			}
		}
		if !anyVariant {
			return false
		}
	}
	return true
}

func (v *yieldOutputValidator) normalize(value any) any {
	return normalizeStrictOutputValue(value, v.labelSchema, v.jsonSchema)
}

func (v *yieldOutputValidator) normalizeSection(label string, value any) any {
	sub, ok := v.sectionSchemas[label]
	if !ok {
		return value
	}
	return normalizeStrictOutputValue(value, sub, v.jsonSchema)
}

func collectClosedTopLevelSchemas(m map[string]any) []map[string]any {
	if m == nil {
		return nil
	}
	var out []map[string]any
	if ap, ok := m["additionalProperties"].(bool); ok && !ap {
		out = append(out, m)
	}
	if allOf, ok := m["allOf"].([]any); ok {
		for _, raw := range allOf {
			if bm, ok := raw.(map[string]any); ok {
				out = append(out, collectClosedTopLevelSchemas(bm)...)
			}
		}
	}
	return out
}

func collectClosedTopLevelUnions(m map[string]any) [][][]map[string]any {
	if m == nil {
		return nil
	}
	var unions [][][]map[string]any
	for _, key := range []string{"oneOf", "anyOf"} {
		rawVariants, ok := m[key].([]any)
		if !ok || len(rawVariants) == 0 {
			continue
		}
		variants := make([][]map[string]any, 0, len(rawVariants))
		allClosed := true
		for _, raw := range rawVariants {
			bm, ok := raw.(map[string]any)
			if !ok {
				allClosed = false
				break
			}
			conjuncts := collectClosedTopLevelSchemas(bm)
			if len(conjuncts) == 0 {
				allClosed = false
				break
			}
			variants = append(variants, conjuncts)
		}
		if allClosed {
			unions = append(unions, variants)
		}
	}
	if allOf, ok := m["allOf"].([]any); ok {
		for _, raw := range allOf {
			if bm, ok := raw.(map[string]any); ok {
				unions = append(unions, collectClosedTopLevelUnions(bm)...)
			}
		}
	}
	return unions
}

func schemaAcceptsSectionLabel(m map[string]any, label string) bool {
	if props, ok := m["properties"].(map[string]any); ok {
		if _, has := props[label]; has {
			return true
		}
	}
	if patProps, ok := m["patternProperties"].(map[string]any); ok {
		for pat := range patProps {
			if re, err := regexp.Compile(pat); err == nil && re.MatchString(label) {
				return true
			}
		}
	}
	ap, has := m["additionalProperties"].(bool)
	return !has || ap
}

func normalizeStrictOutputValue(value any, schema any, root any) any {
	m, ok := schema.(map[string]any)
	if !ok || m == nil {
		return value
	}
	if anyOf, ok := m["anyOf"].([]any); ok && len(anyOf) == 2 {
		if m0, ok := anyOf[0].(map[string]any); ok && m0["type"] == "null" {
			return normalizeStrictOutputValue(value, anyOf[1], root)
		}
		if m1, ok := anyOf[1].(map[string]any); ok && m1["type"] == "null" {
			return normalizeStrictOutputValue(value, anyOf[0], root)
		}
	}
	if allOf, ok := m["allOf"].([]any); ok {
		for _, branch := range allOf {
			value = normalizeStrictOutputValue(value, branch, root)
		}
	}
	for _, keyword := range []string{"oneOf", "anyOf"} {
		branches, ok := m[keyword].([]any)
		if !ok {
			continue
		}
		if len(validateJSONSchema(m, value, root)) == 0 {
			return value
		}
		for _, branch := range branches {
			candidate := normalizeStrictOutputValue(value, branch, root)
			if !reflect.DeepEqual(candidate, value) && len(validateJSONSchema(m, candidate, root)) == 0 {
				return candidate
			}
		}
	}
	prefixItems, hasPrefix := m["prefixItems"].([]any)
	if arr, ok := value.([]any); ok && (hasPrefix || m["items"] != nil) {
		var normalized []any
		for idx := 0; idx < len(arr); idx++ {
			itemSchema := m["items"]
			if hasPrefix && idx < len(prefixItems) {
				itemSchema = prefixItems[idx]
			}
			item := normalizeStrictOutputValue(arr[idx], itemSchema, root)
			if reflect.DeepEqual(item, arr[idx]) {
				continue
			}
			if normalized == nil {
				normalized = slices.Clone(arr)
			}
			normalized[idx] = item
		}
		if normalized != nil {
			return normalized
		}
		return value
	}
	obj, isObj := value.(map[string]any)
	props, hasProps := m["properties"].(map[string]any)
	if !isObj || !hasProps {
		return value
	}
	reqKeys := extractRequiredKeys(m)
	var normalized map[string]any
	for key, propSchema := range props {
		val, exists := obj[key]
		if !exists {
			continue
		}
		if val == nil && !slices.Contains(reqKeys, key) && len(validateJSONSchema(propSchema, nil, root)) > 0 {
			if normalized == nil {
				normalized = make(map[string]any, len(obj))
				for okk, okv := range obj {
					normalized[okk] = okv
				}
			}
			delete(normalized, key)
			continue
		}
		prop := normalizeStrictOutputValue(val, propSchema, root)
		if reflect.DeepEqual(prop, val) {
			continue
		}
		if normalized == nil {
			normalized = make(map[string]any, len(obj))
			for okk, okv := range obj {
				normalized[okk] = okv
			}
		}
		normalized[key] = prop
	}
	if normalized != nil {
		return normalized
	}
	return value
}

func hasUnrepresentableStrictObjectMap(schema map[string]any, seen map[uintptr]bool) bool {
	if schema == nil {
		return false
	}
	ptr := reflect.ValueOf(schema).Pointer()
	if ptr != 0 {
		if seen[ptr] {
			return false
		}
		seen[ptr] = true
	}
	if pp, ok := schema["patternProperties"].(map[string]any); ok && len(pp) > 0 {
		return true
	}
	if ap, has := schema["additionalProperties"]; has {
		if b, ok := ap.(bool); ok && b {
			return true
		}
		if _, ok := ap.(map[string]any); ok {
			return true
		}
	}
	// Bare open object without properties
	if t, _ := schema["type"].(string); t == "object" {
		if _, hasProps := schema["properties"]; !hasProps {
			return true
		}
	}
	checkChild := func(v any) bool {
		if b, ok := v.(bool); ok && !b {
			return true
		}
		if b, ok := v.(bool); ok && b {
			return true
		}
		cm, ok := v.(map[string]any)
		if !ok {
			return false
		}
		if len(cm) == 0 {
			return true
		}
		return hasUnrepresentableStrictObjectMap(cm, seen)
	}
	if props, ok := schema["properties"].(map[string]any); ok {
		for _, pv := range props {
			if checkChild(pv) {
				return true
			}
		}
	}
	if items, has := schema["items"]; has && checkChild(items) {
		return true
	}
	for _, key := range []string{"prefixItems", "anyOf", "oneOf", "allOf"} {
		if arr, ok := schema[key].([]any); ok {
			for _, item := range arr {
				if checkChild(item) {
					return true
				}
			}
		}
	}
	for _, defsKey := range []string{"$defs", "definitions"} {
		if defs, ok := schema[defsKey].(map[string]any); ok {
			for _, dv := range defs {
				if dm, ok := dv.(map[string]any); ok && hasUnrepresentableStrictObjectMap(dm, seen) {
					return true
				}
			}
		}
	}
	return false
}

func isStrictCompatibleSchema(schema map[string]any) bool {
	if schema == nil || len(schema) == 0 {
		return false
	}
	return !hasUnrepresentableStrictObjectMap(schema, map[uintptr]bool{})
}

func formatAllValidationIssues(issues []validationIssue) string {
	if len(issues) == 0 {
		return "Unknown schema validation error."
	}
	parts := make([]string, 0, len(issues))
	for _, iss := range issues {
		if len(iss.Path) == 0 {
			parts = append(parts, iss.Message)
			continue
		}
		segs := make([]string, len(iss.Path))
		for i, p := range iss.Path {
			segs[i] = fmt.Sprint(p)
		}
		parts = append(parts, strings.Join(segs, "/")+": "+iss.Message)
	}
	return strings.Join(parts, "; ")
}

func formatValidationIssueHeadline(issues []validationIssue) string {
	if len(issues) == 0 {
		return ""
	}
	iss := issues[0]
	if len(iss.Path) == 0 {
		return "(root): " + iss.Message
	}
	segs := make([]string, len(iss.Path))
	for i, p := range iss.Path {
		segs[i] = fmt.Sprint(p)
	}
	return strings.Join(segs, ".") + ": " + iss.Message
}

func computeMissingRequired(required []string, value any) []string {
	if len(required) == 0 {
		return nil
	}
	if value == nil {
		return slices.Clone(required)
	}
	obj, ok := value.(map[string]any)
	if !ok {
		return nil
	}
	var missing []string
	for _, k := range required {
		if val, exists := obj[k]; !exists || val == nil {
			// Check presence: key not in obj
			if !exists {
				missing = append(missing, k)
			}
		}
	}
	return missing
}

// ValidateOutputAgainstSchema validates value against a JTD or JSON Schema
// declaration and returns missing required fields (at root) and any violation text.
func ValidateOutputAgainstSchema(schema any, value any) (missing []string, errMsg string) {
	res := buildYieldOutputValidator(schema)
	if res.errMsg != "" {
		if res.normalized == false {
			return nil, res.errMsg
		}
		return nil, res.errMsg
	}
	if res.validator == nil {
		return nil, ""
	}
	issues := res.validator.validate(value)
	if len(issues) == 0 {
		return nil, ""
	}
	return computeMissingRequired(res.validator.requiredFields, value), formatAllValidationIssues(issues)
}

func validateJSONSchema(schema any, value any, root any) []validationIssue {
	var issues []validationIssue
	ctx := &jsonSchemaValidationCtx{
		root:      root,
		seenPairs: map[string]bool{},
	}
	validateJSONSchemaNode(schema, value, nil, ctx, &issues)
	return issues
}

func resolveYieldLocalRef(root any, ref string) (any, bool) {
	if ref == "#" {
		return root, true
	}
	if !strings.HasPrefix(ref, "#/") {
		return nil, false
	}
	parts := strings.Split(ref[2:], "/")
	cur := root
	for _, raw := range parts {
		token := strings.ReplaceAll(strings.ReplaceAll(raw, "~1", "/"), "~0", "~")
		switch cv := cur.(type) {
		case map[string]any:
			next, ok := cv[token]
			if !ok {
				return nil, false
			}
			cur = next
		case []any:
			idx, err := strconv.Atoi(token)
			if err != nil || idx < 0 || idx >= len(cv) {
				return nil, false
			}
			cur = cv[idx]
		default:
			return nil, false
		}
	}
	return cur, true
}

func appendIssue(issues *[]validationIssue, path []any, msg, keyword string, expectedTypes ...string) {
	pathCopy := slices.Clone(path)
	*issues = append(*issues, validationIssue{
		Path:          pathCopy,
		Message:       msg,
		ExpectedTypes: expectedTypes,
		Keyword:       keyword,
	})
}

func isTagSelectedUnionBranch(branch any, value any) bool {
	bm, ok := branch.(map[string]any)
	if !ok {
		return false
	}
	obj, ok := value.(map[string]any)
	if !ok {
		return false
	}
	props, ok := bm["properties"].(map[string]any)
	if !ok {
		return false
	}
	matched := false
	for key, rawProp := range props {
		pm, ok := rawProp.(map[string]any)
		if !ok {
			continue
		}
		constVal, hasConst := pm["const"]
		rawEnum, hasEnum := pm["enum"]
		if !hasConst && !hasEnum {
			continue
		}
		cand, exists := obj[key]
		if !exists {
			return false
		}
		if hasConst {
			if !jsonValuesEqual(cand, constVal) {
				return false
			}
		} else if !matchesEnum(rawEnum, cand) {
			return false
		}
		matched = true
	}
	return matched
}

func getTagSelectedUnionBranch(branches []any, value any) any {
	var selected any
	for _, branch := range branches {
		if !isTagSelectedUnionBranch(branch, value) {
			continue
		}
		if selected != nil {
			return nil
		}
		selected = branch
	}
	return selected
}

func schemaTypeList(schema map[string]any) []string {
	var types []string
	switch tv := schema["type"].(type) {
	case string:
		types = []string{tv}
	case []any:
		for _, item := range tv {
			if s, ok := item.(string); ok {
				types = append(types, s)
			}
		}
	case []string:
		types = append(types, tv...)
	}
	if nullable, ok := schema["nullable"].(bool); ok && nullable && !slices.Contains(types, "null") {
		types = append(types, "null")
	}
	return types
}

func validateJSONSchemaNode(schemaAny any, value any, path []any, ctx *jsonSchemaValidationCtx, issues *[]validationIssue) bool {
	if b, ok := schemaAny.(bool); ok {
		if b {
			return true
		}
		appendIssue(issues, path, "must not match false schema", "false")
		return false
	}
	schema, ok := schemaAny.(map[string]any)
	if !ok || schema == nil {
		appendIssue(issues, path, "schema must be an object or boolean", "schema")
		return false
	}
	if len(schema) == 0 {
		return true
	}

	if ref, ok := schema["$ref"].(string); ok {
		resolved, found := resolveYieldLocalRef(ctx.root, ref)
		if !found {
			appendIssue(issues, path, "unresolved reference "+ref, "$ref")
			return false
		}
		var pairKey string
		usedPair := false
		switch v := value.(type) {
		case map[string]any:
			pairKey = fmt.Sprintf("%s:m:%x", ref, reflect.ValueOf(v).Pointer())
			usedPair = true
		case []any:
			if len(v) > 0 {
				pairKey = fmt.Sprintf("%s:s:%x", ref, reflect.ValueOf(v).Pointer())
				usedPair = true
			}
		}
		if usedPair {
			if ctx.seenPairs[pairKey] {
				return true
			}
			ctx.seenPairs[pairKey] = true
			defer delete(ctx.seenPairs, pairKey)
		} else {
			if ctx.refDepth >= maxYieldRefDepth {
				appendIssue(issues, path, "reference depth exceeded", "$ref")
				return false
			}
			ctx.refDepth++
			defer func() { ctx.refDepth-- }()
		}
		return validateJSONSchemaNode(resolved, value, path, ctx, issues)
	}

	if value == nil {
		if nullable, ok := schema["nullable"].(bool); ok && nullable {
			return true
		}
	}

	valid := true
	types := schemaTypeList(schema)
	if len(types) > 0 && !matchesJSONSchemaType(types, value) {
		appendIssue(
			issues,
			path,
			fmt.Sprintf("expected %s, received %s", strings.Join(types, " or "), jsonTypeLabel(value)),
			"type",
			types...,
		)
		return false
	}

	if rawConst, hasConst := schema["const"]; hasConst {
		if !jsonValuesEqual(rawConst, value) {
			appendIssue(issues, path, "must equal const value", "const")
			valid = false
		}
	}
	if rawEnum, hasEnum := schema["enum"]; hasEnum {
		if !matchesEnum(rawEnum, value) {
			appendIssue(issues, path, "must be one of the allowed enum values", "enum")
			valid = false
		}
	}

	if allOf, ok := schema["allOf"].([]any); ok {
		for _, branch := range allOf {
			if !validateJSONSchemaNode(branch, value, path, ctx, issues) {
				valid = false
			}
		}
	}

	for _, keyword := range []string{"anyOf", "oneOf"} {
		branches, ok := schema[keyword].([]any)
		if !ok {
			continue
		}
		matches := 0
		var firstIssues []validationIssue
		var selectedIssues []validationIssue
		selectedBranch := getTagSelectedUnionBranch(branches, value)
		for _, branch := range branches {
			var branchIssues []validationIssue
			if validateJSONSchemaNode(branch, value, path, ctx, &branchIssues) {
				matches++
				continue
			}
			if firstIssues == nil {
				firstIssues = branchIssues
			}
			if selectedBranch != nil && reflect.DeepEqual(branch, selectedBranch) {
				selectedIssues = branchIssues
			}
		}
		branchValid := (keyword == "anyOf" && matches > 0) || (keyword == "oneOf" && matches == 1)
		if !branchValid {
			if matches == 0 && len(selectedIssues) > 0 {
				*issues = append(*issues, selectedIssues...)
			} else if matches == 0 && len(firstIssues) > 0 {
				for _, bi := range firstIssues {
					bi.FromUnionBranch = true
					*issues = append(*issues, bi)
				}
			} else {
				msg := "must match at least one schema"
				if keyword == "oneOf" {
					msg = "must match exactly one schema"
				}
				appendIssue(issues, path, msg, keyword)
			}
			valid = false
		}
	}

	if notSchema, hasNot := schema["not"]; hasNot {
		var notIssues []validationIssue
		if validateJSONSchemaNode(notSchema, value, path, ctx, &notIssues) {
			appendIssue(issues, path, "must not match excluded schema", "not")
			valid = false
		}
	}

	if ifSchema, hasIf := schema["if"]; hasIf {
		var ifIssues []validationIssue
		ifOk := validateJSONSchemaNode(ifSchema, value, path, ctx, &ifIssues)
		branchKey := "else"
		if ifOk {
			branchKey = "then"
		}
		if branch, hasBranch := schema[branchKey]; hasBranch {
			if !validateJSONSchemaNode(branch, value, path, ctx, issues) {
				valid = false
			}
		}
	}

	if obj, ok := value.(map[string]any); ok {
		if !validateObjectKeywords(schema, obj, path, ctx, issues) {
			valid = false
		}
	}
	if arr, ok := value.([]any); ok {
		if !validateArrayKeywords(schema, arr, path, ctx, issues) {
			valid = false
		}
	}
	if s, ok := value.(string); ok {
		if !validateStringKeywords(schema, s, path, issues) {
			valid = false
		}
	}
	if num, ok := jsonNumberFloat(value); ok && !math.IsNaN(num) && !math.IsInf(num, 0) {
		if !validateNumberKeywords(schema, num, path, issues) {
			valid = false
		}
	}
	return valid
}

func validateObjectKeywords(schema, obj map[string]any, path []any, ctx *jsonSchemaValidationCtx, issues *[]validationIssue) bool {
	valid := true
	props, _ := schema["properties"].(map[string]any)
	for _, rk := range extractRequiredKeys(schema) {
		if _, present := obj[rk]; !present {
			appendIssue(issues, append(slices.Clone(path), rk), "is required", "required")
			valid = false
		}
	}
	if props != nil {
		propKeys := make([]string, 0, len(props))
		for k := range props {
			propKeys = append(propKeys, k)
		}
		sort.Strings(propKeys)
		for _, k := range propKeys {
			val, present := obj[k]
			if !present {
				continue
			}
			if !validateJSONSchemaNode(props[k], val, append(slices.Clone(path), k), ctx, issues) {
				valid = false
			}
		}
	}
	if propNamesSchema, hasPN := schema["propertyNames"]; hasPN {
		objKeys := make([]string, 0, len(obj))
		for k := range obj {
			objKeys = append(objKeys, k)
		}
		sort.Strings(objKeys)
		for _, k := range objKeys {
			if !validateJSONSchemaNode(propNamesSchema, k, append(slices.Clone(path), k), ctx, issues) {
				valid = false
			}
		}
	}
	known := make(map[string]bool, len(props))
	for k := range props {
		known[k] = true
	}
	if patProps, ok := schema["patternProperties"].(map[string]any); ok {
		patKeys := make([]string, 0, len(patProps))
		for p := range patProps {
			patKeys = append(patKeys, p)
		}
		sort.Strings(patKeys)
		for _, pat := range patKeys {
			re, err := regexp.Compile(pat)
			if err != nil {
				appendIssue(issues, path, "invalid patternProperties regex "+pat, "patternProperties")
				valid = false
				continue
			}
			objKeys := make([]string, 0, len(obj))
			for k := range obj {
				objKeys = append(objKeys, k)
			}
			sort.Strings(objKeys)
			for _, k := range objKeys {
				if !re.MatchString(k) {
					continue
				}
				known[k] = true
				if !validateJSONSchemaNode(patProps[pat], obj[k], append(slices.Clone(path), k), ctx, issues) {
					valid = false
				}
			}
		}
	}
	if depReq, ok := schema["dependentRequired"].(map[string]any); ok {
		for key, rawDeps := range depReq {
			if _, present := obj[key]; !present {
				continue
			}
			var deps []string
			switch dv := rawDeps.(type) {
			case []any:
				for _, item := range dv {
					if s, ok := item.(string); ok {
						deps = append(deps, s)
					}
				}
			case []string:
				deps = dv
			}
			for _, dep := range deps {
				if _, present := obj[dep]; !present {
					appendIssue(issues, append(slices.Clone(path), dep), fmt.Sprintf("is required when %q is present", key), "dependentRequired")
					valid = false
				}
			}
		}
	}
	if depSchemas, ok := schema["dependentSchemas"].(map[string]any); ok {
		for key, depSchema := range depSchemas {
			if _, present := obj[key]; !present {
				continue
			}
			if !validateJSONSchemaNode(depSchema, obj, path, ctx, issues) {
				valid = false
			}
		}
	}
	if addProp, hasAdd := schema["additionalProperties"]; hasAdd {
		objKeys := make([]string, 0, len(obj))
		for k := range obj {
			if !known[k] {
				objKeys = append(objKeys, k)
			}
		}
		sort.Strings(objKeys)
		if apBool, ok := addProp.(bool); ok {
			if !apBool {
				for _, k := range objKeys {
					appendIssue(issues, append(slices.Clone(path), k), "must not be present", "additionalProperties")
					valid = false
				}
			}
		} else {
			for _, k := range objKeys {
				if !validateJSONSchemaNode(addProp, obj[k], append(slices.Clone(path), k), ctx, issues) {
					valid = false
				}
			}
		}
	}
	if minP, ok := schemaFloat(schema["minProperties"]); ok && float64(len(obj)) < minP {
		appendIssue(issues, path, fmt.Sprintf("must have at least %v properties", minP), "minProperties")
		valid = false
	}
	if maxP, ok := schemaFloat(schema["maxProperties"]); ok && float64(len(obj)) > maxP {
		appendIssue(issues, path, fmt.Sprintf("must have at most %v properties", maxP), "maxProperties")
		valid = false
	}
	return valid
}

func validateArrayKeywords(schema map[string]any, arr []any, path []any, ctx *jsonSchemaValidationCtx, issues *[]validationIssue) bool {
	valid := true
	if minI, ok := schemaFloat(schema["minItems"]); ok && float64(len(arr)) < minI {
		appendIssue(issues, path, fmt.Sprintf("must have at least %v items", minI), "minItems")
		valid = false
	}
	if maxI, ok := schemaFloat(schema["maxItems"]); ok && float64(len(arr)) > maxI {
		appendIssue(issues, path, fmt.Sprintf("must have at most %v items", maxI), "maxItems")
		valid = false
	}
	if unique, ok := schema["uniqueItems"].(bool); ok && unique {
		for i := 0; i < len(arr); i++ {
			for j := i + 1; j < len(arr); j++ {
				if jsonValuesEqual(arr[i], arr[j]) {
					appendIssue(issues, append(slices.Clone(path), j), "must be unique", "uniqueItems")
					valid = false
				}
			}
		}
	}
	prefixItems, hasPrefix := schema["prefixItems"].([]any)
	items, hasItems := schema["items"]
	if hasItems {
		if _, isArr := items.([]any); isArr {
			appendIssue(issues, path, "array-valued items is not valid in JSON Schema 2020-12; use prefixItems", "items")
			return false
		}
	}
	if hasPrefix {
		for idx, elem := range arr {
			childPath := append(slices.Clone(path), idx)
			if idx < len(prefixItems) {
				if !validateJSONSchemaNode(prefixItems[idx], elem, childPath, ctx, issues) {
					valid = false
				}
			} else if hasItems {
				if !validateJSONSchemaNode(items, elem, childPath, ctx, issues) {
					valid = false
				}
			}
		}
	} else if hasItems {
		for idx, elem := range arr {
			childPath := append(slices.Clone(path), idx)
			if !validateJSONSchemaNode(items, elem, childPath, ctx, issues) {
				valid = false
			}
		}
	}
	if containsSchema, hasContains := schema["contains"]; hasContains {
		minContains := 1.0
		if mc, ok := schemaFloat(schema["minContains"]); ok {
			minContains = mc
		}
		maxContains := math.Inf(1)
		if xc, ok := schemaFloat(schema["maxContains"]); ok {
			maxContains = xc
		}
		count := 0.0
		for idx, elem := range arr {
			var cIssues []validationIssue
			if validateJSONSchemaNode(containsSchema, elem, append(slices.Clone(path), idx), ctx, &cIssues) {
				count++
			}
		}
		if count < minContains {
			appendIssue(issues, path, fmt.Sprintf("must contain at least %v matching item(s)", minContains), "contains")
			valid = false
		}
		if count > maxContains {
			appendIssue(issues, path, fmt.Sprintf("must contain at most %v matching item(s)", maxContains), "maxContains")
			valid = false
		}
	}
	return valid
}

func validateStringKeywords(schema map[string]any, s string, path []any, issues *[]validationIssue) bool {
	valid := true
	runeLen := len([]rune(s))
	if minL, ok := schemaFloat(schema["minLength"]); ok && float64(runeLen) < minL {
		appendIssue(issues, path, fmt.Sprintf("must be at least %v characters", minL), "minLength")
		valid = false
	}
	if maxL, ok := schemaFloat(schema["maxLength"]); ok && float64(runeLen) > maxL {
		appendIssue(issues, path, fmt.Sprintf("must be at most %v characters", maxL), "maxLength")
		valid = false
	}
	if pat, ok := schema["pattern"].(string); ok {
		re, err := regexp.Compile(pat)
		if err != nil {
			appendIssue(issues, path, "schema pattern is invalid", "pattern")
			valid = false
		} else if !re.MatchString(s) {
			appendIssue(issues, path, "must match pattern", "pattern")
			valid = false
		}
	}
	return valid
}

func validateNumberKeywords(schema map[string]any, num float64, path []any, issues *[]validationIssue) bool {
	valid := true
	if minV, ok := schemaFloat(schema["minimum"]); ok && num < minV {
		appendIssue(issues, path, fmt.Sprintf("must be >= %v", minV), "minimum")
		valid = false
	}
	if maxV, ok := schemaFloat(schema["maximum"]); ok && num > maxV {
		appendIssue(issues, path, fmt.Sprintf("must be <= %v", maxV), "maximum")
		valid = false
	}
	if exMin, ok := schemaFloat(schema["exclusiveMinimum"]); ok && num <= exMin {
		appendIssue(issues, path, fmt.Sprintf("must be > %v", exMin), "exclusiveMinimum")
		valid = false
	} else if exBool, ok := schema["exclusiveMinimum"].(bool); ok && exBool {
		if minV, ok := schemaFloat(schema["minimum"]); ok && num <= minV {
			appendIssue(issues, path, fmt.Sprintf("must be > %v", minV), "exclusiveMinimum")
			valid = false
		}
	}
	if exMax, ok := schemaFloat(schema["exclusiveMaximum"]); ok && num >= exMax {
		appendIssue(issues, path, fmt.Sprintf("must be < %v", exMax), "exclusiveMaximum")
		valid = false
	} else if exBool, ok := schema["exclusiveMaximum"].(bool); ok && exBool {
		if maxV, ok := schemaFloat(schema["maximum"]); ok && num >= maxV {
			appendIssue(issues, path, fmt.Sprintf("must be < %v", maxV), "exclusiveMaximum")
			valid = false
		}
	}
	if mult, ok := schemaFloat(schema["multipleOf"]); ok && mult > 0 {
		quotient := num / mult
		if math.Abs(quotient-math.Round(quotient)) > 1e-9 {
			appendIssue(issues, path, fmt.Sprintf("must be a multiple of %v", mult), "multipleOf")
			valid = false
		}
	}
	return valid
}

func extractRequiredKeys(m map[string]any) []string {
	var out []string
	switch req := m["required"].(type) {
	case []any:
		for _, item := range req {
			if s, ok := item.(string); ok {
				out = append(out, s)
			}
		}
	case []string:
		out = append(out, req...)
	}
	return out
}

func matchesEnum(rawEnum, value any) bool {
	switch ev := rawEnum.(type) {
	case []any:
		for _, item := range ev {
			if jsonValuesEqual(item, value) {
				return true
			}
		}
	case []string:
		if s, ok := value.(string); ok {
			for _, item := range ev {
				if item == s {
					return true
				}
			}
		}
	}
	return false
}

func jsonValuesEqual(a, b any) bool {
	ba, ea := json.Marshal(a)
	bb, eb := json.Marshal(b)
	return ea == nil && eb == nil && string(ba) == string(bb)
}

func matchesJSONSchemaType(rawType, value any) bool {
	checkOne := func(t string) bool {
		switch t {
		case "null":
			return value == nil
		case "boolean":
			_, ok := value.(bool)
			return ok
		case "string":
			_, ok := value.(string)
			return ok
		case "number":
			f, ok := jsonNumberFloat(value)
			return ok && !math.IsNaN(f) && !math.IsInf(f, 0)
		case "integer":
			f, ok := jsonNumberFloat(value)
			return ok && !math.IsNaN(f) && !math.IsInf(f, 0) && math.Trunc(f) == f
		case "array":
			_, ok := value.([]any)
			return ok
		case "object":
			_, ok := value.(map[string]any)
			return ok
		default:
			return false
		}
	}
	switch tv := rawType.(type) {
	case string:
		return checkOne(tv)
	case []string:
		for _, s := range tv {
			if checkOne(s) {
				return true
			}
		}
	case []any:
		for _, item := range tv {
			if s, ok := item.(string); ok && checkOne(s) {
				return true
			}
		}
	}
	return false
}

func jsonTypeLabel(value any) string {
	if value == nil {
		return "null"
	}
	switch v := value.(type) {
	case bool:
		return "boolean"
	case string:
		return "string"
	case int, int64, float64, json.Number:
		if f, ok := jsonNumberFloat(v); ok && math.Trunc(f) == f && !math.IsNaN(f) && !math.IsInf(f, 0) {
			return "integer"
		}
		return "number"
	case []any:
		return "array"
	case map[string]any:
		return "object"
	default:
		return fmt.Sprintf("%T", value)
	}
}

func jsonNumberFloat(v any) (float64, bool) {
	switch n := v.(type) {
	case int:
		return float64(n), true
	case int64:
		return float64(n), true
	case float64:
		return n, true
	case json.Number:
		f, err := n.Float64()
		return f, err == nil
	default:
		return 0, false
	}
}

func schemaFloat(v any) (float64, bool) {
	return jsonNumberFloat(v)
}

// yieldToolDescription renders prompts/tools/yield.md for either normal or workpool mode.
func yieldToolDescription(hasOutputSchema, workPool bool) string {
	if workPool {
		return strings.TrimSpace(`Submit ONE workpool item at a time as ` + "`{ key, data }`" + ` or ` + "`{ key, error }`" + `:
- ` + "`key`" + `: its 1-based number.
- ` + "`data`" + `: the self-contained outcome/evidence value.
- ` + "`error`" + `: a failure reason.

The result tells you which keys remain. The final key ends the turn automatically.
NEVER submit multiple items together.`)
	}
	base := `Submit subagent output: ` + "`{ data: <your output> }`" + ` for success, ` + "`{ error: \"message\" }`" + ` for failure.
Never both; never a bare payload outside ` + "`data`" + `.

Omit ` + "`type`" + ` for the usual single terminal result.
Pass ` + "`type: [\"<field>\"]`" + ` with ` + "`data`" + ` to submit an incremental, non-terminal section that accumulates.
A data-less ` + "`type: \"result\"`" + ` finalizes previously submitted sections; it is invalid when none were submitted.`
	if hasOutputSchema {
		base += "\nThe terminal `data` MUST be the full object matching the output schema."
	}
	return base
}

var placeholderYieldErrors = map[string]bool{
	"ignore":         true,
	"ignored":        true,
	"n/a":            true,
	"none":           true,
	"not applicable": true,
	"null":           true,
	"placeholder":    true,
	"undefined":      true,
	"unused":         true,
}

// nonStructuralStrictSchemaKeys mirrors omp's `NON_STRUCTURAL_SCHEMA_KEYS`
// stripped during strict-mode sanitization (`packages/ai/src/utils/schema/fields.ts:98-140`).
var nonStructuralStrictSchemaKeys = map[string]bool{
	"format":                true,
	"pattern":               true,
	"minLength":             true,
	"maxLength":             true,
	"minimum":               true,
	"maximum":               true,
	"exclusiveMinimum":      true,
	"exclusiveMaximum":      true,
	"minItems":              true,
	"maxItems":              true,
	"uniqueItems":           true,
	"multipleOf":            true,
	"$schema":               true,
	"examples":              true,
	"default":               true,
	"title":                 true,
	"$comment":              true,
	"if":                    true,
	"then":                  true,
	"else":                  true,
	"not":                   true,
	"unevaluatedProperties": true,
	"unevaluatedItems":      true,
	"patternProperties":     true,
	"minProperties":         true,
	"maxProperties":         true,
	"propertyNames":         true,
	"dependentRequired":     true,
	"dependentSchemas":      true,
	"dependencies":          true,
	"contentEncoding":       true,
	"contentMediaType":      true,
	"contentSchema":         true,
	"deprecated":            true,
	"readOnly":              true,
	"writeOnly":             true,
	"$id":                   true,
	"$anchor":               true,
}

var yieldJTDPrimitiveToJSONType = map[string]string{
	"boolean":   "boolean",
	"string":    "string",
	"timestamp": "string",
	"float32":   "number",
	"float64":   "number",
	"int8":      "integer",
	"uint8":     "integer",
	"int16":     "integer",
	"uint16":    "integer",
	"int32":     "integer",
	"uint32":    "integer",
}

var yieldJTDOnlyPrimitiveTypes = map[string]bool{
	"timestamp": true,
	"float32":   true,
	"float64":   true,
	"int8":      true,
	"uint8":     true,
	"int16":     true,
	"uint16":    true,
	"int32":     true,
	"uint32":    true,
}

var yieldJTDKeywords = map[string]bool{
	"definitions":          true,
	"metadata":             true,
	"nullable":             true,
	"ref":                  true,
	"type":                 true,
	"enum":                 true,
	"elements":             true,
	"properties":           true,
	"optionalProperties":   true,
	"additionalProperties": true,
	"values":               true,
	"discriminator":        true,
	"mapping":              true,
}

func isYieldJTDDocument(v any) bool {
	m, ok := v.(map[string]any)
	if !ok {
		return false
	}
	for k := range m {
		if !yieldJTDKeywords[k] {
			return false
		}
	}
	if rawT, hasT := m["type"]; hasT {
		s, ok := rawT.(string)
		if !ok {
			return false
		}
		if _, known := yieldJTDPrimitiveToJSONType[s]; !known {
			return false
		}
	}
	if rawNullable, hasN := m["nullable"]; hasN {
		if _, ok := rawNullable.(bool); !ok {
			return false
		}
	}
	if rawAP, hasAP := m["additionalProperties"]; hasAP {
		if _, ok := rawAP.(bool); !ok {
			return false
		}
	}
	if rawRef, hasRef := m["ref"]; hasRef {
		if _, ok := rawRef.(string); !ok {
			return false
		}
	}
	if rawDisc, hasDisc := m["discriminator"]; hasDisc {
		if _, ok := rawDisc.(string); !ok {
			return false
		}
	}
	if rawEnum, hasE := m["enum"]; hasE {
		switch ev := rawEnum.(type) {
		case []any:
			for _, item := range ev {
				if _, ok := item.(string); !ok {
					return false
				}
			}
		case []string:
		default:
			return false
		}
	}
	if elems, has := m["elements"]; has && !isYieldJTDDocument(elems) {
		return false
	}
	if vals, has := m["values"]; has && !isYieldJTDDocument(vals) {
		return false
	}
	for _, mk := range []string{"properties", "optionalProperties", "definitions", "mapping"} {
		sub, has := m[mk]
		if !has {
			continue
		}
		sm, ok := sub.(map[string]any)
		if !ok {
			return false
		}
		for _, child := range sm {
			if !isYieldJTDDocument(child) {
				return false
			}
		}
	}
	return true
}

func isYieldJTDSchema(v any) bool {
	m, ok := v.(map[string]any)
	if !ok {
		return false
	}
	for _, k := range []string{"elements", "values", "optionalProperties", "discriminator", "ref"} {
		if _, has := m[k]; has {
			return true
		}
	}
	if t, ok := m["type"].(string); ok && yieldJTDOnlyPrimitiveTypes[t] {
		return true
	}
	if _, hasProps := m["properties"]; hasProps {
		if _, hasType := m["type"]; !hasType {
			return isYieldJTDDocument(m)
		}
	}
	return false
}

func isUnambiguousYieldJTDSchema(m map[string]any) bool {
	for _, k := range []string{"elements", "values", "optionalProperties"} {
		if _, ok := m[k].(map[string]any); ok {
			return true
		}
	}
	if _, ok := m["ref"].(string); ok {
		return true
	}
	if t, ok := m["type"].(string); ok && yieldJTDOnlyPrimitiveTypes[t] {
		return true
	}
	disc, hasDisc := m["discriminator"].(string)
	mapping, hasMapping := m["mapping"].(map[string]any)
	if !hasDisc || disc == "" || !hasMapping {
		return false
	}
	for _, variant := range mapping {
		vm, ok := variant.(map[string]any)
		if !ok {
			return false
		}
		hasForm := false
		for _, fk := range []string{"properties", "optionalProperties"} {
			if raw, has := vm[fk]; has {
				if _, isMap := raw.(map[string]any); !isMap {
					return false
				}
				hasForm = true
			}
		}
		if !hasForm {
			return false
		}
	}
	return true
}

var jtdSubschemaKeywords = map[string]bool{
	"not": true, "if": true, "then": true, "else": true,
	"items": true, "contains": true, "propertyNames": true,
	"additionalProperties": true, "unevaluatedProperties": true,
	"unevaluatedItems": true, "contentSchema": true,
}

var jtdSubschemaListKeywords = map[string]bool{
	"allOf": true, "anyOf": true, "oneOf": true, "prefixItems": true,
}

var jtdSubschemaMapKeywords = map[string]bool{
	"properties": true, "patternProperties": true, "$defs": true,
	"definitions": true, "dependentSchemas": true,
}

func normalizeYieldJSONSchemaNode(schema any, seen map[uintptr]bool) any {
	m, ok := schema.(map[string]any)
	if !ok || m == nil {
		return schema
	}
	ptr := reflect.ValueOf(m).Pointer()
	if ptr != 0 {
		if seen[ptr] {
			return schema
		}
		seen[ptr] = true
	}
	if isUnambiguousYieldJTDSchema(m) {
		return convertYieldJTDNode(m)
	}
	var copied map[string]any
	ensureCopy := func() map[string]any {
		if copied == nil {
			copied = make(map[string]any, len(m))
			for k, v := range m {
				copied[k] = v
			}
		}
		return copied
	}
	for k, val := range m {
		switch {
		case jtdSubschemaKeywords[k]:
			mapped := normalizeYieldJSONSchemaNode(val, seen)
			if !sameAnyRef(mapped, val) {
				ensureCopy()[k] = mapped
			}
		case jtdSubschemaListKeywords[k]:
			if arr, ok := val.([]any); ok {
				var arrCopy []any
				for i, item := range arr {
					mapped := normalizeYieldJSONSchemaNode(item, seen)
					if !sameAnyRef(mapped, item) {
						if arrCopy == nil {
							arrCopy = slices.Clone(arr)
						}
						arrCopy[i] = mapped
					}
				}
				if arrCopy != nil {
					ensureCopy()[k] = arrCopy
				}
			}
		case jtdSubschemaMapKeywords[k]:
			if subMap, ok := val.(map[string]any); ok {
				var mapCopy map[string]any
				for sk, sv := range subMap {
					mapped := normalizeYieldJSONSchemaNode(sv, seen)
					if !sameAnyRef(mapped, sv) {
						if mapCopy == nil {
							mapCopy = make(map[string]any, len(subMap))
							for okk, okv := range subMap {
								mapCopy[okk] = okv
							}
						}
						mapCopy[sk] = mapped
					}
				}
				if mapCopy != nil {
					ensureCopy()[k] = mapCopy
				}
			}
		}
	}
	if copied != nil {
		return copied
	}
	return m
}

func sameAnyRef(a, b any) bool {
	if a == nil && b == nil {
		return true
	}
	if a == nil || b == nil {
		return false
	}
	va, vb := reflect.ValueOf(a), reflect.ValueOf(b)
	if va.Type() != vb.Type() {
		return false
	}
	switch va.Kind() {
	case reflect.Map, reflect.Slice, reflect.Pointer:
		return va.Pointer() == vb.Pointer()
	default:
		return reflect.DeepEqual(a, b)
	}
}

// convertYieldJTDToJSONSchema converts a JTD schema to JSON Schema, matching
// omp's `jtdToJsonSchema` (`tools/jtd-to-json-schema.ts:37-193`).
func convertYieldJTDToJSONSchema(schema any) any {
	m, ok := schema.(map[string]any)
	if !ok {
		return schema
	}
	if isYieldJTDSchema(m) {
		return convertYieldJTDNode(m)
	}
	return normalizeYieldJSONSchemaNode(m, map[uintptr]bool{})
}

func convertYieldJTDNode(schema any) map[string]any {
	m, ok := schema.(map[string]any)
	if !ok {
		return map[string]any{}
	}
	var converted map[string]any
	switch {
	case m["enum"] != nil:
		converted = map[string]any{"enum": m["enum"]}
	case m["elements"] != nil:
		converted = map[string]any{"type": "array", "items": convertYieldJTDNode(m["elements"])}
	case m["type"] != nil:
		t, _ := m["type"].(string)
		if jt, known := yieldJTDPrimitiveToJSONType[t]; known {
			converted = map[string]any{"type": jt}
		} else {
			converted = map[string]any{"type": t}
		}
	case m["values"] != nil:
		converted = map[string]any{"type": "object", "additionalProperties": convertYieldJTDNode(m["values"])}
	case m["properties"] != nil || m["optionalProperties"] != nil:
		props := map[string]any{}
		var req []string
		if pm, ok := m["properties"].(map[string]any); ok {
			keys := make([]string, 0, len(pm))
			for k := range pm {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			for _, k := range keys {
				props[k] = convertYieldJTDNode(pm[k])
				req = append(req, k)
			}
		}
		if om, ok := m["optionalProperties"].(map[string]any); ok {
			for k, v := range om {
				props[k] = convertYieldJTDNode(v)
			}
		}
		converted = map[string]any{
			"type":                 "object",
			"properties":           props,
			"additionalProperties": false,
		}
		if len(req) > 0 {
			converted["required"] = req
		}
	case m["discriminator"] != nil && m["mapping"] != nil:
		if disc, ok := m["discriminator"].(string); ok {
			if mapping, ok := m["mapping"].(map[string]any); ok {
				tags := make([]string, 0, len(mapping))
				for tag := range mapping {
					tags = append(tags, tag)
				}
				sort.Strings(tags)
				variants := make([]any, 0, len(tags))
				for _, tag := range tags {
					vc := convertYieldJTDNode(mapping[tag])
					props := map[string]any{}
					if existing, ok := vc["properties"].(map[string]any); ok {
						for pk, pv := range existing {
							props[pk] = pv
						}
					}
					props[disc] = map[string]any{"const": tag}
					req := extractRequiredKeys(vc)
					if !slices.Contains(req, disc) {
						req = append(req, disc)
					}
					vc["properties"] = props
					vc["required"] = req
					variants = append(variants, vc)
				}
				converted = map[string]any{"oneOf": variants}
			}
		}
		if converted == nil {
			converted = map[string]any{}
		}
	case m["ref"] != nil:
		if r, ok := m["ref"].(string); ok {
			converted = map[string]any{"$ref": "#/$defs/" + r}
		} else {
			converted = map[string]any{}
		}
	default:
		converted = map[string]any{}
	}
	if b, ok := m["nullable"].(bool); ok && b {
		converted = map[string]any{"anyOf": []any{converted, map[string]any{"type": "null"}}}
	}
	if defs, ok := m["definitions"].(map[string]any); ok && len(defs) > 0 {
		jdefs := make(map[string]any, len(defs))
		for dk, dv := range defs {
			jdefs[dk] = convertYieldJTDNode(dv)
		}
		converted["$defs"] = jdefs
	}
	return converted
}

// yieldOrderedHintObject converts a JSON Schema map into an `*sdk.OrderedObject`
// that marshals standard JSON Schema keywords in omp's canonical authored order
// (`type`, `properties`, `items`, `required`, `additionalProperties`, `anyOf`, ...)
// rather than Go's alphabetical map sort.
func yieldOrderedHintObject(v any) any {
	return yieldOrderedHintObjectSeen(v, map[uintptr]bool{}, 0)
}

func yieldOrderedHintObjectSeen(v any, seen map[uintptr]bool, depth int) any {
	if depth > 128 {
		return map[string]any{}
	}
	switch tv := v.(type) {
	case map[string]any:
		if len(tv) == 0 {
			return sdk.NewOrderedObject()
		}
		ptr := reflect.ValueOf(tv).Pointer()
		if ptr != 0 {
			if seen[ptr] {
				return sdk.NewOrderedObject()
			}
			seen[ptr] = true
			defer delete(seen, ptr)
		}
		preferred := []string{"type", "description", "properties", "items", "required", "additionalProperties", "enum", "anyOf", "oneOf", "allOf"}
		used := make(map[string]bool, len(tv))
		pairs := make([]any, 0, len(tv)*2)
		for _, k := range preferred {
			if val, ok := tv[k]; ok {
				used[k] = true
				if k == "properties" {
					if pm, ok := val.(map[string]any); ok {
						pairs = append(pairs, k, yieldOrderedPropsMapSeen(pm, seen, depth+1))
						continue
					}
				}
				pairs = append(pairs, k, yieldOrderedHintObjectSeen(val, seen, depth+1))
			}
		}
		rest := make([]string, 0, len(tv))
		for k := range tv {
			if !used[k] {
				rest = append(rest, k)
			}
		}
		sort.Strings(rest)
		for _, k := range rest {
			pairs = append(pairs, k, yieldOrderedHintObjectSeen(tv[k], seen, depth+1))
		}
		return sdk.NewOrderedObject(pairs...)
	case []any:
		out := make([]any, len(tv))
		for i, item := range tv {
			out[i] = yieldOrderedHintObjectSeen(item, seen, depth+1)
		}
		return out
	default:
		return v
	}
}

func yieldOrderedPropsMapSeen(pm map[string]any, seen map[uintptr]bool, depth int) *sdk.OrderedObject {
	keys := make([]string, 0, len(pm))
	for k := range pm {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	pairs := make([]any, 0, len(keys)*2)
	for _, k := range keys {
		pairs = append(pairs, k, yieldOrderedHintObjectSeen(pm[k], seen, depth+1))
	}
	return sdk.NewOrderedObject(pairs...)
}

// formatYieldSchema matches omp's `formatSchema` in `tools/yield.ts:44-52`.
// When schema is a JSON string, omp parses it via `normalizeSchema` and passes
// the resulting object (or raw string if invalid) to `formatSchema`. Here we
// preserve JSON Schema keyword order (`type, properties, required, ...`) when
// formatting a Go map (which otherwise sorts alphabetically).
func formatYieldSchema(schema any) string {
	if schema == nil {
		return "No schema provided."
	}
	if s, ok := schema.(string); ok {
		return s
	}
	b, err := json.MarshalIndent(yieldOrderedHintObject(schema), "", "  ")
	if err != nil {
		return "[unserializable schema]"
	}
	return string(b)
}

// sanitizeYieldSchemaForStrictMode mirrors omp's `sanitizeSchemaForStrictMode`
// (`packages/ai/src/utils/schema/normalize.ts:1649-1890`) for `yield`'s `data`
// schema: strips non-structural keys and `additionalProperties`, recurses into
// `properties`/`items`/`anyOf`/`oneOf`/`allOf`, handles `type` arrays, and writes `type` last.
func sanitizeYieldSchemaForStrictMode(schema map[string]any) *sdk.OrderedObject {
	return sanitizeYieldSchemaWithSeen(schema, map[uintptr]bool{})
}

func sanitizeYieldSchemaWithSeen(schema map[string]any, seen map[uintptr]bool) *sdk.OrderedObject {
	if schema == nil {
		return sdk.NewOrderedObject()
	}
	ptr := reflect.ValueOf(schema).Pointer()
	if ptr != 0 {
		if seen[ptr] {
			return sdk.NewOrderedObject()
		}
		seen[ptr] = true
		defer delete(seen, ptr)
	}
	var typeArray []string
	switch tv := schema["type"].(type) {
	case []any:
		for _, item := range tv {
			if s, ok := item.(string); ok {
				typeArray = append(typeArray, s)
			}
		}
	case []string:
		typeArray = append(typeArray, tv...)
	}
	if len(typeArray) > 0 {
		base := make(map[string]any, len(schema))
		for k, v := range schema {
			if k == "type" {
				continue
			}
			base[k] = v
		}
		desc, hasDesc := base["description"].(string)
		delete(base, "description")
		variants := make([]any, 0, len(typeArray))
		for _, vt := range typeArray {
			variant := make(map[string]any, len(base)+1)
			for k, v := range base {
				if vt != "object" && (k == "properties" || k == "required" || k == "additionalProperties") {
					continue
				}
				if vt != "array" && k == "items" {
					continue
				}
				variant[k] = v
			}
			variant["type"] = vt
			variants = append(variants, sanitizeYieldSchemaWithSeen(variant, seen))
		}
		if len(variants) == 1 {
			if so, ok := variants[0].(*sdk.OrderedObject); ok {
				if hasDesc {
					return cloneOrderedWithDescription(so, desc)
				}
				return so
			}
		}
		pairs := []any{"anyOf", variants}
		if hasDesc {
			pairs = append(pairs, "description", desc)
		}
		return sdk.NewOrderedObject(pairs...)
	}

	pairs := make([]any, 0, len(schema)*2)
	keys := make([]string, 0, len(schema))
	for k := range schema {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var typeVal string
	hasType := false
	if t, ok := schema["type"].(string); ok {
		typeVal = t
		hasType = true
	}
	for _, k := range keys {
		if nonStructuralStrictSchemaKeys[k] || k == "type" || k == "const" || k == "nullable" || k == "additionalProperties" {
			continue
		}
		v := schema[k]
		switch k {
		case "properties":
			if pm, ok := v.(map[string]any); ok {
				pkeys := make([]string, 0, len(pm))
				for pk := range pm {
					pkeys = append(pkeys, pk)
				}
				sort.Strings(pkeys)
				ppairs := make([]any, 0, len(pkeys)*2)
				for _, pk := range pkeys {
					if child, ok := pm[pk].(map[string]any); ok {
						ppairs = append(ppairs, pk, sanitizeYieldSchemaWithSeen(child, seen))
					} else {
						ppairs = append(ppairs, pk, pm[pk])
					}
				}
				pairs = append(pairs, "properties", sdk.NewOrderedObject(ppairs...))
				continue
			}
		case "items":
			if child, ok := v.(map[string]any); ok {
				pairs = append(pairs, "items", sanitizeYieldSchemaWithSeen(child, seen))
				continue
			}
		case "prefixItems", "anyOf", "oneOf", "allOf":
			if arr, ok := v.([]any); ok {
				out := make([]any, len(arr))
				for i, entry := range arr {
					if child, ok := entry.(map[string]any); ok {
						out[i] = sanitizeYieldSchemaWithSeen(child, seen)
					} else {
						out[i] = entry
					}
				}
				pairs = append(pairs, k, out)
				continue
			}
		}
		pairs = append(pairs, k, v)
	}
	if hasType {
		pairs = append(pairs, "type", typeVal)
	} else if _, hasProps := schema["properties"].(map[string]any); hasProps {
		pairs = append(pairs, "type", "object")
	} else if _, hasItems := schema["items"]; hasItems {
		pairs = append(pairs, "type", "array")
	} else if _, hasPrefix := schema["prefixItems"]; hasPrefix {
		pairs = append(pairs, "type", "array")
	}
	return sdk.NewOrderedObject(pairs...)
}

// withYieldSectionVariants mirrors omp's `withSectionVariants`
// (`tools/yield.ts:204-230`): for an object schema with `properties`, wraps
// the full object plus each unique property schema (and array `items` schema)
// in `{description, anyOf: [...]}` so incremental section yields validate.
func withYieldSectionVariants(fullObj *sdk.OrderedObject, description string) *sdk.OrderedObject {
	tVal, _ := fullObj.Get("type")
	if tVal != "object" {
		return cloneOrderedWithDescription(fullObj, description)
	}
	rawProps, hasProps := fullObj.Get("properties")
	if !hasProps {
		return cloneOrderedWithDescription(fullObj, description)
	}
	propObj, ok := rawProps.(*sdk.OrderedObject)
	if !ok || propObj == nil {
		return cloneOrderedWithDescription(fullObj, description)
	}
	branches := make([]any, 0, len(propObj.Keys())+1)
	seen := make(map[string]bool)
	add := func(s any) {
		if s == nil {
			return
		}
		b, err := json.Marshal(s)
		if err != nil {
			return
		}
		key := string(b)
		if seen[key] {
			return
		}
		seen[key] = true
		branches = append(branches, s)
	}
	add(fullObj)
	for _, name := range propObj.Keys() {
		prop, _ := propObj.Get(name)
		add(prop)
		if po, ok := prop.(*sdk.OrderedObject); ok && po != nil {
			if pt, _ := po.Get("type"); pt == "array" {
				if items, hasItems := po.Get("items"); hasItems {
					add(items)
				}
			}
		}
	}
	if len(branches) <= 1 {
		return cloneOrderedWithDescription(fullObj, description)
	}
	return sdk.NewOrderedObject("description", description, "anyOf", branches)
}

func cloneOrderedWithDescription(obj *sdk.OrderedObject, description string) *sdk.OrderedObject {
	pairs := make([]any, 0, len(obj.Keys())*2+2)
	for _, k := range obj.Keys() {
		if k == "description" {
			continue
		}
		v, _ := obj.Get(k)
		pairs = append(pairs, k, v)
	}
	pairs = append(pairs, "description", description)
	return sdk.NewOrderedObject(pairs...)
}

var derefSchemaMapKeys = map[string]bool{
	"properties": true, "patternProperties": true, "dependencies": true, "dependentSchemas": true,
}

var derefSchemaArrayKeys = map[string]bool{
	"anyOf": true, "oneOf": true, "allOf": true, "prefixItems": true,
}

var derefSchemaValueKeys = map[string]bool{
	"items": true, "additionalItems": true, "contains": true, "contentSchema": true,
	"propertyNames": true, "if": true, "then": true, "else": true, "not": true,
	"additionalProperties": true, "unevaluatedItems": true, "unevaluatedProperties": true,
}

// dereferenceYieldSchema inlines local `#/$defs/<Name>` and `#/definitions/<Name>`
// pointers and strips `$defs`/`definitions` from the root, matching omp's
// `dereferenceJsonSchema` (`packages/ai/src/utils/schema/dereference.ts:14-131`).
// Literal JSON keywords (`const`, `enum`, `default`, `examples`) are left opaque.
func dereferenceYieldSchema(schema map[string]any) map[string]any {
	_, hasDefs := schema["$defs"]
	_, hasDefinitions := schema["definitions"]
	if !hasDefs && !hasDefinitions {
		return schema
	}
	seenPtrs := map[uintptr]bool{}
	var walk func(v any, visiting map[string]bool) any
	walkKeyword := func(key string, val any, visiting map[string]bool) any {
		switch {
		case derefSchemaMapKeys[key]:
			if sm, ok := val.(map[string]any); ok {
				out := make(map[string]any, len(sm))
				for k, v := range sm {
					out[k] = walk(v, visiting)
				}
				return out
			}
		case derefSchemaArrayKeys[key]:
			if arr, ok := val.([]any); ok {
				out := make([]any, len(arr))
				for i, item := range arr {
					out[i] = walk(item, visiting)
				}
				return out
			}
		case key == "items":
			if arr, ok := val.([]any); ok {
				out := make([]any, len(arr))
				for i, item := range arr {
					out[i] = walk(item, visiting)
				}
				return out
			}
			return walk(val, visiting)
		case derefSchemaValueKeys[key]:
			return walk(val, visiting)
		}
		return val
	}
	resolveRef := func(ref string) map[string]any {
		var defsKey, name string
		if strings.HasPrefix(ref, "#/$defs/") {
			defsKey = "$defs"
			name = strings.TrimPrefix(ref, "#/$defs/")
		} else if strings.HasPrefix(ref, "#/definitions/") {
			defsKey = "definitions"
			name = strings.TrimPrefix(ref, "#/definitions/")
		} else {
			return nil
		}
		if strings.Contains(name, "/") {
			return nil
		}
		name = strings.ReplaceAll(strings.ReplaceAll(name, "~1", "/"), "~0", "~")
		defs, _ := schema[defsKey].(map[string]any)
		if defs == nil {
			return nil
		}
		target, _ := defs[name].(map[string]any)
		return target
	}
	walk = func(v any, visiting map[string]bool) any {
		tv, ok := v.(map[string]any)
		if !ok || tv == nil {
			return v
		}
		ptr := reflect.ValueOf(tv).Pointer()
		if ptr != 0 {
			if seenPtrs[ptr] {
				return map[string]any{}
			}
			seenPtrs[ptr] = true
			defer delete(seenPtrs, ptr)
		}
		if ref, ok := tv["$ref"].(string); ok {
			if visiting[ref] {
				return map[string]any{}
			}
			target := resolveRef(ref)
			if target == nil {
				return tv
			}
			visiting[ref] = true
			inlined, _ := walk(target, visiting).(map[string]any)
			delete(visiting, ref)
			if inlined == nil {
				return map[string]any{}
			}
			hasSiblings := false
			for k := range tv {
				if k != "$ref" && k != "$defs" && k != "definitions" {
					hasSiblings = true
					break
				}
			}
			if !hasSiblings {
				return inlined
			}
			merged := make(map[string]any, len(inlined)+len(tv))
			for k, val := range inlined {
				merged[k] = val
			}
			for k, val := range tv {
				if k == "$ref" || k == "$defs" || k == "definitions" {
					continue
				}
				merged[k] = walkKeyword(k, val, visiting)
			}
			return merged
		}
		out := make(map[string]any, len(tv))
		for k, val := range tv {
			if k == "$defs" || k == "definitions" {
				continue
			}
			out[k] = walkKeyword(k, val, visiting)
		}
		return out
	}
	res, _ := walk(schema, map[string]bool{}).(map[string]any)
	if res == nil {
		return schema
	}
	return res
}

func hasUnresolvedYieldRefs(v any) bool {
	switch tv := v.(type) {
	case []any:
		for _, item := range tv {
			if hasUnresolvedYieldRefs(item) {
				return true
			}
		}
		return false
	case map[string]any:
		if _, ok := tv["$ref"].(string); ok {
			return true
		}
		for k, val := range tv {
			if k == "const" || k == "default" || k == "enum" || k == "examples" {
				continue
			}
			if hasUnresolvedYieldRefs(val) {
				return true
			}
		}
		return false
	default:
		return false
	}
}

func looseYieldRecordSchema(description string) map[string]any {
	return map[string]any{
		"type":                 "object",
		"additionalProperties": true,
		"description":          description,
	}
}

// buildYieldDataSchema builds the `data` property schema for `yield`, matching
// omp's `YieldTool` constructor (`tools/yield.ts:382-458`):
//   - `nil` (no schema): loose object with "Structured JSON output (no schema specified)"
//   - `false` / invalid schema: loose object with invalid-schema description
//   - `true` (unconstrained): `{ description: "Structured output matching the schema:\ntrue" }`
//   - object/JTD/JSON-string schema: converts JTD to JSON Schema, dereferences
//     local `$ref`, sanitizes for strict mode, and adds `withSectionVariants`
//     (`anyOf: [fullObject, ...propertySchemas]`) alongside the formatted hint.
func buildYieldDataSchema(outputSchema any) any {
	if outputSchema == nil {
		return looseYieldRecordSchema("Structured JSON output (no schema specified)")
	}
	normalized, parseErr := normalizeYieldSchema(outputSchema)
	if parseErr != nil {
		return looseYieldRecordSchema("Structured JSON output (output schema invalid; accepting unconstrained object): " + parseErr.Error())
	}
	if b, ok := normalized.(bool); ok {
		if !b {
			return looseYieldRecordSchema("Structured JSON output (output schema invalid; accepting unconstrained object): boolean false schema rejects all outputs")
		}
		return map[string]any{
			"description": "Structured output matching the schema:\ntrue",
		}
	}
	valRes := buildYieldOutputValidator(normalized)
	if valRes.errMsg != "" {
		return looseYieldRecordSchema("Structured JSON output (output schema invalid; accepting unconstrained object): " + valRes.errMsg)
	}
	jsonSchema := valRes.jsonSchema
	if jsonSchema == nil {
		jsonSchema = convertYieldJTDToJSONSchema(normalized)
	}
	hint := formatYieldSchema(jsonSchema)
	desc := "Structured output matching the schema:\n" + hint
	schemaMap, ok := jsonSchema.(map[string]any)
	if !ok {
		return map[string]any{
			"description": desc,
		}
	}
	derefed := dereferenceYieldSchema(schemaMap)
	if hasUnresolvedYieldRefs(derefed) {
		return looseYieldRecordSchema("Structured JSON output (schema processing failed: schema contains unresolved $ref after dereferencing)")
	}
	if len(derefed) == 0 {
		return map[string]any{
			"description": desc,
		}
	}
	sanitized := sanitizeYieldSchemaForStrictMode(derefed)
	return withYieldSectionVariants(sanitized, desc)
}

// assertSupportedYieldRootFields mirrors omp's `assertSupportedRootFields`
// (`tools/yield.ts:265-276`), rejecting unknown non-nil root fields that
// would otherwise be dropped silently.
func assertSupportedYieldRootFields(params sdk.Schema, args map[string]any) string {
	declared, _ := params["properties"].(map[string]any)
	var unsupported []string
	for k, v := range args {
		if v == nil {
			continue
		}
		if _, ok := declared[k]; !ok {
			unsupported = append(unsupported, fmt.Sprintf("%q", k))
		}
	}
	if len(unsupported) == 0 {
		return ""
	}
	sort.Strings(unsupported)
	var allowed []string
	for k := range declared {
		allowed = append(allowed, fmt.Sprintf("%q", k))
	}
	sort.Strings(allowed)
	return fmt.Sprintf(
		`yield arguments carry unsupported root field(s) %s; nothing was submitted. Allowed root fields: %s. Put the entire output inside `+"`data`"+`. Submit success as {"data":<your output>} or failure as {"error":"message"}.`,
		strings.Join(unsupported, ", "),
		strings.Join(allowed, ", "),
	)
}

// YieldToolOptions configures BuildYieldToolDefinitionWithOptions.
type YieldToolOptions struct {
	OutputSchema   any
	WorkPoolItems  []WorkPoolYieldItem
	SchemaMode     string // "strict" or "permissive"
	ValidateInTool bool   // enforce output schema + 3-retry budget inside Execute
	GetForcedFinal func() bool
	OnYield        func(item YieldItem, terminal bool)
	RegisterReset  func(reset func())
}

// BuildYieldToolDefinition constructs the `yield` CustomTool passed into a structured
// child session or workpool worker.
// upstream: packages/coding-agent/src/tools/yield.ts:232-295,353-439
func BuildYieldToolDefinition(outputSchema any, workPoolItems []WorkPoolYieldItem, onYield func(item YieldItem, terminal bool)) sdk.ToolDefinition {
	return BuildYieldToolDefinitionWithOptions(YieldToolOptions{
		OutputSchema:  outputSchema,
		WorkPoolItems: workPoolItems,
		OnYield:       onYield,
	})
}

func formatYieldLabels(labels []string) string {
	if len(labels) == 0 {
		return `""`
	}
	quoted := make([]string, len(labels))
	for i, l := range labels {
		quoted[i] = fmt.Sprintf("%q", l)
	}
	return strings.Join(quoted, ", ")
}

func parseYieldTypeArg(raw any) (typeVal any, labels []string, isIncremental bool, errMsg string) {
	if raw == nil {
		return nil, nil, false, ""
	}
	switch tv := raw.(type) {
	case string:
		trimmed := strings.TrimSpace(tv)
		if trimmed != "" {
			return trimmed, nil, false, ""
		}
		return tv, nil, false, ""
	case []string:
		if len(tv) == 0 {
			return nil, nil, false, "type must be a string or non-empty array of strings"
		}
		out := make([]string, 0, len(tv))
		for _, s := range tv {
			if trimmed := strings.TrimSpace(s); trimmed != "" {
				out = append(out, trimmed)
			} else {
				out = append(out, s)
			}
		}
		return out, out, true, ""
	case []any:
		if len(tv) == 0 {
			return nil, nil, false, "type must be a string or non-empty array of strings"
		}
		out := make([]string, 0, len(tv))
		for _, item := range tv {
			s, ok := item.(string)
			if !ok {
				return nil, nil, false, "type must be a string or non-empty array of strings"
			}
			if trimmed := strings.TrimSpace(s); trimmed != "" {
				out = append(out, trimmed)
			} else {
				out = append(out, s)
			}
		}
		return out, out, true, ""
	default:
		return nil, nil, false, "type must be a string or non-empty array of strings"
	}
}

func parseYieldErrorArg(raw any, hasData bool) (string, string) {
	if raw == nil {
		return "", ""
	}
	s, ok := raw.(string)
	if !ok {
		return "", "error must be a string"
	}
	trimmed := strings.TrimSpace(s)
	if trimmed == "" {
		return "", ""
	}
	if hasData && placeholderYieldErrors[strings.ToLower(trimmed)] {
		return "", ""
	}
	return trimmed, ""
}

func renderDataErrorConflictMessage(errStr string, typeVal any, workPoolKey int, isWorkPool bool) string {
	errJSONBytes, _ := json.Marshal(errStr)
	errJSON := string(errJSONBytes)
	if isWorkPool {
		failBytes, _ := json.Marshal(map[string]any{"key": workPoolKey, "error": errStr})
		return fmt.Sprintf(
			"workpool yield requires exactly one of data or error (got error %s).\n\nResubmit exactly one outcome, keeping the same `key`:\n- For success, resend `{\"key\":%d,\"data\":<your output>}`.\n- For failure, resend only `%s`.",
			errJSON, workPoolKey, string(failBytes),
		)
	}
	failBytes, _ := json.Marshal(map[string]any{"error": errStr})
	resend := "`{\"data\":<your output>}`"
	if typeVal != nil {
		tb, _ := json.Marshal(typeVal)
		resend = fmt.Sprintf("`{\"type\":%s,\"data\":<your output>}`", string(tb))
	}
	return fmt.Sprintf(
		"yield cannot contain both data and error (got error %s).\n\nResubmit exactly one outcome:\n- For success, resend the same payload without `error`, keeping the same `type` if you sent one: %s.\n- For failure, resend only `%s`.",
		errJSON, resend, string(failBytes),
	)
}

func jsonContainerEnd(s string, start int) int {
	if start < 0 || start >= len(s) {
		return -1
	}
	open := s[start]
	var closeCh byte
	if open == '{' {
		closeCh = '}'
	} else if open == '[' {
		closeCh = ']'
	} else {
		return -1
	}
	depth := 0
	inString := false
	escaped := false
	for i := start; i < len(s); i++ {
		c := s[i]
		if inString {
			if escaped {
				escaped = false
				continue
			}
			if c == '\\' {
				escaped = true
				continue
			}
			if c == '"' {
				inString = false
			}
			continue
		}
		if c == '"' {
			inString = true
			continue
		}
		if c == open {
			depth++
		} else if c == closeCh {
			depth--
			if depth == 0 {
				return i + 1
			}
		}
	}
	return -1
}

func renderMalformedJSONHint(value string, parseErr error, expectedTypes []string) string {
	start := -1
	for i := 0; i < len(value); i++ {
		switch value[i] {
		case ' ', '\t', '\n', '\r':
		default:
			start = i
		}
		if start != -1 {
			break
		}
	}
	if start == -1 {
		return ""
	}
	first := value[start]
	if first != '{' && first != '[' {
		return ""
	}
	shape := "object"
	if first == '[' {
		shape = "array"
	}
	expectedShape := "object or array"
	if len(expectedTypes) > 0 {
		if slices.Contains(expectedTypes, shape) {
			expectedShape = shape
		} else if shape == "object" {
			expectedShape = "array"
		} else {
			expectedShape = "object"
		}
	}

	end := jsonContainerEnd(value, start)
	if end != -1 && end < len(value) {
		var prefix any
		if json.Unmarshal([]byte(value[:end]), &prefix) == nil && prefix != nil {
			previewEnd := end + 32
			ellipsis := ""
			if previewEnd < len(value) {
				ellipsis = "…"
			} else {
				previewEnd = len(value)
			}
			pb, _ := json.Marshal(value[end:previewEnd])
			return fmt.Sprintf(
				" `data` is a string of malformed JSON: the value is complete after %d characters, but more follow: %s%s. Send `data` as the %s itself, not a JSON string.",
				end, string(pb), ellipsis, expectedShape,
			)
		}
	}
	errText := "invalid JSON"
	if parseErr != nil {
		errText = parseErr.Error()
	}
	return fmt.Sprintf(
		" `data` is a string of malformed JSON: %s. Send `data` as the %s itself, not a JSON string.",
		errText, expectedShape,
	)
}

func renderYieldSchemaRetryHint(remaining int, strict bool) string {
	remText := "this is the final retry"
	if remaining > 0 {
		remText = fmt.Sprintf("%d retry attempt(s) remain", remaining)
	}
	consequence := "the schema constraint is dropped"
	if strict {
		consequence = "the run is set to fail with a schema violation"
	}
	return fmt.Sprintf(" Call yield again with the corrected shape — %s before %s.", remText, consequence)
}

func renderYieldSchemaOverriddenReply(strict bool, failureCount int, replaceable bool) string {
	if !strict {
		return fmt.Sprintf("Result submitted (schema validation overridden after %d failed attempt(s)).", failureCount)
	}
	rep := ""
	if replaceable {
		rep = "unless a later `yield` replaces it (the whole result in `data`, or, for a single-value field, the corrected section), "
	}
	return fmt.Sprintf("Result recorded after %d failed attempt(s), but it fails the schema: %sthe run fails with a schema violation.", failureCount, rep)
}

func parseStringifiedJSONValue(value any) any {
	s, ok := value.(string)
	if !ok {
		return value
	}
	trimmed := strings.TrimSpace(s)
	if trimmed == "" || (!strings.HasPrefix(trimmed, "{") && !strings.HasPrefix(trimmed, "[")) {
		return value
	}
	var parsed any
	if err := json.Unmarshal([]byte(trimmed), &parsed); err != nil {
		return value
	}
	return parsed
}

func recoverYieldSubmittedData(value any, validator *yieldOutputValidator) any {
	if validator != nil && len(validator.validate(value)) == 0 {
		return value
	}
	return parseStringifiedJSONValue(value)
}

// BuildYieldToolDefinitionWithOptions constructs the `yield` CustomTool with
// optional in-tool schema enforcement and retry budget.
func BuildYieldToolDefinitionWithOptions(opts YieldToolOptions) sdk.ToolDefinition {
	outputSchema := opts.OutputSchema
	workPoolItems := opts.WorkPoolItems
	onYield := opts.OnYield
	isWorkPool := len(workPoolItems) > 0
	var params sdk.Schema
	if isWorkPool {
		// The pooled shape is batch-independent on purpose: a retained worker
		// runs many batches, and a schema keyed to one batch's item numbers
		// changed the tool bytes at every batch of a different size, so the
		// provider wrote the worker's whole conversation to its prompt cache
		// again. The batch message lists the valid numbers; execution rejects
		// any other (tools/yield.ts WORK_POOL_YIELD_PARAMETERS, v19.8.8).
		params = sdk.Schema{
			"type":                 "object",
			"additionalProperties": false,
			"description":          "submit one workpool item outcome",
			"properties": map[string]any{
				"key": map[string]any{
					"type":        "integer",
					"minimum":     1,
					"description": "1-based number of an item in the current workpool batch",
				},
				"data":  map[string]any{"description": "Self-contained outcome and evidence for this item"},
				"error": map[string]any{"type": "string", "description": "Failure reason for this item"},
			},
			"required": []string{"key"},
		}
	} else {
		params = sdk.Schema{
			"type":                 "object",
			"additionalProperties": false,
			"description":          "submit data or error",
			"properties": map[string]any{
				"type": map[string]any{
					"anyOf": []any{
						map[string]any{"type": "string"},
						map[string]any{"type": "array", "minItems": 1, "items": map[string]any{"type": "string"}},
					},
					"description": "Optional result type. A non-empty string array labels an incremental section; a string is terminal and, without data, finalizes the submitted sections.",
				},
				"data":  buildYieldDataSchema(outputSchema),
				"error": map[string]any{"type": "string", "description": "Failure reason; mutually exclusive with data"},
			},
			"required": []string{},
		}
	}

	var mu sync.Mutex
	submittedKeys := map[int]bool{}
	hasSections := false
	schemaValidationFailures := 0
	emptyResultFailures := 0
	const maxSchemaRetries = 3
	const maxEmptyResultRetries = 3
	strictMode := strings.EqualFold(opts.SchemaMode, "strict")
	valRes := buildYieldOutputValidator(outputSchema)
	validateInTool := opts.ValidateInTool && valRes.validator != nil && valRes.errMsg == ""
	strictCompatible := false
	if valRes.validator != nil && valRes.errMsg == "" {
		if jm, ok := valRes.jsonSchema.(map[string]any); ok {
			derefed := dereferenceYieldSchema(jm)
			if hasUnresolvedYieldRefs(derefed) {
				validateInTool = false
			} else {
				strictCompatible = isStrictCompatibleSchema(jm)
			}
		}
	}

	if opts.RegisterReset != nil {
		opts.RegisterReset(func() {
			mu.Lock()
			hasSections = false
			schemaValidationFailures = 0
			emptyResultFailures = 0
			mu.Unlock()
		})
	}

	return sdk.ToolDefinition{
		Name:        "yield",
		Label:       "Yield",
		Description: yieldToolDescription(outputSchema != nil, isWorkPool),
		Parameters:  params,
		Execute: func(_ sdk.Context, args map[string]any) (any, error) {
			mu.Lock()
			defer mu.Unlock()

			if msg := assertSupportedYieldRootFields(params, args); msg != "" {
				return sdk.ToolResult{Content: msg, IsError: true}, nil
			}

			if isWorkPool {
				rawKey, ok := args["key"]
				if !ok {
					return sdk.ToolResult{Content: "yield requires integer `key` (1-based item number).", IsError: true}, nil
				}
				var key int
				switch k := rawKey.(type) {
				case float64:
					if math.Trunc(k) != k {
						return sdk.ToolResult{Content: "yield `key` must be a 1-based integer.", IsError: true}, nil
					}
					key = int(k)
				case int:
					key = k
				default:
					return sdk.ToolResult{Content: "yield `key` must be a 1-based integer.", IsError: true}, nil
				}
				var matched *WorkPoolYieldItem
				for i := range workPoolItems {
					if workPoolItems[i].Index == key {
						matched = &workPoolItems[i]
						break
					}
				}
				if matched == nil {
					return sdk.ToolResult{Content: fmt.Sprintf("unknown workpool key %d.", key), IsError: true}, nil
				}
				if submittedKeys[key] {
					return sdk.ToolResult{Content: fmt.Sprintf("key %d already submitted.", key), IsError: true}, nil
				}
				dataVal, hasData := args["data"]
				if dataVal == nil {
					hasData = false
				}
				errStr, errTypeErr := parseYieldErrorArg(args["error"], hasData)
				if errTypeErr != "" {
					return sdk.ToolResult{Content: errTypeErr, IsError: true}, nil
				}
				if hasData && errStr != "" {
					return sdk.ToolResult{
						Content: renderDataErrorConflictMessage(errStr, nil, matched.Index, true),
						IsError: true,
					}, nil
				}
				if !hasData && errStr == "" {
					return sdk.ToolResult{Content: "workpool yield requires exactly one of data or error", IsError: true}, nil
				}
				submittedKeys[key] = true
				emptyResultFailures = 0
				var remaining []string
				for _, it := range workPoolItems {
					if !submittedKeys[it.Index] {
						remaining = append(remaining, itoa(int64(it.Index)))
					}
				}
				complete := len(remaining) == 0
				item := YieldItem{
					Data:     dataVal,
					HasData:  hasData,
					Status:   "success",
					Error:    errStr,
					Type:     []string{matched.ID},
					Complete: complete,
				}
				if errStr != "" {
					item.Data = map[string]any{"error": errStr}
					item.HasData = true
				}
				if onYield != nil {
					onYield(item, complete)
				}
				msg := fmt.Sprintf("Item %d submitted. Remaining item(s): %s.", key, strings.Join(remaining, ", "))
				if complete {
					msg = fmt.Sprintf("Item %d submitted. All workpool items are complete; ending this turn.", key)
				}
				return sdk.ToolResult{
					Content: msg,
					Details: map[string]any{
						"data":     item.Data,
						"status":   item.Status,
						"error":    item.Error,
						"type":     item.Type,
						"complete": complete,
					},
				}, nil
			}

			// Normal subagent / structured yield.
			dataVal, hasData := args["data"]
			if dataVal == nil {
				hasData = false
			}
			errStr, errTypeErr := parseYieldErrorArg(args["error"], hasData)
			if errTypeErr != "" {
				return sdk.ToolResult{Content: errTypeErr, IsError: true}, nil
			}
			typeVal, labels, isIncremental, typeErr := parseYieldTypeArg(args["type"])
			if typeErr != "" {
				return sdk.ToolResult{Content: typeErr, IsError: true}, nil
			}
			// `["result"]` means the finalize marker unless the schema has a `result` field.
			if isIncremental && len(labels) == 1 && labels[0] == "result" &&
				(valRes.validator == nil || !slices.Contains(valRes.validator.knownSectionLabels, "result")) {
				isIncremental = false
				labels = nil
				typeVal = "result"
			}

			if errStr != "" && hasData {
				return sdk.ToolResult{
					Content: renderDataErrorConflictMessage(errStr, typeVal, 0, false),
					IsError: true,
				}, nil
			}

			finalizesSections := errStr == "" && !hasData && typeVal != nil && !isIncremental && hasSections
			if errStr == "" && !hasData && !finalizesSections {
				if emptyResultFailures >= maxEmptyResultRetries {
					attemptCount := emptyResultFailures + 1
					emptyResultFailures = 0
					abortErr := fmt.Sprintf(
						"yield result stayed empty after %d consecutive attempt(s); aborting child instead of retrying forever. Submit success as {\"data\":<your output>} or failure as {\"error\":\"message\"}.",
						attemptCount,
					)
					item := YieldItem{Data: nil, HasData: false, Status: "aborted", Error: abortErr, Type: typeVal}
					if onYield != nil {
						onYield(item, true)
					}
					return sdk.ToolResult{
						Content: "Task aborted: " + abortErr,
						Details: map[string]any{
							"data":   nil,
							"status": "aborted",
							"error":  abortErr,
							"type":   typeVal,
						},
					}, nil
				}
				emptyResultFailures++
				remaining := maxEmptyResultRetries - emptyResultFailures
				var reason string
				if isIncremental {
					reason = fmt.Sprintf("Section %s carries no `data`.", formatYieldLabels(labels))
				} else if typeVal != nil {
					reason = "A data-less `type` only finalizes sections submitted since the last complete result (if any), and there are none. Send the result in `data`."
				} else {
					reason = "yield must contain either `data` or `error`."
				}
				return sdk.ToolResult{
					Content: fmt.Sprintf(
						"%s Submit success as {\"data\":<your output>} or failure as {\"error\":\"message\"}. Empty result retries remaining before abort: %d.",
						reason, remaining,
					),
					IsError: true,
				}, nil
			}

			if errStr != "" {
				emptyResultFailures = 0
				item := YieldItem{Status: "aborted", Error: errStr, Type: typeVal}
				if onYield != nil {
					onYield(item, true)
				}
				return sdk.ToolResult{
					Content: "Task aborted: " + errStr,
					Details: map[string]any{"status": "aborted", "error": errStr, "type": typeVal},
				}, nil
			}

			if isIncremental && valRes.validator != nil && valRes.validator.rejectUnknownSections {
				var unknown []string
				for _, l := range labels {
					if !valRes.validator.isKnownSection(l) {
						unknown = append(unknown, l)
					}
				}
				if len(unknown) > 0 {
					validLabels := "none"
					if len(valRes.validator.knownSectionLabels) > 0 {
						validLabels = formatYieldLabels(valRes.validator.knownSectionLabels)
					}
					return sdk.ToolResult{
						Content: fmt.Sprintf(
							"Section %s uses unknown incremental yield label(s): %s. Resubmit with one of the schema's labels: %s.",
							formatYieldLabels(labels), formatYieldLabels(unknown), validLabels,
						),
						IsError: true,
					}, nil
				}
			}

			normalizeVal := func(val any) any {
				if !strictCompatible || valRes.validator == nil {
					return val
				}
				if isIncremental && len(labels) == 1 {
					return valRes.validator.normalizeSection(labels[0], val)
				}
				if !isIncremental {
					return valRes.validator.normalize(val)
				}
				return val
			}
			if hasData {
				dataVal = normalizeVal(dataVal)
			}

			overridden := false
			schemaFailureCount := 0
			if !finalizesSections && validateInTool {
				validateVal := func(val any) ([]validationIssue, bool) {
					if isIncremental {
						return valRes.validator.validateSection(labels, val)
					}
					return valRes.validator.validate(val), true
				}
				issues, ran := validateVal(dataVal)
				jsonStringHint := ""
				var jsonParseErr error
				if ran && len(issues) > 0 {
					if s, ok := dataVal.(string); ok {
						var decoded any
						if err := json.Unmarshal([]byte(s), &decoded); err != nil {
							jsonParseErr = err
						} else if decoded != nil {
							normDecoded := normalizeVal(decoded)
							reIssues, reRan := validateVal(normDecoded)
							if !reRan || len(reIssues) == 0 {
								dataVal = normDecoded
								issues = nil
							} else {
								hasRootTypeIssue := false
								for _, iss := range issues {
									if len(iss.Path) == 0 && iss.Keyword == "type" {
										hasRootTypeIssue = true
										break
									}
								}
								if hasRootTypeIssue {
									issues = reIssues
									jsonStringHint = " Send `data` as the decoded value, not a JSON string."
								}
							}
						}
					}
				}
				if ran && len(issues) > 0 {
					if schemaValidationFailures < maxSchemaRetries {
						schemaValidationFailures++
						remaining := maxSchemaRetries - schemaValidationFailures
						retryHint := renderYieldSchemaRetryHint(remaining, strictMode)
						scope := "Output"
						if isIncremental {
							scope = "Section " + formatYieldLabels(labels)
						}
						elementsHint := ""
						if isIncremental {
							if arr, ok := dataVal.([]any); ok && len(arr) > 0 {
								allElemValid := true
								for _, elem := range arr {
									ei, eRan := validateVal(elem)
									if eRan && len(ei) > 0 {
										allElemValid = false
										break
									}
								}
								if allElemValid {
									elementsHint = " Send one element per call."
								}
							}
						}
						if jsonParseErr != nil {
							if s, ok := dataVal.(string); ok {
								for _, iss := range issues {
									if len(iss.Path) == 0 && iss.Keyword == "type" &&
										(slices.Contains(iss.ExpectedTypes, "object") || slices.Contains(iss.ExpectedTypes, "array")) {
										var exp []string
										if !iss.FromUnionBranch {
											exp = iss.ExpectedTypes
										}
										jsonStringHint = renderMalformedJSONHint(s, jsonParseErr, exp)
										break
									}
								}
							}
						}
						return sdk.ToolResult{
							Content: fmt.Sprintf(
								"%s does not match schema: %s.%s%s%s",
								scope, formatAllValidationIssues(issues), jsonStringHint, elementsHint, retryHint,
							),
							IsError: true,
						}, nil
					}
					schemaFailureCount = schemaValidationFailures + 1
					overridden = true
				}
			}

			emptyResultFailures = 0
			if hasData {
				schemaValidationFailures = 0
			}
			if isIncremental {
				hasSections = true
				item := YieldItem{Data: dataVal, HasData: true, Status: "success", Type: labels, SchemaOverridden: overridden}
				if onYield != nil {
					onYield(item, false)
				}
				details := map[string]any{"data": dataVal, "status": "success", "type": labels}
				msg := fmt.Sprintf("Section [%s] recorded.", strings.Join(labels, ", "))
				if overridden {
					details["schemaOverridden"] = true
					forced := opts.GetForcedFinal != nil && opts.GetForcedFinal()
					msg = renderYieldSchemaOverriddenReply(strictMode, schemaFailureCount, !forced)
				}
				return sdk.ToolResult{
					Content: msg,
					Details: details,
				}, nil
			}

			if finalizesSections {
				item := YieldItem{Status: "success", Type: typeVal}
				if onYield != nil {
					onYield(item, true)
				}
				return sdk.ToolResult{
					Content: "Result finalized.",
					Details: map[string]any{"status": "success", "type": typeVal},
				}, nil
			}

			// A complete result supersedes prior incremental sections (#22458).
			hasSections = false
			item := YieldItem{Data: dataVal, HasData: true, Status: "success", Type: typeVal, SchemaOverridden: overridden}
			if onYield != nil {
				onYield(item, true)
			}
			details := map[string]any{"data": dataVal, "status": "success", "type": typeVal}
			msg := "Result submitted."
			if overridden {
				details["schemaOverridden"] = true
				msg = renderYieldSchemaOverriddenReply(strictMode, schemaFailureCount, false)
			}
			return sdk.ToolResult{
				Content: msg,
				Details: details,
			}, nil
		},
	}
}

// FinalizeSubprocessOutputResult is the finalized text, exit code, and structured metadata
// for a subagent run.
// upstream: packages/coding-agent/src/task/executor.ts:744
type FinalizeSubprocessOutputResult struct {
	RawOutput        string
	ExitCode         int
	Stderr           string
	AbortedViaYield  bool
	HasYield         bool
	StructuredOutput *StructuredSubagentOutput
}

func buildSchemaViolationOutcome(message string, missing []string, data any) (rawOutput string, stderr string, exitCode int) {
	headline := "schema_violation: " + message
	if len(missing) > 0 {
		headline = "schema_violation: missing required fields: " + strings.Join(missing, ", ")
	}
	payload := map[string]any{
		"error":           "schema_violation",
		"message":         message,
		"missingRequired": missing,
		"data":            data,
	}
	b, err := json.MarshalIndent(payload, "", "  ")
	if err != nil {
		rawOutput = fmt.Sprintf(`{"error":"schema_violation","message":%q}`, headline)
	} else {
		rawOutput = string(b)
	}
	return rawOutput, headline, 1
}

// FinalizeSubprocessOutput resolves yield payloads or final assistant prose into the
// subagent's settled output and exit status.
// upstream: packages/coding-agent/src/task/executor.ts:793
func FinalizeSubprocessOutput(
	rawOutput string,
	exitCode int,
	stderr string,
	doneAborted bool,
	signalAborted bool,
	yieldItems []YieldItem,
	outputSchema any,
	schemaMode string,
	schemaSource string,
) FinalizeSubprocessOutputResult {
	if schemaMode == "" {
		schemaMode = "permissive"
	}
	if schemaSource == "" {
		if outputSchema == nil {
			schemaSource = "none"
		} else {
			schemaSource = "session"
		}
	}
	includeStructured := schemaSource != "none"
	hasYield := len(yieldItems) > 0
	hadFailureBeforeYield := exitCode != 0 && strings.TrimSpace(stderr) != ""
	res := FinalizeSubprocessOutputResult{
		RawOutput: rawOutput,
		ExitCode:  exitCode,
		Stderr:    stderr,
		HasYield:  hasYield,
	}
	valRes := buildYieldOutputValidator(outputSchema)

	if hasYield {
		last := yieldItems[len(yieldItems)-1]
		if last.Status == "aborted" {
			res.AbortedViaYield = true
			res.ExitCode = 0
			if last.Error != "" {
				res.Stderr = last.Error
			} else {
				res.Stderr = "Subagent aborted task"
			}
			b, _ := json.MarshalIndent(map[string]any{"aborted": true, "error": last.Error}, "", "  ")
			res.RawOutput = string(b)
			return res
		}

		assembled := AssembleYieldResult(yieldItems, ExtractSectionShapes(outputSchema))
		if assembled == nil || assembled.MissingData {
			if rawOutput != "" {
				res.RawOutput = SubagentWarningNullYield + "\n\n" + rawOutput
			} else {
				res.RawOutput = SubagentWarningNullYield
			}
			if includeStructured {
				res.StructuredOutput = &StructuredSubagentOutput{
					Source: schemaSource,
					Mode:   schemaMode,
					Status: "invalid",
					Error:  SubagentWarningNullYield,
				}
				if schemaMode == "strict" {
					var req []string
					if valRes.validator != nil {
						req = valRes.validator.requiredFields
					}
					res.RawOutput, res.Stderr, res.ExitCode = buildSchemaViolationOutcome(SubagentWarningNullYield, req, nil)
				}
			}
			return res
		}

		submittedData := recoverYieldSubmittedData(assembled.Data, valRes.validator)
		completeData := submittedData
		if schemaMode == "strict" && valRes.validator != nil {
			completeData = valRes.validator.normalize(submittedData)
		}

		var issues []validationIssue
		if valRes.validator != nil {
			issues = valRes.validator.validate(completeData)
		}
		var failureMsg string
		var missing []string
		if len(issues) > 0 {
			failureMsg = formatValidationIssueHeadline(issues)
			if valRes.validator != nil {
				missing = computeMissingRequired(valRes.validator.requiredFields, completeData)
			}
		} else if assembled.SchemaOverridden {
			failureMsg = SubagentWarningSchemaOverridden
		} else if valRes.errMsg != "" {
			failureMsg = "invalid output schema: " + valRes.errMsg
		}

		if includeStructured {
			switch {
			case valRes.errMsg != "" || valRes.unconstrained:
				var errTxt string
				if valRes.errMsg != "" {
					errTxt = "invalid output schema: " + valRes.errMsg
				}
				res.StructuredOutput = &StructuredSubagentOutput{
					Source:  schemaSource,
					Mode:    schemaMode,
					Status:  "unavailable",
					Data:    completeData,
					HasData: true,
					Error:   errTxt,
				}
			case failureMsg != "":
				res.StructuredOutput = &StructuredSubagentOutput{
					Source:  schemaSource,
					Mode:    schemaMode,
					Status:  "invalid",
					Data:    completeData,
					HasData: true,
					Error:   failureMsg,
				}
			default:
				res.StructuredOutput = &StructuredSubagentOutput{
					Source:  schemaSource,
					Mode:    schemaMode,
					Status:  "valid",
					Data:    completeData,
					HasData: true,
				}
			}
		}
		mustReject := failureMsg != "" && (schemaMode == "strict" || (!assembled.SchemaOverridden && valRes.errMsg == ""))
		if mustReject {
			res.RawOutput, res.Stderr, res.ExitCode = buildSchemaViolationOutcome(failureMsg, missing, completeData)
			return res
		}

		b, err := json.MarshalIndent(completeData, "", "  ")
		if err != nil {
			res.RawOutput = fmt.Sprintf(`{"error":%q}`, "Failed to serialize yield data: "+err.Error())
		} else {
			res.RawOutput = string(b)
		}
		if !hadFailureBeforeYield {
			res.ExitCode = 0
			if assembled.SchemaOverridden {
				res.Stderr = SubagentWarningSchemaOverridden
			} else if res.StructuredOutput != nil {
				res.Stderr = res.StructuredOutput.Error
			} else {
				res.Stderr = ""
			}
		} else if res.Stderr == "" {
			res.Stderr = "Subagent failed after yielding a result."
		}
		return res
	}

	if !UsesYield(outputSchema) {
		if res.ExitCode == 0 && strings.TrimSpace(res.RawOutput) == "" {
			res.RawOutput = SubagentWarningEmptyMessage
			res.Stderr = SubagentWarningEmptyMessage
			res.ExitCode = 1
		}
		return res
	}

	// Structured run ended without calling yield: try JSON fallback on raw output.
	allowFallback := res.ExitCode == 0 && !doneAborted && !signalAborted
	if allowFallback && strings.TrimSpace(res.RawOutput) != "" {
		// Upstream #22397: a string result that already fits a constraining schema is kept as written
		// (e.g. `"[]"` under a string schema stays a string rather than decoding to an array).
		if !valRes.unconstrained && valRes.errMsg == "" && valRes.validator != nil {
			if len(valRes.validator.validate(res.RawOutput)) == 0 {
				if includeStructured {
					res.StructuredOutput = &StructuredSubagentOutput{
						Source:  schemaSource,
						Mode:    schemaMode,
						Status:  "valid",
						Data:    res.RawOutput,
						HasData: true,
					}
				}
				if b, err := json.MarshalIndent(res.RawOutput, "", "  "); err == nil {
					res.RawOutput = string(b)
				}
				return res
			}
		}
		var parsed any
		if valRes.errMsg == "" && json.Unmarshal([]byte(strings.TrimSpace(res.RawOutput)), &parsed) == nil {
			if m, ok := parsed.(map[string]any); ok {
				if inner, has := m["data"]; has {
					parsed = inner
				}
			}
			candidate := recoverYieldSubmittedData(parsed, valRes.validator)
			if candidate != nil && (valRes.validator == nil || len(valRes.validator.validate(candidate)) == 0) {
				if includeStructured {
					res.StructuredOutput = &StructuredSubagentOutput{
						Source:  schemaSource,
						Mode:    schemaMode,
						Status:  "valid",
						Data:    candidate,
						HasData: true,
					}
				}
				if b, err := json.MarshalIndent(candidate, "", "  "); err == nil {
					res.RawOutput = string(b)
				}
				return res
			}
		}
	}

	if allowFallback {
		hasOutputSchema := valRes.normalized != nil && valRes.errMsg == ""
		if !hasOutputSchema && strings.TrimSpace(res.RawOutput) != "" {
			res.ExitCode = 0
			res.Stderr = ""
			return res
		}
		hasRaw := strings.TrimSpace(res.RawOutput) != ""
		if res.RawOutput != "" {
			res.RawOutput = SubagentWarningMissingYield + "\n\n" + res.RawOutput
		} else {
			res.RawOutput = SubagentWarningMissingYield
		}
		if includeStructured {
			res.StructuredOutput = &StructuredSubagentOutput{
				Source: schemaSource,
				Mode:   schemaMode,
				Status: "invalid",
				Error:  SubagentWarningMissingYield,
			}
		}
		if hasOutputSchema || !hasRaw {
			res.ExitCode = 1
			res.Stderr = SubagentWarningMissingYield
		}
	}
	return res
}
