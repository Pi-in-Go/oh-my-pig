package prompt

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	sdk "github.com/MichaelKinsy/PiG/extensions/sdk"
	"github.com/Pi-in-Go/oh-my-pig/components/oh-my-pig/extensions/oh-my-pig/internal/ompdropin"
)

// The anchors a model-instructions file may name are the slots of omp's bundled
// system prompt; the list is read off that template by the oracle generator.
func TestPromptAnchorsMatchUpstreamTemplate(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("testdata", "oracle", "anchors.json"))
	if err != nil {
		t.Fatal(err)
	}
	var want []string
	if err := json.Unmarshal(raw, &want); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(PromptAnchors, want) {
		t.Fatalf("PromptAnchors = %v, upstream template has %v", PromptAnchors, want)
	}
	for _, name := range PromptAnchors {
		if name == AppendAnchor {
			continue
		}
		if !strings.Contains(systemPromptTemplate, "\n"+anchorSlot(name)+"\n") {
			t.Errorf("system-prompt.md has no line for anchor %q", name)
		}
	}
}

func TestParseModelInstructionFile(t *testing.T) {
	ok := []struct {
		name, content string
		want          ModelInstructionFile
	}{
		{
			name:    "scalar glob defaults to append",
			content: "---\nmodels: openai/*\n---\n\nBe brief.\n",
			want:    ModelInstructionFile{Models: []string{"openai/*"}, At: "append", Text: "Be brief."},
		},
		{
			name:    "flow list, exclude and anchor",
			content: "---\nmodels: [\"*gpt-4o*\", 'anthropic/*']\nexclude: [\"*mini*\"]\nat: verify\n---\nRun the linter.\n\nThen stop.\n",
			want:    ModelInstructionFile{Models: []string{"*gpt-4o*", "anthropic/*"}, Exclude: []string{"*mini*"}, At: "verify", Text: "Run the linter.\n\nThen stop."},
		},
		{
			name:    "block list and CRLF",
			content: "---\r\nmodels:\r\n  - gemini-*\r\n  - \"*/o3\"\r\nat: tool_io\r\n---\r\nBody.\r\n",
			want:    ModelInstructionFile{Models: []string{"gemini-*", "*/o3"}, At: "tool_io", Text: "Body."},
		},
	}
	for _, tc := range ok {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ParseModelInstructionFile(tc.content, "/x/f.md")
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			tc.want.Path = "/x/f.md"
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("got %+v\nwant %+v", got, tc.want)
			}
		})
	}

	bad := []struct{ name, content, wantErr string }{
		{"no frontmatter", "Just text.\n", "models must be a glob"},
		{"unknown key", "---\nmodels: a\nmodel: b\n---\nBody\n", `unknown key "model"`},
		{"empty models list", "---\nmodels: []\n---\nBody\n", "models must be a glob"},
		{"glob with surrounding space", "---\nmodels: [\" gpt\"]\n---\nBody\n", "models must be a glob"},
		{"bad exclude", "---\nmodels: a\nexclude: []\n---\nBody\n", "exclude must be a glob"},
		{"unknown anchor", "---\nmodels: a\nat: nowhere\n---\nBody\n", "at must be one of engineering, skills_rules"},
		{"empty body", "---\nmodels: a\n---\n\n  \n", "body must not be empty"},
		{"unclosed frontmatter", "---\nmodels: a\nBody\n", "frontmatter is not closed"},
		{"nested value", "---\nmodels: {a: b}\n---\nBody\n", "unsupported value"},
	}
	for _, tc := range bad {
		t.Run(tc.name, func(t *testing.T) {
			_, err := ParseModelInstructionFile(tc.content, "/x/f.md")
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) || !strings.HasPrefix(err.Error(), "/x/f.md: ") {
				t.Fatalf("error = %v, want one naming the file and containing %q", err, tc.wantErr)
			}
		})
	}

	// Every problem is reported at once.
	_, err := ParseModelInstructionFile("---\nfoo: 1\nat: nope\n---\n", "/x/f.md")
	for _, part := range []string{`unknown key "foo"`, "models must be", "at must be one of", "body must not be empty"} {
		if err == nil || !strings.Contains(err.Error(), part) {
			t.Fatalf("error %v lacks %q", err, part)
		}
	}
}

func TestCompileModelGlob(t *testing.T) {
	cases := []struct {
		glob, provider, id string
		want               bool
	}{
		{"openai/*", "openai", "gpt-4o", true},
		{"OpenAI/*", "openai", "GPT-4o", true},
		// `provider/*` takes every model of the provider, slashful ids included.
		{"openrouter/*", "openrouter", "openai/gpt-4o", true},
		// ... and still matches a bare id shaped like `openai/gpt-4o`.
		{"openai/*", "openrouter", "openai/gpt-4o", true},
		{"openai/*", "anthropic", "claude-opus-4", false},
		{"*gpt-4o*", "openai", "gpt-4o-mini", true},
		// `*` stops at `/`: it sees the bare id, not provider/id.
		{"*opus*", "anthropic", "claude-opus-4", true},
		{"claude-*", "anthropic", "claude-opus-4", true},
		{"anthropic/claude-{opus,sonnet}-*", "anthropic", "claude-sonnet-4", true},
		{"anthropic/claude-{opus,sonnet}-*", "anthropic", "claude-haiku-4", false},
		{"gpt-?", "openai", "gpt-5", true},
		{"gpt-?", "openai", "gpt-50", false},
		{"**", "x", "a/b/c", true},
		{"*", "x", "a/b", false},
		{"gpt-4.1", "openai", "gpt-4x1", false},
	}
	for _, tc := range cases {
		if got := compileModelGlob(tc.glob)(modelGlobTarget{provider: tc.provider, id: tc.id}); got != tc.want {
			t.Errorf("glob %q on %s/%s = %v, want %v", tc.glob, tc.provider, tc.id, got, tc.want)
		}
	}
}

func writeInstruction(t *testing.T, dir, name, content string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestDiscoverAndResolveModelInstructions(t *testing.T) {
	t.Setenv(ompdropin.EnvDisableHarnessDiscovery, "0")
	home := t.TempDir()
	cwd := filepath.Join(home, "proj")
	agentDir := filepath.Join(home, ".pig", "agent")
	userDir := filepath.Join(agentDir, "model-instructions")
	writeInstruction(t, userDir, "b-user.md", "---\nmodels: openai/*\nat: engineering\n---\nUser B.\n")
	writeInstruction(t, userDir, "shared.md", "---\nmodels: openai/*\n---\nUser shared.\n")
	writeInstruction(t, userDir, "claude.md", "---\nmodels: anthropic/*\n---\nClaude only.\n")
	writeInstruction(t, userDir, "broken.md", "---\nmodels: openai/*\nat: nowhere\n---\nBroken.\n")
	writeInstruction(t, userDir, "notes.txt", "ignored")
	projDir := filepath.Join(cwd, ".omp", "model-instructions")
	writeInstruction(t, projDir, "shared.md", "---\nmodels: openai/*\nexclude: \"*mini*\"\n---\nProject shared.\n")
	writeInstruction(t, projDir, "a-proj.md", "---\nmodels: \"*\"\nat: critical\n---\nProject A.\n")
	// An ancestor's config dir is not the project's.
	writeInstruction(t, filepath.Join(home, ".omp", "model-instructions"), "ancestor.md", "---\nmodels: \"*\"\n---\nAncestor.\n")

	files, warnings := DiscoverModelInstructionFiles(cwd, agentDir, home, true)
	if len(warnings) != 1 || !strings.Contains(warnings[0], "broken.md") || !strings.Contains(warnings[0], "at must be one of") {
		t.Fatalf("warnings = %q, want one for broken.md", warnings)
	}
	got := ResolveModelInstructions(files, "openai/gpt-4o")
	// User files first, then project files; each group by name. The project's
	// shared.md shadows the user's.
	want := []ModelInstruction{
		{At: "engineering", Text: "User B."},
		{At: "critical", Text: "Project A."},
		{At: "append", Text: "Project shared."},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("resolved %+v\nwant %+v", got, want)
	}
	// exclude deselects.
	for _, in := range ResolveModelInstructions(files, "openai/gpt-4o-mini") {
		if in.Text == "Project shared." {
			t.Fatalf("excluded model still got the shared instruction")
		}
	}
	if got := ResolveModelInstructions(files, ""); got != nil {
		t.Fatalf("no model must select nothing, got %+v", got)
	}

	// An untrusted project supplies no prompt text; the user's files still apply,
	// including the one the project file would have shadowed.
	files, _ = DiscoverModelInstructionFiles(cwd, agentDir, home, false)
	got = ResolveModelInstructions(files, "openai/gpt-4o")
	want = []ModelInstruction{
		{At: "engineering", Text: "User B."},
		{At: "append", Text: "User shared."},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("untrusted: resolved %+v\nwant %+v", got, want)
	}

	// With omp drop-in discovery off, `.omp` is not read; `.pig` still is.
	t.Setenv(ompdropin.EnvDisableHarnessDiscovery, "1")
	writeInstruction(t, filepath.Join(cwd, ".pig", "model-instructions"), "pig.md", "---\nmodels: \"*\"\n---\nPig project.\n")
	files, _ = DiscoverModelInstructionFiles(cwd, agentDir, home, true)
	var names []string
	for _, f := range files {
		if f.Project {
			names = append(names, f.Name)
		}
	}
	if !reflect.DeepEqual(names, []string{"pig"}) {
		t.Fatalf("project files with omp discovery off = %v, want [pig]", names)
	}
	t.Setenv(ompdropin.EnvDisableHarnessDiscovery, "0")

	// Home's own config dir is user config, never a project's, even when cwd is home.
	files, _ = DiscoverModelInstructionFiles(home, agentDir, home, true)
	for _, f := range files {
		if f.Name == "ancestor" {
			t.Fatalf("home's .omp/model-instructions was read as project config")
		}
	}
}

// A template that lacks an anchor still carries the instruction: it joins the
// project block after the append text.
func TestModelInstructionWithoutAnchorJoinsProjectBlock(t *testing.T) {
	tmpl := "Custom head.\n{{slot_engineering}}\n\n{{tool_inventory}}\n"
	got := RenderTemplate(tmpl, BuildOptions{
		ToolNames:            []string{"read"},
		ContextFiles:         []ContextFile{},
		InternalURLs:         []string{},
		Environment:          []EnvEntry{{Label: "OS", Value: "linux 6.8.0"}},
		SetActiveRepoContext: true,
		AppendSystemPrompt:   "Appended.",
		ModelInstructions: []ModelInstruction{
			{At: "engineering", Text: "Placed."},
			{At: "verify", Text: "No anchor for this one."},
		},
	})
	if !strings.HasPrefix(got, "Custom head.\n\nPlaced.\n\n# Tool Inventory\nread\n\n<project-context>") {
		t.Fatalf("anchor text not placed as its own block:\n%s", got)
	}
	if !strings.HasSuffix(got, "</critical>\n\nAppended.\n\nNo anchor for this one.") {
		t.Fatalf("unanchored instruction not after the append text:\n%s", got)
	}
}

// The session hook reads model-instructions for the session's model, and keeps the
// sections the port cannot honour out of the prompt.
func TestHookModelInstructionsAndPortGates(t *testing.T) {
	for _, v := range []*func(sdk.Context) bool{&InteractiveChrome, &RenderBlocks, &Secrets} {
		prev := *v
		t.Cleanup(func() { *v = prev })
		*v = nil
	}
	prevWarn := ModelInstructionWarning
	t.Cleanup(func() { ModelInstructionWarning = prevWarn })
	var warned []string
	ModelInstructionWarning = func(_ sdk.Context, message string) { warned = append(warned, message) }

	t.Setenv(ompdropin.EnvDisableHarnessDiscovery, "0")
	pigHome := t.TempDir()
	t.Setenv("PIG_HOME", pigHome)
	t.Setenv("HOME", t.TempDir())
	workDir := t.TempDir()
	userDir := filepath.Join(pigHome, "agent", "model-instructions")
	writeInstruction(t, userDir, "gpt.md", "---\nmodels: openai/*\nat: general\n---\nGPT general note.\n")
	writeInstruction(t, userDir, "claude.md", "---\nmodels: anthropic/*\nat: general\n---\nClaude general note.\n")
	writeInstruction(t, userDir, "bad.md", "---\nat: general\n---\nNo models.\n")
	// The project is not trusted here, so its file must not reach the prompt.
	writeInstruction(t, filepath.Join(workDir, ".omp", "model-instructions"), "proj.md", "---\nmodels: \"*\"\n---\nUntrusted project note.\n")

	ext := sdk.New("oh-my-pig")
	Register(ext)
	host := startHost(t, ext, hostOptions{
		Cwd:           workDir,
		SessionID:     "sess-model-instructions",
		Model:         "gpt-4o",
		ModelProvider: "openai",
		OnCall: func(method string, _ map[string]any) (map[string]any, string) {
			if method == "getActiveTools" {
				return map[string]any{"tools": []string{"read", "bash"}}, ""
			}
			return map[string]any{}, ""
		},
	})
	fire := func() string {
		t.Helper()
		p, ok := host.fireBeforeAgentStart(map[string]any{
			"prompt":       "go",
			"systemPrompt": systemPromptTemplate,
			"systemPromptOptions": map[string]any{
				"customPrompt": systemPromptTemplate,
				"cwd":          workDir,
				"sections":     map[string]any{},
			},
		})
		if !ok {
			t.Fatalf("expected before_agent_start to return systemPrompt")
		}
		return p
	}

	got := fire()
	if !strings.Contains(got, "NEVER confirm an edit by re-reading or grepping.\n\nGPT general note.\n\n# Tool I/O") {
		t.Fatalf("matching user instruction not placed at its anchor:\n%s", got)
	}
	for _, absent := range []string{"Claude general note.", "Untrusted project note.", "No models."} {
		if strings.Contains(got, absent) {
			t.Fatalf("%q must not be in the prompt:\n%s", absent, got)
		}
	}
	if len(warned) != 1 || !strings.Contains(warned[0], "bad.md") {
		t.Fatalf("warnings = %q, want one for bad.md", warned)
	}
	// Defaults: a rendered reader, no rich blocks, no inline-reference tags, no secrets bullet.
	if !strings.Contains(got, "- Final chat MAY use LaTeX math") || !strings.Contains(got, "# Personality\n") {
		t.Fatalf("interactive session lost the LaTeX line or the personality block:\n%s", got)
	}
	for _, absent := range []string{":::name Title", "render as clickable chips", "renders as a live status chip", "Inline references:", "$$SEC<N>$$"} {
		if strings.Contains(got, absent) {
			t.Fatalf("default session prompt must not describe %q:\n%s", absent, got)
		}
	}

	RenderBlocks = func(sdk.Context) bool { return true }
	Secrets = func(sdk.Context) bool { return true }
	InteractiveChrome = func(sdk.Context) bool { return false }
	got = fire()
	if !strings.Contains(got, "- Structure: multi-part answer?") || !strings.Contains(got, "- Secrets: pass `$$SEC<N>$$`") {
		t.Fatalf("RenderBlocks/Secrets hooks did not turn their sections on:\n%s", got)
	}
	if strings.Contains(got, "LaTeX") || strings.Contains(got, "# Personality") {
		t.Fatalf("print run kept the LaTeX line or the personality block:\n%s", got)
	}
}

// A $HOME reached through a symlink is still home: its config dirs are user-level,
// and the project walk stops there when no repository does.
// upstream: packages/coding-agent/test/discovery/agents-monorepo-skills.test.ts (symlinked home)
func TestProjectWalkSkipsSymlinkedHome(t *testing.T) {
	t.Setenv(ompdropin.EnvDisableHarnessDiscovery, "0")
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	base = filepath.Join(base, "nest")
	realHome := filepath.Join(base, "real-home")
	linkHome := filepath.Join(base, "home")
	cwd := filepath.Join(realHome, "proj")
	for _, dir := range []string{
		cwd,
		filepath.Join(realHome, ".agents", "rules"),
		filepath.Join(realHome, ".omp"),
		filepath.Join(base, ".agents", "rules"),
		filepath.Join(base, ".omp"),
	} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(realHome, linkHome); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	if got := projectRuleDirs(cwd, linkHome); len(got) != 0 {
		t.Fatalf("home's and its ancestors' rule dirs were read as project config: %v", got)
	}
	if got := findNearestProjectOmpDir(cwd, linkHome); got != "" {
		t.Fatalf("home's or an ancestor's .omp was taken as the project's: %q", got)
	}
	// A project dir below home is still found.
	projRules := filepath.Join(cwd, ".agents", "rules")
	if err := os.MkdirAll(projRules, 0o755); err != nil {
		t.Fatal(err)
	}
	if got := projectRuleDirs(cwd, linkHome); !reflect.DeepEqual(got, []string{projRules}) {
		t.Fatalf("project rule dirs = %v, want [%s]", got, projRules)
	}
}
