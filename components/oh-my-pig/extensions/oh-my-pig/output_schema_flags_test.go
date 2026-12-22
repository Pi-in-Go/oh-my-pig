package ohmypig

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestParseOutputSchemaFlagsParityFixes(t *testing.T) {
	dir := t.TempDir()

	t.Run("missing value followed by flag reports missing-value error", func(t *testing.T) {
		for _, tc := range []struct {
			name string
			args []string
			want string
		}{
			{"output-schema before --print", []string{"--output-schema", "--print"}, "--output-schema requires a JSON Schema or a file path."},
			{"output-schema before -p", []string{"--output-schema", "-p"}, "--output-schema requires a JSON Schema or a file path."},
			{"output-schema at end", []string{"-p", "--output-schema"}, "--output-schema requires a JSON Schema or a file path."},
			{"output-schema-mode before --print", []string{"--output-schema", `{"type":"string"}`, "--output-schema-mode", "--print"}, "--output-schema-mode requires a value (strict or permissive)."},
			{"output-schema-mode at end", []string{"-p", "--output-schema", `{"type":"string"}`, "--output-schema-mode"}, "--output-schema-mode requires a value (strict or permissive)."},
		} {
			t.Run(tc.name, func(t *testing.T) {
				_, _, err := parseOutputSchemaFlags(tc.args, dir)
				if err == nil || !strings.Contains(err.Error(), tc.want) {
					t.Fatalf("got err=%v, want substring %q", err, tc.want)
				}
			})
		}
	})

	t.Run("rejects bare session picker variants", func(t *testing.T) {
		for _, tc := range []struct {
			name string
			args []string
		}{
			{"--resume=", []string{"-p", "--resume=", "--output-schema", `{"type":"string"}`}},
			{"-r=", []string{"-p", "-r=", "--output-schema", `{"type":"string"}`}},
			{"bare --session", []string{"-p", "--session", "--output-schema", `{"type":"string"}`}},
			{"--session=", []string{"-p", "--session=", "--output-schema", `{"type":"string"}`}},
			{"--from-claude", []string{"-p", "--from-claude", "--output-schema", `{"type":"string"}`}},
		} {
			t.Run(tc.name, func(t *testing.T) {
				_, _, err := parseOutputSchemaFlags(tc.args, dir)
				if err == nil || !strings.Contains(err.Error(), "cannot open the session picker") {
					t.Fatalf("got err=%v, want session picker rejection", err)
				}
			})
		}
	})

	t.Run("accepts JTD discriminator and embedded JTD schemas", func(t *testing.T) {
		discSchema := `{"discriminator":"kind","mapping":{"ok":{"properties":{"value":{"type":"string"}}}}}`
		_, cfg, err := parseOutputSchemaFlags([]string{"-p", "--output-schema", discSchema, "hi"}, dir)
		if err != nil || cfg == nil || !cfg.Enabled {
			t.Fatalf("discriminator schema failed: cfg=%+v err=%v", cfg, err)
		}

		embeddedFile := filepath.Join(dir, "embedded.json")
		if err := os.WriteFile(embeddedFile, []byte(`{"type":"object","properties":{"items":{"type":"array","elements":{"properties":{"n":{"type":"int32"}}}}},"required":["items"]}`), 0o644); err != nil {
			t.Fatal(err)
		}
		_, cfg, err = parseOutputSchemaFlags([]string{"-p", "--output-schema", embeddedFile, "hi"}, dir)
		if err != nil || cfg == nil || !cfg.Enabled {
			t.Fatalf("embedded JTD schema failed: cfg=%+v err=%v", cfg, err)
		}
	})

	t.Run("rejects malformed JSON Schema meta-validation cases", func(t *testing.T) {
		for _, tc := range []struct {
			name   string
			schema string
		}{
			{"duplicate type array", `{"type":["string","string"]}`},
			{"duplicate enum", `{"enum":["a","a"]}`},
			{"zero multipleOf", `{"type":"number","multipleOf":0}`},
			{"negative minLength", `{"type":"string","minLength":-1}`},
			{"array items", `{"type":"array","items":[]}`},
			{"legacy dependencies", `{"type":"object","dependencies":{"a":["b"]}}`},
			{"legacy additionalItems", `{"type":"array","additionalItems":false}`},
			{"non-array oneOf", `{"oneOf":{}}`},
			{"non-object property", `{"type":"object","properties":{"x":123}}`},
		} {
			t.Run(tc.name, func(t *testing.T) {
				_, _, err := parseOutputSchemaFlags([]string{"-p", "--output-schema", tc.schema, "hi"}, dir)
				if err == nil || !strings.Contains(err.Error(), "invalid output schema") {
					t.Fatalf("got err=%v, want invalid output schema", err)
				}
			})
		}
	})
}
