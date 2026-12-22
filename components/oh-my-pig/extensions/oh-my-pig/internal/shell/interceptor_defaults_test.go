package shell

import (
	"bufio"
	"compress/gzip"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// v19.8.8's schema default spells the perl rule with a bare `"` where v19.6.0
// wrote `\"`. Both must be recognized as the built-in rule: RE2 cannot compile
// the pattern's lookahead, so an unrecognized spelling drops the rule and a
// denied `perl -pi -e` becomes an approval prompt.
func TestInterceptorRecognizesBothSpellingsOfThePerlRule(t *testing.T) {
	bare := defaultPatternPerlInPlace
	if strings.Contains(bare, `\"`) || !strings.Contains(bare, `'"\\]`) {
		t.Fatalf("defaultPatternPerlInPlace is not the v19.8.8 spelling: %s", bare)
	}
	escaped := strings.ReplaceAll(bare, `"`, `\"`)
	tools := []string{"read", "grep", "glob", "edit", "write", "bash"}
	for name, pattern := range map[string]string{"v19.8.8": bare, "v19.6.0": escaped} {
		raw := []any{map[string]any{"pattern": pattern, "tool": "edit", "message": "Use the `edit` tool instead of perl -i. It provides diff preview and fuzzy matching."}}
		rules := parseInterceptorRules(raw)
		if len(rules) != 1 || rules[0].matcher == nil {
			t.Fatalf("%s spelling: rule has no built-in matcher", name)
		}
		for _, cmd := range []string{`perl -pi -e 's/a/b/' file.txt`, `perl -i -pe 's/a/b/' file.txt`, `perl -pe 1 -i file.txt`} {
			var invalid []string
			got := checkBashInterceptionWithNotify(cmd, tools, rules, cmd, func(r InterceptorRule, err error) { invalid = append(invalid, err.Error()) })
			if !got.Block || got.SuggestedTool != "edit" || len(invalid) != 0 {
				t.Errorf("%s spelling: %q block=%v tool=%q invalid=%v", name, cmd, got.Block, got.SuggestedTool, invalid)
			}
		}
		if got := CheckBashInterception(`perl -e 'print 1'`, tools, rules, ""); got.Block {
			t.Errorf("%s spelling: plain perl -e was blocked", name)
		}
	}
}

// Every rule of omp v19.8.8's schema default (testdata copy of
// `bashInterceptor.patterns`) is enforceable here: it has a built-in matcher or
// compiles under RE2, and it equals DefaultInterceptorRules.
func TestInterceptorEnforcesEveryV1988DefaultRule(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("testdata", "interceptor_defaults_v19.8.8.json"))
	if err != nil {
		t.Fatal(err)
	}
	var raw []any
	if err := json.Unmarshal(data, &raw); err != nil {
		t.Fatal(err)
	}
	rules := parseInterceptorRules(raw)
	if len(rules) != 9 || len(DefaultInterceptorRules) != 9 {
		t.Fatalf("got %d schema rules and %d Go defaults, want 9 and 9", len(rules), len(DefaultInterceptorRules))
	}
	for i, rule := range rules {
		def := DefaultInterceptorRules[i]
		if rule.Pattern != def.Pattern || rule.Tool != def.Tool || rule.Message != def.Message {
			t.Errorf("rule %d differs from DefaultInterceptorRules:\n schema %q\n go     %q", i, rule.Pattern, def.Pattern)
		}
		if rule.matcher == nil {
			if _, err := compileInterceptorRule(rule); err != nil {
				t.Errorf("rule %d (%s) is not enforceable: %v", i, rule.Tool, err)
			}
		}
		if strings.Contains(rule.Pattern, "nohup") {
			t.Errorf("rule %d still carries the nohup rule", i)
		}
	}
	// A user who keeps the old nohup rule still gets it enforced exactly.
	old := parseInterceptorRules([]any{map[string]any{"pattern": defaultPatternNohupBg, "tool": "bash", "message": "m"}})
	if len(old) != 1 || old[0].matcher == nil || !CheckBashInterception("sleep 5 &", []string{"bash"}, old, "").Block {
		t.Fatal("a user-supplied nohup rule is no longer enforced")
	}
}

// matchesPerlInPlaceRule against 50,000 command lines whose verdicts come from
// the JavaScript RegExp of omp v19.8.8's rule (testdata/gen_interceptor_perl_diff.mjs).
func TestPerlInterceptorDifferentialAgainstOmp(t *testing.T) {
	f, err := os.Open(filepath.Join("testdata", "interceptor_perl_diff.txt.gz"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		t.Fatal(err)
	}
	defer gz.Close()
	sc := bufio.NewScanner(gz)
	sc.Buffer(make([]byte, 64*1024), 4*1024*1024)
	total, matched, mismatches := 0, 0, 0
	for sc.Scan() {
		line := sc.Text()
		if len(line) < 3 || line[1] != '\t' {
			t.Fatalf("malformed record %q", line)
		}
		var cmd string
		if err := json.Unmarshal([]byte(line[2:]), &cmd); err != nil {
			t.Fatal(err)
		}
		want := line[0] == '1'
		total++
		if want {
			matched++
		}
		if got := matchesPerlInPlaceRule(cmd); got != want {
			mismatches++
			if mismatches <= 20 {
				t.Errorf("cmd=%s got=%v want=%v", line[2:], got, want)
			}
		}
	}
	if err := sc.Err(); err != nil {
		t.Fatal(err)
	}
	if total != 50_000 || matched < 2_000 || total-matched < 2_000 {
		t.Fatalf("fixture has %d lines, %d matching: not a useful sample", total, matched)
	}
	if mismatches != 0 {
		t.Fatalf("%d of %d verdicts differ from omp's RegExp", mismatches, total)
	}
}
