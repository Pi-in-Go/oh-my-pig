package agents

import (
	"bytes"
	"encoding/json"
	"io"
	"strings"
	"testing"

	sdk "github.com/MichaelKinsy/PiG/extensions/sdk"
	"github.com/Pi-in-Go/oh-my-pig/components/oh-my-pig/extensions/oh-my-pig/internal/jobs"
)

func toolResultDetails(t *testing.T, res sdk.ToolResult) map[string]any {
	t.Helper()
	m, _ := res.Details.(map[string]any)
	return m
}

func callYieldTool(t *testing.T, tool sdk.ToolDefinition, args map[string]any) sdk.ToolResult {
	t.Helper()
	raw, err := tool.Execute(sdk.Context{}, args)
	if err != nil {
		t.Fatalf("yield Execute unexpected error: %v", err)
	}
	tr, ok := raw.(sdk.ToolResult)
	if !ok {
		t.Fatalf("yield Execute returned %T, want sdk.ToolResult", raw)
	}
	return tr
}

func TestValidateOutputSchemaDeclAndValidatorParity(t *testing.T) {
	t.Run("normalizes string-encoded schema across decl, validator, and section shapes", func(t *testing.T) {
		raw := `{"type":"object","properties":{"tags":{"type":"array","items":{"type":"string"}}},"required":["tags"],"additionalProperties":false}`
		errMsg, unc := ValidateOutputSchemaDecl(raw)
		if errMsg != "" || unc {
			t.Fatalf("ValidateOutputSchemaDecl(string) = (%q, %v), want (\"\", false)", errMsg, unc)
		}
		shapes := ExtractSectionShapes(raw)
		if shapes["tags"] != "array" {
			t.Fatalf("ExtractSectionShapes(string) = %+v, want tags=array", shapes)
		}
		if _, vErr := ValidateOutputAgainstSchema(raw, map[string]any{"tags": []any{"ok"}}); vErr != "" {
			t.Fatalf("ValidateOutputAgainstSchema valid failed: %s", vErr)
		}
		if _, vErr := ValidateOutputAgainstSchema(raw, map[string]any{"tags": "wrong"}); vErr == "" {
			t.Fatalf("expected validation error for string tags")
		}
	})

	t.Run("converts JTD discriminator mapping and validates tagged variants", func(t *testing.T) {
		schema := map[string]any{
			"discriminator": "kind",
			"mapping": map[string]any{
				"clean": map[string]any{
					"properties": map[string]any{"issue_key": map[string]any{"type": "string"}},
				},
				"blockers": map[string]any{
					"properties": map[string]any{"issue_key": map[string]any{"type": "string"}},
					"optionalProperties": map[string]any{
						"blockers": map[string]any{"elements": map[string]any{"properties": map[string]any{"title": map[string]any{"type": "string"}}}},
					},
				},
			},
		}
		errMsg, unc := ValidateOutputSchemaDecl(schema)
		if errMsg != "" || unc {
			t.Fatalf("ValidateOutputSchemaDecl(discriminator) = (%q, %v)", errMsg, unc)
		}
		shapes := ExtractSectionShapes(schema)
		if shapes["blockers"] != "array" || shapes["issue_key"] != "scalar" {
			t.Fatalf("ExtractSectionShapes(discriminator) = %+v", shapes)
		}
		if _, vErr := ValidateOutputAgainstSchema(schema, map[string]any{"kind": "clean", "issue_key": "K-1"}); vErr != "" {
			t.Fatalf("valid discriminator variant failed: %s", vErr)
		}
		if _, vErr := ValidateOutputAgainstSchema(schema, map[string]any{"kind": "clean", "issue_key": "K-1", "extra": true}); vErr == "" {
			t.Fatalf("expected discriminator additionalProperties=false rejection")
		}
		if _, vErr := ValidateOutputAgainstSchema(schema, map[string]any{"kind": "unknown"}); vErr == "" {
			t.Fatalf("expected unknown discriminator tag rejection")
		}
	})

	t.Run("does not misclassify JSON Schema with object additionalProperties as JTD", func(t *testing.T) {
		schema := map[string]any{
			"properties":           map[string]any{"a": map[string]any{"type": "string"}},
			"additionalProperties": map[string]any{"type": "number"},
		}
		if isYieldJTDDocument(schema) {
			t.Fatalf("expected JSON Schema additionalProperties:{type:number} not to be treated as JTD")
		}
		if _, vErr := ValidateOutputAgainstSchema(schema, map[string]any{"a": "ok", "b": float64(2)}); vErr != "" {
			t.Fatalf("expected additionalProperties number to pass: %s", vErr)
		}
		if _, vErr := ValidateOutputAgainstSchema(schema, map[string]any{"a": "ok", "b": "nope"}); vErr == "" {
			t.Fatalf("expected additionalProperties string to fail")
		}
	})

	t.Run("converts embedded JTD inside JSON Schema while keeping enum/const opaque", func(t *testing.T) {
		schema := map[string]any{
			"type": "object",
			"properties": map[string]any{
				"results": map[string]any{
					"type": "array",
					"elements": map[string]any{
						"properties": map[string]any{"issue": map[string]any{"type": "int32"}},
					},
				},
			},
			"required": []string{"results"},
		}
		if _, vErr := ValidateOutputAgainstSchema(schema, map[string]any{
			"results": []any{map[string]any{"issue": float64(185)}},
		}); vErr != "" {
			t.Fatalf("embedded JTD valid payload failed: %s", vErr)
		}
		if _, vErr := ValidateOutputAgainstSchema(schema, map[string]any{
			"results": []any{map[string]any{"issue": "185"}},
		}); vErr == "" {
			t.Fatalf("expected embedded JTD int32 string rejection")
		}

		literalEnumSchema := map[string]any{
			"enum": []any{map[string]any{"$ref": "literal"}},
		}
		if _, vErr := ValidateOutputAgainstSchema(literalEnumSchema, map[string]any{"$ref": "literal"}); vErr != "" {
			t.Fatalf("literal $ref inside enum failed: %s", vErr)
		}
		if _, vErr := ValidateOutputAgainstSchema(literalEnumSchema, map[string]any{"$ref": "other"}); vErr == "" {
			t.Fatalf("expected non-matching enum value to fail")
		}
	})

	t.Run("supports full JSON Schema keywords, recursive $ref, and multi-issue formatting", func(t *testing.T) {
		schema := map[string]any{
			"type": "object",
			"properties": map[string]any{
				"opt":   map[string]any{"type": "string", "nullable": true},
				"tuple": map[string]any{"type": "array", "prefixItems": []any{map[string]any{"type": "string"}}, "items": map[string]any{"type": "integer"}, "uniqueItems": true},
				"bag":   map[string]any{"type": "array", "contains": map[string]any{"type": "integer", "minimum": float64(10)}, "minContains": float64(1), "maxContains": float64(2)},
				"obj": map[string]any{
					"type":                 "object",
					"patternProperties":    map[string]any{"^k_[0-9]+$": map[string]any{"type": "boolean"}},
					"propertyNames":        map[string]any{"pattern": "^[a-z0-9_]+$"},
					"dependentRequired":    map[string]any{"a": []any{"b"}},
					"additionalProperties": false,
				},
			},
			"if":   map[string]any{"properties": map[string]any{"mode": map[string]any{"const": "strict"}}},
			"then": map[string]any{"required": []any{"opt"}},
		}
		valid := map[string]any{
			"opt":   nil,
			"tuple": []any{"id", float64(1), float64(2)},
			"bag":   []any{float64(1), float64(12)},
			"obj":   map[string]any{"k_1": true},
			"mode":  "strict",
		}
		if _, vErr := ValidateOutputAgainstSchema(schema, valid); vErr != "" {
			t.Fatalf("expected all extended JSON Schema keywords to pass, got: %s", vErr)
		}
		// Duplicate item in tuple + missing dependentRequired
		bad := map[string]any{
			"tuple": []any{"id", float64(2), float64(2)},
			"obj":   map[string]any{"k_1": true, "a": true},
			"mode":  "strict",
		}
		_, vErr := ValidateOutputAgainstSchema(schema, bad)
		if !strings.Contains(vErr, "opt: is required") || !strings.Contains(vErr, "must be unique") || !strings.Contains(vErr, "b: is required") {
			t.Fatalf("expected multi-issue error covering required, uniqueItems, dependentRequired; got: %s", vErr)
		}

		// Recursive $ref validates past depth 1
		rec := map[string]any{
			"$defs": map[string]any{
				"Node": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"val":  map[string]any{"type": "integer"},
						"next": map[string]any{"$ref": "#/$defs/Node"},
					},
					"required": []any{"val"},
				},
			},
			"$ref": "#/$defs/Node",
		}
		deepBad := map[string]any{
			"val": float64(1),
			"next": map[string]any{
				"val": float64(2),
				"next": map[string]any{
					"val": "not-an-int",
				},
			},
		}
		if _, recErr := ValidateOutputAgainstSchema(rec, deepBad); !strings.Contains(recErr, "next/next/val") {
			t.Fatalf("expected recursive $ref to reject level-3 invalid node, got: %q", recErr)
		}

		// Unresolved $ref must fail validation
		extRef := map[string]any{"type": "object", "properties": map[string]any{"x": map[string]any{"$ref": "https://example.com/missing.json"}}, "required": []any{"x"}}
		if _, uErr := ValidateOutputAgainstSchema(extRef, map[string]any{"x": 1}); !strings.Contains(uErr, "unresolved reference") {
			t.Fatalf("expected unresolved reference error, got: %q", uErr)
		}

		// Circular Go map schema must not panic or stack overflow
		circ := map[string]any{"type": "object"}
		circ["self"] = circ
		if _, _ = ValidateOutputSchemaDecl(circ); false {
		}
	})

	t.Run("ExtractSectionShapes handles $ref, allOf, type arrays, and mixed shapes", func(t *testing.T) {
		refSchema := map[string]any{
			"$ref": "#/$defs/Closed",
			"$defs": map[string]any{
				"Closed": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"blockers": map[string]any{"type": []any{"array", "null"}, "items": map[string]any{"type": "object"}},
					},
					"additionalProperties": false,
				},
			},
		}
		shapes := ExtractSectionShapes(refSchema)
		if shapes["blockers"] != "array" {
			t.Fatalf("ExtractSectionShapes($ref) = %+v, want blockers=array", shapes)
		}

		mixed := map[string]any{
			"oneOf": []any{
				map[string]any{"type": "object", "properties": map[string]any{"x": map[string]any{"type": "array"}}},
				map[string]any{"type": "object", "properties": map[string]any{"x": map[string]any{"type": "string"}}},
			},
		}
		if mShapes := ExtractSectionShapes(mixed); mShapes["x"] != "" {
			t.Fatalf("expected mixed shape to be omitted, got %+v", mShapes)
		}
	})
}

func TestYieldToolParityFixes(t *testing.T) {
	t.Run("rejects invalid type and non-string error arguments", func(t *testing.T) {
		tool := BuildYieldToolDefinitionWithOptions(YieldToolOptions{ValidateInTool: true})
		for _, tc := range []struct {
			args map[string]any
			want string
		}{
			{map[string]any{"type": []any{}, "data": map[string]any{"ok": true}}, "type must be a string or non-empty array of strings"},
			{map[string]any{"type": float64(123), "data": map[string]any{"ok": true}}, "type must be a string or non-empty array of strings"},
			{map[string]any{"type": []any{float64(1)}, "data": map[string]any{"ok": true}}, "type must be a string or non-empty array of strings"},
			{map[string]any{"error": map[string]any{"message": "boom"}}, "error must be a string"},
		} {
			res := callYieldTool(t, tool, tc.args)
			if !res.IsError || !strings.Contains(res.Content, tc.want) {
				t.Fatalf("args=%v: got %+v, want %q", tc.args, res, tc.want)
			}
		}
	})

	t.Run("normalizes [result] to finalize unless schema declares result field", func(t *testing.T) {
		findingsSchema := map[string]any{
			"type":       "object",
			"properties": map[string]any{"findings": map[string]any{"type": "array", "items": map[string]any{"type": "string"}}},
			"required":   []any{"findings"},
		}
		tool := BuildYieldToolDefinitionWithOptions(YieldToolOptions{
			OutputSchema:   findingsSchema,
			ValidateInTool: true,
		})
		// Whole array hint on incremental section
		badArr := callYieldTool(t, tool, map[string]any{"type": []any{"findings"}, "data": []any{"one", "two"}})
		if !badArr.IsError || !strings.Contains(badArr.Content, "Send one element per call.") {
			t.Fatalf("expected element-per-call hint, got %+v", badArr)
		}
		sec := callYieldTool(t, tool, map[string]any{"type": []any{"findings"}, "data": "one"})
		if sec.IsError {
			t.Fatalf("valid section failed: %+v", sec)
		}
		fin := callYieldTool(t, tool, map[string]any{"type": []any{"result"}})
		if fin.IsError || toolResultDetails(t, fin)["type"] != "result" {
			t.Fatalf("expected [result] to finalize as string \"result\", got %+v", fin)
		}
	})

	t.Run("enforces empty-result retry budget and aborts on 4th attempt", func(t *testing.T) {
		var recorded []YieldItem
		tool := BuildYieldToolDefinitionWithOptions(YieldToolOptions{
			ValidateInTool: true,
			OnYield: func(item YieldItem, _ bool) {
				recorded = append(recorded, item)
			},
		})
		for i := 1; i <= 2; i++ {
			res := callYieldTool(t, tool, map[string]any{})
			if !res.IsError || !strings.Contains(res.Content, "Empty result retries remaining before abort") {
				t.Fatalf("attempt %d: expected empty retry error, got %+v", i, res)
			}
		}
		// Valid yield resets empty-result retry budget
		okRes := callYieldTool(t, tool, map[string]any{"data": map[string]any{"ok": true}})
		if okRes.IsError {
			t.Fatalf("valid yield failed: %+v", okRes)
		}
		for i := 1; i <= 3; i++ {
			res := callYieldTool(t, tool, map[string]any{"error": "   "})
			if !res.IsError || !strings.Contains(res.Content, "Empty result retries remaining before abort") {
				t.Fatalf("post-reset attempt %d: expected empty retry error, got %+v", i, res)
			}
		}
		abortRes := callYieldTool(t, tool, map[string]any{})
		if abortRes.IsError || toolResultDetails(t, abortRes)["status"] != "aborted" || !strings.Contains(abortRes.Content, "Task aborted:") {
			t.Fatalf("4th attempt should abort cleanly, got %+v", abortRes)
		}
		if len(recorded) == 0 || recorded[len(recorded)-1].Status != "aborted" {
			t.Fatalf("expected onYield to receive aborted item, got %+v", recorded)
		}
	})

	t.Run("rejects unknown closed-schema labels without consuming retries and resets budget on valid data", func(t *testing.T) {
		schema := map[string]any{
			"properties": map[string]any{
				"verdict": map[string]any{"enum": []any{"clean", "blockers"}},
			},
			"optionalProperties": map[string]any{
				"findings": map[string]any{"elements": map[string]any{"type": "string"}},
			},
		}
		tool := BuildYieldToolDefinitionWithOptions(YieldToolOptions{
			OutputSchema:   schema,
			SchemaMode:     "strict",
			ValidateInTool: true,
		})
		// 4 unknown-label attempts must ALL be rejected (0 retry budget consumed)
		for i := 0; i < 4; i++ {
			res := callYieldTool(t, tool, map[string]any{"type": []any{"bogus"}, "data": "x"})
			if !res.IsError || !strings.Contains(res.Content, "unknown incremental yield label") {
				t.Fatalf("attempt %d: expected unknown label rejection, got %+v", i+1, res)
			}
		}
		// 2 invalid section attempts, then 1 valid section resets retry budget to full 3
		for i := 0; i < 2; i++ {
			res := callYieldTool(t, tool, map[string]any{"type": []any{"findings"}, "data": float64(42)})
			if !res.IsError {
				t.Fatalf("expected invalid section rejection")
			}
		}
		validSec := callYieldTool(t, tool, map[string]any{"type": []any{"findings"}, "data": "issue"})
		if validSec.IsError {
			t.Fatalf("expected valid section to succeed, got %+v", validSec)
		}
		// Full 3 retries remain for verdict
		for _, wantHint := range []string{"2 retry attempt(s) remain", "1 retry attempt(s) remain", "this is the final retry"} {
			res := callYieldTool(t, tool, map[string]any{"type": []any{"verdict"}, "data": "nope"})
			if !res.IsError || !strings.Contains(res.Content, wantHint) {
				t.Fatalf("expected hint %q, got %+v", wantHint, res)
			}
		}
		overridden := callYieldTool(t, tool, map[string]any{"type": []any{"verdict"}, "data": "nope"})
		if overridden.IsError || toolResultDetails(t, overridden)["schemaOverridden"] != true || !strings.Contains(overridden.Content, "unless a later `yield` replaces it") {
			t.Fatalf("expected replaceable strict overridden reply, got %+v", overridden)
		}
	})

	t.Run("accepts patternProperties incremental section labels under closed schema", func(t *testing.T) {
		schema := map[string]any{
			"type":                 "object",
			"patternProperties":    map[string]any{"^section_[a-z]+$": map[string]any{"type": "object", "additionalProperties": true}},
			"additionalProperties": false,
		}
		tool := BuildYieldToolDefinitionWithOptions(YieldToolOptions{
			OutputSchema:   schema,
			ValidateInTool: true,
		})
		ok := callYieldTool(t, tool, map[string]any{"type": []any{"section_alpha"}, "data": map[string]any{"ok": true}})
		if ok.IsError {
			t.Fatalf("expected patternProperties label accepted, got %+v", ok)
		}
		miss := callYieldTool(t, tool, map[string]any{"type": []any{"findings"}, "data": "x"})
		if !miss.IsError || !strings.Contains(miss.Content, "unknown incremental yield label") {
			t.Fatalf("expected non-matching label rejected, got %+v", miss)
		}
	})

	t.Run("decodes JSON strings in sections and terminal yields, preserves valid strings, and hints malformed JSON", func(t *testing.T) {
		schema := map[string]any{
			"type": "object",
			"properties": map[string]any{
				"summary": map[string]any{"type": "string", "maxLength": float64(5)},
				"count":   map[string]any{"type": "number"},
			},
			"required": []any{"summary", "count"},
		}
		tool := BuildYieldToolDefinitionWithOptions(YieldToolOptions{
			OutputSchema:   schema,
			ValidateInTool: true,
		})
		// Incremental string that parses as JSON stays a string and keeps its own maxLength violation
		strOwn := callYieldTool(t, tool, map[string]any{"type": []any{"summary"}, "data": "[1,2,3]"})
		if !strOwn.IsError || !strings.Contains(strOwn.Content, "must be at most 5 characters") || strings.Contains(strOwn.Content, "decoded value") {
			t.Fatalf("expected string's own maxLength error without decoded-value hint, got %+v", strOwn)
		}
		// Incremental JSON string for number decodes
		numSec := callYieldTool(t, tool, map[string]any{"type": []any{"count"}, "data": "42"})
		if numSec.IsError || toolResultDetails(t, numSec)["data"] != float64(42) {
			t.Fatalf("expected decoded number 42, got %+v", numSec)
		}
		// Terminal JSON string that decodes to object failing maxLength reports inner violation + decoded hint
		decBad := callYieldTool(t, tool, map[string]any{"data": `{"summary":"too-long","count":1}`})
		if !decBad.IsError || !strings.Contains(decBad.Content, "summary: must be at most 5 characters") || !strings.Contains(decBad.Content, "Send `data` as the decoded value, not a JSON string.") {
			t.Fatalf("expected decoded inner error + decoded-value hint, got %+v", decBad)
		}
		// Malformed JSON string with trailing brace pinpoints offset and asks for object
		malformed := callYieldTool(t, tool, map[string]any{"data": `{"summary":"ok","count":1}}`})
		if !malformed.IsError || !strings.Contains(malformed.Content, "complete after 26 characters") || !strings.Contains(malformed.Content, "Send `data` as the object itself") {
			t.Fatalf("expected trailing-brace hint, got %+v", malformed)
		}
	})

	t.Run("normalizes strict optional nulls while preserving explicit nullable values", func(t *testing.T) {
		schema := map[string]any{
			"properties": map[string]any{
				"status": map[string]any{"type": "string"},
				"steps": map[string]any{
					"elements": map[string]any{
						"properties": map[string]any{"name": map[string]any{"type": "string"}},
						"optionalProperties": map[string]any{
							"blocker":         map[string]any{"type": "string"},
							"blocker_details": map[string]any{"type": "string", "nullable": true},
						},
					},
				},
			},
			"optionalProperties": map[string]any{"landing_receipt": map[string]any{"type": "string"}},
		}
		tool := BuildYieldToolDefinitionWithOptions(YieldToolOptions{
			OutputSchema:   schema,
			SchemaMode:     "strict",
			ValidateInTool: true,
		})
		ok := callYieldTool(t, tool, map[string]any{
			"data": map[string]any{
				"status":          "done",
				"landing_receipt": nil,
				"steps": []any{
					map[string]any{"name": "step1", "blocker": nil, "blocker_details": nil},
				},
			},
			"error": nil,
		})
		if ok.IsError {
			t.Fatalf("expected strict null optional normalization to succeed, got %+v", ok)
		}
		out, _ := toolResultDetails(t, ok)["data"].(map[string]any)
		if _, hasReceipt := out["landing_receipt"]; hasReceipt {
			t.Fatalf("expected optional landing_receipt=null to be omitted, got %+v", out)
		}
		steps := out["steps"].([]any)
		step0 := steps[0].(map[string]any)
		if _, hasBlocker := step0["blocker"]; hasBlocker {
			t.Fatalf("expected optional nested blocker=null to be omitted, got %+v", step0)
		}
		if val, hasBD := step0["blocker_details"]; !hasBD || val != nil {
			t.Fatalf("expected explicit nullable blocker_details=null to be preserved, got %+v", step0)
		}
	})

	t.Run("falls back to unconstrained for invalid schema", func(t *testing.T) {
		for _, badSchema := range []any{
			false,
			map[string]any{"type": "object", "properties": map[string]any{"x": map[string]any{"type": "not-a-real-type"}}, "required": []any{"x"}},
			map[string]any{"type": "object", "properties": map[string]any{"x": map[string]any{"$ref": "https://example.com/missing.json"}}, "required": []any{"x"}},
		} {
			tool := BuildYieldToolDefinitionWithOptions(YieldToolOptions{
				OutputSchema:   badSchema,
				ValidateInTool: true,
			})
			res := callYieldTool(t, tool, map[string]any{"data": map[string]any{"anything": 1}})
			if res.IsError {
				t.Fatalf("expected unconstrained fallback for %v, got %+v", badSchema, res)
			}
		}
	})
}

func TestFinalizeSubprocessOutputParityFixes(t *testing.T) {
	t.Run("preserves string [] and decodes overridden JSON string in permissive hasYield", func(t *testing.T) {
		strSchema := map[string]any{"type": "string"}
		strRes := FinalizeSubprocessOutput("", 0, "", false, false, []YieldItem{{Data: "[]", HasData: true, Status: "success"}}, strSchema, "strict", "session")
		if strRes.ExitCode != 0 || strRes.StructuredOutput == nil || strRes.StructuredOutput.Data != "[]" {
			t.Fatalf("expected string [] preserved in hasYield, got %+v", strRes)
		}

		objSchema := map[string]any{"type": "object", "properties": map[string]any{"a": map[string]any{"type": "number"}}, "required": []any{"a"}}
		permRes := FinalizeSubprocessOutput("", 0, "", false, false, []YieldItem{{Data: `{"a":"x"}`, HasData: true, Status: "success", SchemaOverridden: true}}, objSchema, "permissive", "session")
		if permRes.ExitCode != 0 || permRes.StructuredOutput == nil || permRes.StructuredOutput.Status != "invalid" {
			t.Fatalf("expected permissive exit 0 invalid, got %+v", permRes)
		}
		m, ok := permRes.StructuredOutput.Data.(map[string]any)
		if !ok || m["a"] != "x" {
			t.Fatalf("expected decoded object {\"a\":\"x\"}, got %#v", permRes.StructuredOutput.Data)
		}
	})

	t.Run("MissingData in strict mode emits schema_violation with missingRequired", func(t *testing.T) {
		schema := map[string]any{"type": "object", "properties": map[string]any{"answer": map[string]any{"type": "string"}}, "required": []any{"answer"}}
		res := FinalizeSubprocessOutput("", 0, "", false, false, []YieldItem{{Data: nil, HasData: true, Status: "success"}}, schema, "strict", "session")
		if res.ExitCode != 1 || !strings.Contains(res.Stderr, "missing required fields: answer") || !strings.Contains(res.RawOutput, `"schema_violation"`) {
			t.Fatalf("expected schema_violation outcome, got %+v", res)
		}
	})

	t.Run("invalid output schema marks structuredOutput unavailable", func(t *testing.T) {
		badSchema := map[string]any{"type": "bogus"}
		res := FinalizeSubprocessOutput("", 0, "", false, false, []YieldItem{{Data: map[string]any{"ok": true}, HasData: true, Status: "success"}}, badSchema, "permissive", "session")
		if res.ExitCode != 0 || res.StructuredOutput == nil || res.StructuredOutput.Status != "unavailable" {
			t.Fatalf("expected unavailable status in permissive mode, got %+v", res)
		}
	})
}

func TestYieldReminderFinalAndHeadlessLifecycleParity(t *testing.T) {
	t.Run("RenderYieldReminder distinguishes final reminder", func(t *testing.T) {
		mid := RenderYieldReminder(1, 3, false, true)
		if strings.Contains(mid, "This is the last reminder") {
			t.Fatalf("reminder 1 should not say last reminder:\n%s", mid)
		}
		final := RenderYieldReminder(3, 3, false, true)
		if !strings.Contains(final, "This is the last reminder. Call `yield` now; do not call any other tool.") || !strings.Contains(final, "replaces any sections already sent") {
			t.Fatalf("reminder 3 missing final-reminder instructions:\n%s", final)
		}
	})

	t.Run("keeps forced final yield when later section follows in steered loop", func(t *testing.T) {
		resetAllRegistries(t)
		jobs.ResetForTests()
		var stdout, stderr bytes.Buffer
		gotExit := -1
		schema := map[string]any{"type": "object", "properties": map[string]any{"answer": map[string]any{"type": "string"}}, "required": []any{"answer"}}
		SetHeadlessOutputSchema(&HeadlessOutputSchemaConfig{Enabled: true, Schema: schema, Mode: "strict", PrintMode: "text"})
		t.Cleanup(func() { SetHeadlessOutputSchema(nil) })

		rt := NewRuntime(DefaultConfig())
		ext := sdk.New("test-forced-steered")
		drv := &headlessOutputDriver{
			sessions: map[string]*headlessOutputRunState{},
			stdout:   func() io.Writer { return &stdout },
			stderr:   func() io.Writer { return &stderr },
			exitCode: func(c int) { gotExit = c },
		}
		RegisterWithRuntime(ext, rt)
		registerHeadlessOutputSchemaHooks(ext, rt, drv)

		h := startFakeHost(t, ext, fakeHostOptions{SessionID: "sess-forced-steered"})
		h.fireEvent(sdk.EventSessionStart, map[string]any{})
		for i := 0; i < 3; i++ {
			fireEventResult(h, sdk.EventAgentBeforeSettle, map[string]any{"outcome": "completed"})
		}
		// Forced yield
		res, errMsg := h.callTool("yield", map[string]any{"data": map[string]any{"answer": "forced"}})
		if errMsg != "" {
			t.Fatalf("forced yield failed: %s", errMsg)
		}
		h.fireEvent(sdk.EventToolExecutionEnd, map[string]any{"toolName": "yield", "isError": false, "result": map[string]any{"content": res["content"], "details": res["details"]}})
		h.fireEvent(sdk.EventAgentEnd, map[string]any{})

		// Steered loop sends an incremental section after forced yield
		h.fireEvent(sdk.EventAgentStart, map[string]any{})
		sec, _ := h.callTool("yield", map[string]any{"type": []any{"answer"}, "data": "after-steer"})
		h.fireEvent(sdk.EventToolExecutionEnd, map[string]any{"toolName": "yield", "isError": false, "result": map[string]any{"content": sec["content"], "details": sec["details"]}})
		h.fireEvent(sdk.EventAgentSettled, map[string]any{})

		if gotExit != 0 || strings.TrimSpace(stdout.String()) != `{"answer":"forced"}` {
			t.Fatalf("gotExit=%d stdout=%q stderr=%q, want forced answer", gotExit, stdout.String(), stderr.String())
		}
	})

	t.Run("abortedViaYield takes precedence over holding background job and EventAgentBeforeSettle skips reminders while holding jobs exist", func(t *testing.T) {
		resetAllRegistries(t)
		jobs.ResetForTests()
		var stdout, stderr bytes.Buffer
		gotExit := -1
		schema := map[string]any{"type": "object", "properties": map[string]any{"answer": map[string]any{"type": "string"}}, "required": []any{"answer"}}
		SetHeadlessOutputSchema(&HeadlessOutputSchemaConfig{Enabled: true, Schema: schema, Mode: "strict", PrintMode: "text", WaitAsync: false})
		t.Cleanup(func() { SetHeadlessOutputSchema(nil) })

		rt := NewRuntime(DefaultConfig())
		ext := sdk.New("test-abort-vs-bg")
		drv := &headlessOutputDriver{
			sessions: map[string]*headlessOutputRunState{},
			stdout:   func() io.Writer { return &stdout },
			stderr:   func() io.Writer { return &stderr },
			exitCode: func(c int) { gotExit = c },
		}
		RegisterWithRuntime(ext, rt)
		registerHeadlessOutputSchemaHooks(ext, rt, drv)

		h := startFakeHost(t, ext, fakeHostOptions{SessionID: "sess-abort-bg"})
		h.fireEvent(sdk.EventSessionStart, map[string]any{})

		ch := make(chan struct{})
		defer close(ch)
		jobs.Add("sess-abort-bg", &stubJob{id: "bg_1", kind: jobs.KindBash, status: "running", holdsRun: true, done: ch})

		// Reminder skipped while holding job exists
		if sr := fireEventResult(h, sdk.EventAgentBeforeSettle, map[string]any{"outcome": "completed"}); sr != nil {
			t.Fatalf("expected no reminder while holding job runs, got %+v", sr)
		}

		res, _ := h.callTool("yield", map[string]any{"error": "cannot classify this input"})
		h.fireEvent(sdk.EventToolExecutionEnd, map[string]any{"toolName": "yield", "isError": false, "result": map[string]any{"content": res["content"], "details": res["details"]}})
		h.fireEvent(sdk.EventAgentSettled, map[string]any{})

		if gotExit != 4 || !strings.Contains(stderr.String(), "cannot classify this input") || strings.Contains(stderr.String(), "async.printWake") {
			t.Fatalf("gotExit=%d stderr=%q, want abortedViaYield reason", gotExit, stderr.String())
		}
	})

	t.Run("EventInput resets prompt and YieldTool section state across prompts and avoids HTML escaping", func(t *testing.T) {
		resetAllRegistries(t)
		jobs.ResetForTests()
		var stdout, stderr bytes.Buffer
		gotExit := -1
		schema := map[string]any{"type": "object", "properties": map[string]any{"answer": map[string]any{"type": "string"}}, "required": []any{"answer"}}
		SetHeadlessOutputSchema(&HeadlessOutputSchemaConfig{Enabled: true, Schema: schema, Mode: "strict", PrintMode: "text"})
		t.Cleanup(func() { SetHeadlessOutputSchema(nil) })

		rt := NewRuntime(DefaultConfig())
		ext := sdk.New("test-multiprompt")
		drv := &headlessOutputDriver{
			sessions: map[string]*headlessOutputRunState{},
			stdout:   func() io.Writer { return &stdout },
			stderr:   func() io.Writer { return &stderr },
			exitCode: func(c int) { gotExit = c },
		}
		RegisterWithRuntime(ext, rt)
		registerHeadlessOutputSchemaHooks(ext, rt, drv)

		h := startFakeHost(t, ext, fakeHostOptions{SessionID: "sess-multi"})
		h.fireEvent(sdk.EventSessionStart, map[string]any{})

		// Prompt 1 submits an incremental section and finishes
		h.fireEvent(sdk.EventInput, map[string]any{"source": "cli", "text": "first"})
		sec, _ := h.callTool("yield", map[string]any{"type": []any{"answer"}, "data": "<tag>&val"})
		h.fireEvent(sdk.EventToolExecutionEnd, map[string]any{"toolName": "yield", "isError": false, "result": map[string]any{"content": sec["content"], "details": sec["details"]}})

		// Prompt 2 starts: data-less finalize must fail ("there are none") because Prompt 1's sections were reset
		h.fireEvent(sdk.EventInput, map[string]any{"source": "cli", "text": "second"})
		fin := callYieldToolFromFakeHost(t, h, map[string]any{"type": "result"})
		if isErr, _ := fin["is_error"].(bool); !isErr {
			t.Fatalf("expected stale finalize after EventInput reset to fail, got %+v", fin)
		}
		res, _ := h.callTool("yield", map[string]any{"data": map[string]any{"answer": "<tag>&val"}})
		h.fireEvent(sdk.EventToolExecutionEnd, map[string]any{"toolName": "yield", "isError": false, "result": map[string]any{"content": res["content"], "details": res["details"]}})
		h.fireEvent(sdk.EventAgentSettled, map[string]any{})

		if gotExit != 0 {
			t.Fatalf("gotExit=%d, want 0 (stderr=%q)", gotExit, stderr.String())
		}
		var decoded map[string]any
		if err := json.Unmarshal(stdout.Bytes(), &decoded); err != nil {
			t.Fatalf("invalid stdout JSON: %v", err)
		}
		if strings.Contains(stdout.String(), `\u003c`) || decoded["answer"] != "<tag>&val" {
			t.Fatalf("expected unescaped JSON output, got %q", stdout.String())
		}
	})

	t.Run("writes terminal error message to stderr in text mode without exit 4", func(t *testing.T) {
		resetAllRegistries(t)
		jobs.ResetForTests()
		var stdout, stderr bytes.Buffer
		gotExit := -1
		schema := map[string]any{"type": "string"}
		SetHeadlessOutputSchema(&HeadlessOutputSchemaConfig{Enabled: true, Schema: schema, Mode: "strict", PrintMode: "text"})
		t.Cleanup(func() { SetHeadlessOutputSchema(nil) })

		rt := NewRuntime(DefaultConfig())
		ext := sdk.New("test-term-err")
		drv := &headlessOutputDriver{
			sessions: map[string]*headlessOutputRunState{},
			stdout:   func() io.Writer { return &stdout },
			stderr:   func() io.Writer { return &stderr },
			exitCode: func(c int) { gotExit = c },
		}
		RegisterWithRuntime(ext, rt)
		registerHeadlessOutputSchemaHooks(ext, rt, drv)

		h := startFakeHost(t, ext, fakeHostOptions{SessionID: "sess-err"})
		h.fireEvent(sdk.EventSessionStart, map[string]any{})
		h.fireEvent(sdk.EventAgentEnd, map[string]any{
			"messages": []any{
				map[string]any{"role": "assistant", "stopReason": "error", "errorMessage": "upstream exploded"},
			},
		})
		h.fireEvent(sdk.EventAgentSettled, map[string]any{})

		if gotExit != -1 {
			t.Fatalf("expected PiG exit 1 to stand (d.exitCode not called), got %d", gotExit)
		}
		if !strings.Contains(stderr.String(), "upstream exploded") || stdout.Len() != 0 {
			t.Fatalf("stderr=%q stdout=%q, want upstream exploded on stderr", stderr.String(), stdout.String())
		}
	})
}

func callYieldToolFromFakeHost(t *testing.T, h *fakeHost, args map[string]any) map[string]any {
	t.Helper()
	res, _ := h.callTool("yield", args)
	return res
}
