import * as fs from "node:fs";
import * as path from "node:path";
import { anchors, renderSpec } from "./oracle.ts";

const dir = import.meta.dir;
const testdataDir = path.resolve(dir, "..");

function toOhMyPig(blocks: string[]): string {
	return blocks.join("\n\n").replace("You are omp's trusted", "You are oh-my-pig's trusted");
}

// The three goldens are the prompt the port sends, so they also carry its second deliberate
// difference: no inline-reference bullet (PiG's composer does not tag attachments as `<IMG id=…/>`).
// The fixtures keep the bullet and are compared with BuildOptions.InlineReferences set.
function toPortGolden(blocks: string[]): string {
	const text = toOhMyPig(blocks);
	const without = text
		.split("\n")
		.filter(line => !line.startsWith("- Inline references: user-tagged"))
		.join("\n");
	if (without === text) throw new Error("inline-reference bullet not found; update toPortGolden");
	return without;
}

// 1. Golden: wave 1's 10 tools, no URL handlers, no preludes.
const wave1Spec = {
	tools: ["read", "edit", "write", "grep", "glob", "bash", "todo", "ask", "web_search", "fetch"],
	contextFiles: [{ path: "/work/repo/AGENTS.md", content: "Always run go test before committing." }],
	skills: [{ name: "deploy", description: "Deploy services safely to staging." }],
	model: "anthropic/claude-opus-4",
	personality: "default",
	urls: [],
	urlRef: [],
	preludes: [],
	bias: "balanced",
	eager: false,
	eagerAlways: false,
	taskBatch: true,
	scout: true,
	irc: false,
	secrets: false,
	mermaid: false,
	svg: false,
	embeds: false,
	autoGraph: false,
	reactions: false,
	autoQa: false,
	subagent: false,
};
fs.writeFileSync(path.join(testdataDir, "golden_prompt.txt"), toPortGolden(renderSpec(wave1Spec)) + "\n");

// 2. Golden: all default tools with a fake URL handler and a fake browser prelude.
const fullSpec = {
	tools: ["read", "bash", "edit", "ask", "eval", "glob", "grep", "task", "wait", "todo", "web_search", "write"],
	contextFiles: [{ path: "/work/repo/AGENTS.md", content: "Always run go test before committing." }],
	skills: [{ name: "deploy", description: "Deploy services safely to staging." }],
	model: "anthropic/claude-opus-4",
	personality: "default",
	urls: ["fake://<name>: fake test resource."],
	urlRef: [],
	preludes: [{ name: "browser", guidance: "# Browser sessions\n- Fake prelude guidance line." }],
	bias: "balanced",
	eager: false,
	eagerAlways: false,
	taskBatch: true,
	scout: true,
	irc: false,
	secrets: false,
	mermaid: false,
	svg: false,
	embeds: false,
	autoGraph: false,
	reactions: false,
	autoQa: false,
	subagent: false,
};
fs.writeFileSync(path.join(testdataDir, "golden_prompt_full.txt"), toPortGolden(renderSpec(fullSpec)) + "\n");

// 3. Golden: default omp v19.8.8 session with tools.commands=true (catalog mode, real omp summaries).
const toolCmdMounted = [
	{ name: "ast_edit", summary: "Perform AST-aware code edits (SHOULD be preferred for codemods)" },
	{ name: "debug", summary: "Debug a running process with DAP (debugger adapter protocol)" },
	{ name: "lsp", summary: "Query LSP (language server) for diagnostics, hover info, and references" },
];
const toolCmdDocs = [
	"## More commands (help on demand)",
	"- `ast_edit` — Perform AST-aware code edits (SHOULD be preferred for codemods)",
	"- `debug` — Debug a running process with DAP (debugger adapter protocol)",
	"- `lsp` — Query LSP (language server) for diagnostics, hover info, and references",
	"",
	"Run `<tool> --help` before first use.",
].join("\n");
const toolCmdSpec = {
	tools: ["read", "bash", "edit", "ask", "eval", "glob", "grep", "task", "wait", "todo", "web_search", "write"],
	contextFiles: [{ path: "/work/repo/AGENTS.md", content: "Always run go test before committing." }],
	skills: [{ name: "deploy", description: "Deploy services safely to staging." }],
	model: "anthropic/claude-opus-4",
	personality: "default",
	urls: [],
	urlRef: [],
	preludes: [],
	bias: "balanced",
	eager: false,
	eagerAlways: false,
	taskBatch: true,
	scout: true,
	irc: false,
	secrets: false,
	mermaid: false,
	svg: false,
	embeds: false,
	autoGraph: false,
	reactions: false,
	autoQa: false,
	subagent: false,
};
fs.writeFileSync(
	path.join(testdataDir, "golden_prompt_toolcmd.txt"),
	toPortGolden(renderSpec(toolCmdSpec, toolCmdMounted, toolCmdDocs)) + "\n",
);

// 4. Matrix of 48 branch-covering cases for stored oracle parity fixtures.
const base = {
	tools: ["read", "bash", "edit", "write"],
	contextFiles: [],
	skills: [],
	rules: [],
	alwaysApply: [],
	model: "",
	personality: "default",
	urls: [],
	urlRef: [],
	preludes: [],
	bias: "balanced",
	eager: false,
	eagerAlways: false,
	taskBatch: true,
	scout: true,
	irc: false,
	secrets: false,
	shaping: "",
	intentField: "",
	intentGuidance: "",
	mermaid: false,
	svg: false,
	embeds: false,
	autoGraph: false,
	reactions: false,
	autoQa: false,
	ovnfs: "",
	subagent: false,
	activeRepo: "",
	append: "",
	interactiveChrome: true,
	blocks: false,
	instructions: [] as Array<{ at: string; text: string }>,
	mounted: [] as string[],
	toolCommandDocs: "",
};

const cases: Array<{ name: string; spec: typeof base }> = [
	{ name: "minimal-default", spec: { ...base } },
	{ name: "empty-tools", spec: { ...base, tools: [] } },
	{ name: "personality-none", spec: { ...base, personality: "none" } },
	{ name: "with-model", spec: { ...base, model: "anthropic/claude-opus-4" } },
	{ name: "visuals-mermaid-only", spec: { ...base, mermaid: true } },
	{ name: "visuals-svg-only", spec: { ...base, svg: true } },
	{ name: "visuals-svg-and-mermaid", spec: { ...base, mermaid: true, svg: true } },
	{ name: "visuals-svg-and-autograph", spec: { ...base, svg: true, autoGraph: true } },
	{ name: "visuals-all", spec: { ...base, mermaid: true, svg: true, embeds: true, autoGraph: true, reactions: true } },
	{ name: "reactions-only", spec: { ...base, reactions: true } },
	{ name: "skills-only", spec: { ...base, skills: [{ name: "s1", description: "Skill one." }] } },
	{ name: "skills-hidden-filtered", spec: { ...base, skills: [{ name: "s1", description: "Visible." }, { name: "h1", description: "Hidden.", hide: true }] } },
	{ name: "skills-without-read", spec: { ...base, tools: ["bash"], skills: [{ name: "s1", description: "No read." }] } },
	{ name: "always-apply-only", spec: { ...base, alwaysApply: [{ name: "r1", content: "Always follow rule 1." }] } },
	{ name: "domain-rules-only", spec: { ...base, rules: [{ name: "go-style", globs: ["*.go", "cmd/**/*.go"], description: "Go style rules." }] } },
	{
		name: "skills-generic-and-domain-rules",
		spec: {
			...base,
			skills: [{ name: "s1", description: "Skill one." }],
			alwaysApply: [{ name: "r1", content: "Generic rule." }],
			rules: [{ name: "ts", globs: ["*.ts"], description: "TS rules." }],
		},
	},
	{ name: "urls-with-read", spec: { ...base, urls: ["skill://<name>: skill docs.", "local://<name>.md: shared artifact."] } },
	{ name: "urls-without-read-with-refs", spec: { ...base, tools: ["bash"], urls: ["proc://: jobs."], urlRef: ["proc://<id>: status", "local://<N>.log: spill"] } },
	{ name: "urls-empty-without-read-with-refs", spec: { ...base, tools: ["bash"], urls: [], urlRef: ["proc://<id>: status"] } },
	{ name: "think-scratchpad", spec: { ...base, tools: ["read", "think"] } },
	{ name: "tool-commands-catalog", spec: { ...base, mounted: ["lsp", "debug"], toolCommandDocs: toolCmdDocs } },
	{ name: "tool-commands-empty-docs", spec: { ...base, mounted: ["lsp"], toolCommandDocs: "" } },
	{ name: "intent-default-guidance", spec: { ...base, intentField: "i" } },
	{ name: "intent-custom-guidance", spec: { ...base, intentField: "i", intentGuidance: "short verb phrase." } },
	{ name: "secrets-without-intent", spec: { ...base, secrets: true } },
	{ name: "intent-secrets-and-shaping", spec: { ...base, intentField: "i", secrets: true, shaping: "- Shape output concisely." } },
	{ name: "specialized-no-read-with-write", spec: { ...base, tools: ["write"] } },
	{ name: "specialized-read-lsp-no-write", spec: { ...base, tools: ["read", "lsp"] } },
	{ name: "specialized-find-and-lsp", spec: { ...base, tools: ["read", "write", "lsp", "find"] } },
	{ name: "edit-without-bash-or-eval", spec: { ...base, tools: ["read", "edit"] } },
	{ name: "edit-with-eval-no-bash", spec: { ...base, tools: ["read", "edit", "eval"] } },
	{ name: "print-mode-no-chrome", spec: { ...base, interactiveChrome: false, personality: "none" } },
	{ name: "blocks-only", spec: { ...base, blocks: true } },
	{ name: "blocks-with-visuals-and-reactions", spec: { ...base, blocks: true, mermaid: true, svg: true, reactions: true } },
	{
		name: "instructions-every-anchor",
		spec: {
			...base,
			tools: ["read", "bash", "edit", "write", "task", "think", "todo"],
			skills: [{ name: "s1", description: "Skill one." }],
			append: "# Extra\nCustom append text.",
			instructions: [
				{ at: "engineering", text: "Engineering note.\nSecond line." },
				{ at: "engineering", text: "Second engineering note." },
				{ at: "skills_rules", text: "Skills note." },
				{ at: "tools", text: "Tools note." },
				{ at: "general", text: "General note." },
				{ at: "tool_io", text: "Tool I/O note." },
				{ at: "specialized_tools", text: "Specialized note." },
				{ at: "exploration", text: "Exploration note." },
				{ at: "delegation", text: "Delegation note." },
				{ at: "before_editing", text: "Before-editing note." },
				{ at: "verify", text: "Verify note." },
				{ at: "cleanup", text: "Cleanup note." },
				{ at: "delivery", text: "Delivery note." },
				{ at: "critical", text: "Critical note." },
				{ at: "append", text: "Append note." },
			],
		},
	},
	{
		name: "instructions-sparse-sections",
		spec: {
			...base,
			tools: [],
			personality: "none",
			subagent: true,
			instructions: [
				{ at: "engineering", text: "# A heading stays as written\n\n\nTwo blank lines above stay.   " },
				{ at: "skills_rules", text: "No skills, still placed." },
				{ at: "tools", text: "No tools, still placed." },
				{ at: "delegation", text: "No task tool, still placed." },
				{ at: "verify", text: "Hand-off note." },
				{ at: "critical", text: "- Critical bullet." },
				{ at: "append", text: "Only append." },
			],
		},
	},
	{
		name: "values-keep-their-own-blank-lines",
		spec: {
			...base,
			skills: [{ name: "s1", description: "Skill one." }],
			alwaysApply: [
				{ name: "r1", content: "\n\nRule one.\n\n\nAfter two blanks.   \n</not-a-closer>\n\n" },
				{ name: "r2", content: "# Rule two heading\n- bullet" },
			],
			shaping: "- Shape line one.\n\n\n- Shape line two.  ",
			mounted: ["lsp"],
			toolCommandDocs: "\n## Docs\n\n\n- `lsp` — query\n\n",
			contextFiles: [
				{ path: "/work/AGENTS.md", content: "# Title\n\n\n\nPara after three blanks.   \n\n| a | b |\n|---|---|\n| 1   | 2 |\n\n<tag>\n\ninside\n\n</tag>\n\n```js\nlet a = 1;   \n\n\n```\n" },
				{ path: "/work/sub/AGENTS.md", content: "Second file." },
			],
			append: "Append one.\n\n\nAppend after two blanks.   \n</critical>",
		},
	},
	{ name: "instructions-append-only", spec: { ...base, instructions: [{ at: "append", text: "First." }, { at: "append", text: "Second." }] } },
	{ name: "autoqa-with-edit", spec: { ...base, autoQa: true } },
	{ name: "autoqa-without-edit", spec: { ...base, tools: ["read", "bash"], autoQa: true } },
	{ name: "ovnfs-plain", spec: { ...base, ovnfs: "ovnfs" } },
	{ name: "ovnfs-with-quote", spec: { ...base, ovnfs: "/opt/my's/ovnfs" } },
	{ name: "ovnfs-without-bash", spec: { ...base, tools: ["read"], ovnfs: "ovnfs" } },
	{ name: "delegation-balanced-scout", spec: { ...base, tools: ["read", "task"], bias: "balanced", scout: true } },
	{ name: "delegation-balanced-no-scout", spec: { ...base, tools: ["read", "task"], bias: "balanced", scout: false, taskBatch: false } },
	{ name: "delegation-restrained-find-wait", spec: { ...base, tools: ["read", "task", "find", "wait"], bias: "restrained" } },
	{ name: "delegation-restrained-minimal", spec: { ...base, tools: ["read", "task"], bias: "restrained" } },
	{ name: "delegation-eager-with-irc", spec: { ...base, tools: ["read", "task"], bias: "eager", eager: true, irc: true } },
	{ name: "delegation-eager-always", spec: { ...base, tools: ["read", "task"], bias: "balanced", eager: true, eagerAlways: true } },
	{ name: "delegation-gated-off", spec: { ...base, tools: ["read", "task"], bias: "gated", eager: false } },
	{ name: "delegation-gated-on", spec: { ...base, tools: ["read", "task"], bias: "gated", eager: true } },
	{ name: "workflow-todo-ask-lsp", spec: { ...base, tools: ["read", "edit", "todo", "ask", "lsp"] } },
	{ name: "workflow-subagent", spec: { ...base, tools: ["read", "edit", "bash"], subagent: true, personality: "none" } },
	{
		name: "preludes-browser-and-computer",
		spec: {
			...base,
			preludes: [
				{ name: "browser", guidance: "# Browser\n- Line 1\n\n\n- Keep raw blank lines." },
				{ name: "computer", guidance: "# Computer\n- Desktop guidance." },
			],
		},
	},
	{
		name: "context-unclosed-fence-and-active-repo-and-append",
		spec: {
			...base,
			contextFiles: [{ path: "/work/AGENTS.md", content: "Rules:\n```bash\necho hi" }],
			activeRepo: "subrepo",
			append: "# Extra\nCustom append text.",
		},
	},
];

const fixtures = cases.map(({ name, spec }) => {
	const mountedObjs = spec.mounted.map(m => ({ name: m, summary: "" }));
	const expected = toOhMyPig(renderSpec(spec, mountedObjs, spec.toolCommandDocs));
	return { name, spec, expected };
});
fs.writeFileSync(path.join(dir, "anchors.json"), JSON.stringify(anchors) + "\n");

fs.writeFileSync(path.join(dir, "fixtures.json"), JSON.stringify(fixtures, null, 2) + "\n");
console.log(`Generated 3 goldens and ${fixtures.length} oracle fixtures.`);
