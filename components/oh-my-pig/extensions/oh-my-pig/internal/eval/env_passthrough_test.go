package eval

import "testing"

func TestFilterPythonEnvWithPassthrough(t *testing.T) {
	environ := []string{
		"PATH=/usr/bin",
		"CUSTOM_FOO=bar",
		"MYAPP_TOKEN=abc",
		"MYAPP_REGION=us",
		"OPENAI_API_KEY=should-stay-blocked",
		"UNRELATED=nope",
	}
	got := filterPythonEnvWithPassthrough(environ, EnvPassthrough{
		Names:    []string{"CUSTOM_FOO", "OPENAI_API_KEY"},
		Prefixes: []string{"MYAPP_"},
	})
	if got["PATH"] != "/usr/bin" {
		t.Fatalf("PATH missing")
	}
	if got["CUSTOM_FOO"] != "bar" {
		t.Fatalf("CUSTOM_FOO not passed through: %+v", got)
	}
	if got["MYAPP_TOKEN"] != "abc" || got["MYAPP_REGION"] != "us" {
		t.Fatalf("MYAPP_ prefix not passed through: %+v", got)
	}
	if _, leaked := got["OPENAI_API_KEY"]; leaked {
		t.Fatalf("denylisted API key must never pass through")
	}
	if _, leaked := got["UNRELATED"]; leaked {
		t.Fatalf("UNRELATED should not pass through")
	}
}
