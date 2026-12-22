# internal/prompt — Upstream Mapping

Upstream repository: `oh-my-pi` (MIT, tag `v19.8.8`).

Re-checked at `v19.8.8`: `system-prompt.md`, `project-prompt.md`, `active-repo-context.md`, `date-cwd-reminder.md`, the three personalities, the 26 `builtin-rules/*.md`, `system-prompt.ts` (assembly and options), `session/model-instructions.ts`, `capability/model-instruction.ts`, `utils/model-patterns.ts`, `packages/utils/src/cgroup.ts`, the slot and layout rules of `packages/utils/src/template.ts`, and `discovery/helpers.ts` (`getProjectWalkDirs`). Everything else listed below was last compared at `v19.1.1`.

## Upstream Files Followed

- `packages/coding-agent/src/prompts/system/system-prompt.md` — static system prompt sections and tool/feature-gated policy rules (`piglets/oh-my-pig/prompts/system.md` and embedded `system-prompt.md`).
- `packages/coding-agent/src/prompts/system/project-prompt.md` — `<project-context>`, `<workstation>`, `<repo-rules>`, `<active-repo-context>`, trailing `<critical>`, and append prompt (`project-prompt.md`).
- `packages/coding-agent/src/prompts/system/active-repo-context.md` — single direct-child git repo note (`active-repo-context.md`).
- `packages/coding-agent/src/prompts/system/date-cwd-reminder.md` — per-turn local date & cwd `<system-reminder>` (`date-cwd-reminder.md`).
- `packages/coding-agent/src/prompts/system/personalities/{default,friendly,pragmatic}.md` — bundled personality presets (`personalities/`).
- `packages/coding-agent/src/session/model-instructions.ts`, `capability/model-instruction.ts`, `discovery/builtin.ts` (`loadModelInstructionFiles`), `utils/model-patterns.ts` (`compileModelGlob`): per-model instruction files (`model_instructions.go`).
- `packages/utils/src/template.ts`: the writer's layout rules (blank authored line becomes one separator, a line whose tags produced nothing leaves no trace, values and anchor texts go in as written) and `{% slot %}` anchors (`layoutTemplate`, `promptWriter` in `builder.go`). The template language itself is not ported; see below.
- `packages/utils/src/cgroup.ts`, `system-prompt.ts` (`describeResourceLimits`), `packages/utils/src/format.ts` (`formatBytes`): Linux cgroup memory and CPU limits in `<workstation>` (`cgroup.go`, `env_unix.go`).
- `packages/coding-agent/src/system-prompt.ts` — prompt assembly, `PERSONALITY.md` override, `dedupeContainedContextFiles`, `dedupeAlwaysApplyRules`, workstation OS/Arch formatting, skill-reader gating, `urls.Describe(host)` / `urls.Reference()` integration, `eval.EnabledPreludes(ctx)` raw guidance blocks, `quotePosixArgument` for `ovnfs`, `closeCodeFence` on context files.
- `packages/coding-agent/src/session/date-cwd-reminder.ts` — `DateCwdReminderInjector` (keeps system prompt byte-stable; per-root LRU state up to 8 roots, ordinal turn keys, sent-turn tracking, compaction/branch preservation, synthetic user turn prepend when only `compactionSummary`/`branchSummary`/`custom` is present).
- `packages/coding-agent/src/utils/active-repo-context.ts` — single direct-child git repo detection.
- `packages/coding-agent/src/utils/prompt-path.ts` — slash normalization (`normalizePromptPath`).
- `packages/coding-agent/src/utils/shell-quote.ts` — `quotePosixArgument` for `ovnfs`.
- `packages/coding-agent/src/discovery/at-imports.ts` — `@path/to/file` import expansion inside context files (per-chain cycle detection, repeated includes expanded, shared `MAX_AT_IMPORT_EXPANSIONS = 256` budget).
- `packages/coding-agent/src/discovery/helpers.ts`, `builtin.ts`, `agents.ts`, `builtin-defaults.ts`, `builtin-rules/*.md` & `capability/rule-buckets.ts` — standalone `AGENTS.md`/`CLAUDE.md` walk-up with home-ceiling rules, sticky `RULES.md` discovery, `.agents/rules` + `.omp/rules` + `.pig/rules` + user rules + 26 embedded bundled default rules, `ttsr.builtinRules` / `ttsr.disabledRules` / `PI_NO_RULES=1` filtering, `<domain-rules>` / `<generic-rules>` bucketing, and `urls.SetRulesProvider` wiring for `rule://<name>`.
- `packages/coding-agent/src/extensibility/skill-descriptions.ts` — `previewSkillDescription` (bounded 100-rune routing preview).
- `packages/utils/src/prompt.ts` — `format()` post-render normalizer (ECMA/Unicode whitespace trimming, blank-line collapsing, closing-tag blank-line stripping, table compaction, fenced-block preservation) and `closeCodeFence()`.
- `packages/utils/src/dirs.ts` — `standardizeMacOSPath` (`StandardizePromptCwd`: strips macOS `/private` prefix when both spellings resolve to the same real path).
- `packages/coding-agent/src/workspace-tree.ts` + `crates/natives/src/workspace.rs` — `BuildWorkspaceTree`, `RenderWorkspaceTreeBlock`, `RenderDirContext` (`<workspace-tree>` and `<dir-context>` gated behind `includeWorkspaceTree`, default `false`, reusing `internal/search.IgnoreMatcher`).

## Oracle Test Tooling

`testdata/oracle/` contains the bun oracle (`oracle.ts` and `generate.ts`). `oracle.ts` imports `packages/utils/src/prompt.ts` from an omp checkout at `v19.8.8` (`$OMP_SRC`) and renders omp's own templates the way `buildSystemPrompt` does (`prompt.doc`, anchors filled with `block(at).append`, `renderDocumentTracked`). `generate.ts` writes `testdata/golden_prompt.txt`, `testdata/golden_prompt_full.txt`, `testdata/golden_prompt_toolcmd.txt`, `testdata/oracle/fixtures.json` (55 option sets, one per template branch) and `testdata/oracle/anchors.json` (the template's slot names). `go test` reads only the stored files and needs no bun runtime. Regenerate with `OMP_SRC=<omp checkout> bun generate.ts`.

The fixtures are omp's output with only the role line changed, and are compared with `BuildOptions.InlineReferences` set. The three goldens are the prompt the port sends, so they also lack the inline-reference bullet (see Changed on Purpose).

`omp_block0..4.txt` and `omp_ui_block0.txt` are captures from a real `omp` 19.1.1 run. No test reads them; they were not re-captured for 19.8.8.

## Host Ownership (No Double Injection)

- **Context files (`AGENTS.md` / `CLAUDE.md`) and Skills**: PiG discovers both at startup and on `/reload` and delivers them to extensions in `before_agent_start` under `data["systemPromptOptions"]["contextFiles"]` and `data["systemPromptOptions"]["skills"]`. This package consumes those host-provided lists (applying omp's `@`-import expansion, containment deduplication, unclosed-fence closing, and `read`-tool skill gating) and returns `{"systemPrompt": rendered}` to force the complete prompt, which suppresses PiG's built-in `<project_context>` and `<skills>` XML wrappers.
- **Internal URLs**: Populated dynamically from `urls.Describe(host)` (and `urls.Reference()` when `read` is not active). The `# Internal URLs` heading and lead sentence render unconditionally, matching `system-prompt.md:67-76`.
- **Eval Preludes**: Populated dynamically from `eval.EnabledPreludes(ctx)` (`p.GuidanceText(ctx)` blocks appended raw as separate blocks between `⁂ Critical` and `<project-context>`; `browser` and `computer` prelude presence also gates `# 2. Verify` UI bullets).
- **Tool Commands**: Populated dynamically from `prompt.ToolCommands(ctx)` (nil by default; integrator wires `internal/toolcmd` docs). Active tools from `ctx.GetActiveTools()` are filtered through `toolcmd.AdvertisedTools(ctx, active)` so mounted and special commands that remain in PiG's active list for direct-call fallback stay out of `# Tool Inventory`; mounted command names still satisfy `{{#has tools ...}}` gates (e.g. `lsp`). Without the bash transport wired, output equals omp with `tools.commands: false`.
- **System prompt mechanism**: `piglets/oh-my-pig/piglet.yaml` sets `systemPrompt: { file: ./prompts/system.md }` containing omp's static text with `{{slot}}` placeholders (`{{slot_<name>}}` lines are the 13 model-instruction anchors); `before_agent_start` fills the slots from the session's live active tools (`ctx.GetActiveTools()`), model (`ctx.ModelQualified()`), workstation info, context files, skills, sticky `RULES.md`, registered URL handlers, enabled eval preludes, and mounted tool commands. If the user passes `--system-prompt` or a custom `SYSTEM.md` without placeholders, the hook returns `(nil, nil)` and leaves the user's prompt untouched.

## Tests Ported

`prompt_test.go`, `model_instructions_test.go`, `cgroup_test.go`, `workspace_tree_test.go`:
- `TestPigletSystemPromptMatchesEmbedded`: `piglets/oh-my-pig/prompts/system.md` matches embedded `system-prompt.md`.
- `TestGoldenWave1Tools`, `TestGoldenDefaultToolsWithURLAndPrelude`, `TestGoldenToolCommandsDefaultSession`: byte-identical goldens from the omp `v19.8.8` oracle (minus the inline-reference bullet).
- `TestOracleFixtureParity` (55 subtests): byte-identical comparison, blank lines included, against stored omp `v19.8.8` oracle outputs covering every template branch, every anchor, and values with their own blank lines.
- `TestPromptAnchorsMatchUpstreamTemplate`: `PromptAnchors` equals the slot names read off omp's template.
- `TestParseModelInstructionFile`, `TestCompileModelGlob`, `TestDiscoverAndResolveModelInstructions`, `TestModelInstructionWithoutAnchorJoinsProjectBlock`, `TestHookModelInstructionsAndPortGates`: `session/model-instructions.ts` behaviour, the project trust gate, and the session hook's defaults.
- `TestReadCgroupLimits`, `TestDescribeResourceLimits`: `packages/utils/test/cgroup.test.ts`, `system-prompt-model.test.ts` (resource limits).
- `TestProjectWalkSkipsSymlinkedHome`: `discovery/agents-monorepo-skills.test.ts` (symlinked home).
- `TestUnregisteredToolsNotNamed`: unregistered tools omitted from tool-gated sections.
- `TestWorkstationOSFromPlatformAndRelease`: `system-prompt-kernel.test.ts`.
- `TestModelInWorkstationBlock`: `system-prompt-model.test.ts`.
- `TestKeepsDateAndCwdOutOfSystemPrompt`, `TestActiveChildRepoContext`: `system-prompt-dedup.test.ts`.
- `TestPersonalityOverride`: `system-prompt-personality.test.ts`.
- `TestDedupeContainedContextFiles`: `system-prompt-context-dedup.test.ts`.
- `TestDiscoverContextFilesAndAtImports`, `TestAtImportsUpstreamCases`: `system-prompt-dedup.test.ts`, `discovery/at-imports.test.ts`.
- `TestFormatUnicodeAndCloseCodeFence`: `packages/utils/src/prompt.ts` Unicode whitespace trimming and `closeCodeFence`.
- `TestSystemPromptInventoryUpstreamCases`, `TestSkillsHiddenAndReaderGated`: `system-prompt-inventory.test.ts`.
- `TestDateCwdReminderInjector`: `date-cwd-reminder.test.ts`.
- `TestPreviewSkillDescription`, `TestMultipleSessionsAndDoubleRegister`, `TestRegisterEndToEnd`, `TestSubagentSessionHook`, `TestIntentHookAndEnvOverride`, `TestToolCommandsRunsBeforeActiveTools`, `TestSchemeHostHooksCfgAndOut`, `TestTaskIRCClauseDefaultAndHook`, `TestToolInventoryPreservesActiveToolOrder`, `TestStandardizePromptCwd`, `TestToolInventoryFiltersMountedAndSpecialActiveTools`, `TestEvalPreludeGuidanceForSession`: port-side wiring.

## Settings Read

| Upstream setting / input | Upstream default | Status in `internal/prompt` |
|---|---|---|
| `personality` (`system-prompt.ts:764`) | `"default"` | Builder option exists; hook uses `PersonalityNone` when `SubagentSession(ctx)` is true and `PersonalityDefault` (+ `<agentDir>/PERSONALITY.md`) otherwise |
| `includeModelInPrompt` (`system-prompt.ts:763`) | `true` | Builder honours `Model != ""`; hook passes `ctx.ModelQualified()` |
| `encourageEdits` | removed upstream | Removed here too: `BuildOptions.EncourageEdits` is gone and the `<critical>` edit block renders whenever `edit` and `bash` are both active. The `encourageEdits` key is still in `internal/settings/schema.json` until integration drops it. |
| `interactiveChrome` (`sdk.ts`: `printMode !== true`) | `true` | Wired via `prompt.InteractiveChrome` hook (nil means true). False drops the LaTeX/color line and the personality block. |
| `renderBlocks` (`sdk.ts`: `tuiTranscript`) | `true` in the TUI | Builder option `RenderBlocks`, hook `prompt.RenderBlocks` (nil means false). Off until the frontend draws `:::` blocks and chips. |
| `modelInstructions` (`model-instructions/*.md`) | none | Discovered and resolved in the session hook for `ctx.ModelQualified()`; parse failures go to `prompt.ModelInstructionWarning`. |
| `delegationBias` (model catalog `task/prompt-policy.ts:8`, not a user setting) | `"balanced"` | Builder option exists (default `"balanced"`); not derived from model catalog |
| `task.eager` (`system-prompt.ts:114`) | `false` | Builder option exists (`EagerTasks`, `EagerTasksAlways`); not wired to settings |
| `task.batch` (`system-prompt.ts:115`) | `true` | Builder option exists (default `true`); not wired to settings |
| `tui.renderMermaid` (`modes/settings.ts:448`) | `true` | Builder option exists (default `false`); not wired (`pig-tern` has no Mermaid renderer) |
| `tui.renderSvg` (`modes/settings.ts:460`) | `true` | Builder option exists (default `false`); not wired (`pig-tern` has no inline SVG renderer) |
| `tui.renderEmbeds` (`modes/settings.ts:473`) | `true` | Builder option exists (default `false`); not wired (`pig-tern` has no embed renderer) |
| `tui.autoGraph` (`modes/settings.ts:486`) | `"auto"` | Builder option exists (default `false`); not wired (`pig-tern` has no auto-graph renderer) |
| `tui.reactions` (`modes/settings.ts:519`) | `true` | Builder option exists (default `false`); not wired (`pig-tern` has no reaction badge) |
| `tools.intentTracing` (`tools/settings.ts:993`, `sdk.ts:497,4655`) | `true` (on in interactive TUI) | Wired via `prompt.Intent` hook (follows `tools.intentTracing` / interactive host only, NOT `PI_NO_INTENT`); `PI_INTENT_PROMPT` env override honoured (`system-prompt.ts:1138-1140`) |
| `out.enabled` | removed upstream at 19.8.x | `prompt.OutReplies` hook and `BuildOptions.OutReplies` are still here, feeding `urls.SchemeHost.OutReplies`; they go when integration removes `out://` |
| `settingsApproval` (`cfg-protocol.ts:352-354`, `sdk.ts:4673`, `main.ts:2445`) | `true` in interactive TUI | Wired via `prompt.SettingsApproval` hook (nil/false until integrator assigns) feeding `urls.SchemeHost.SettingsApproval` |
| `task.maxRecursionDepth` / `isIrcEnabled` (`irc/messaging.ts:16-20`, `sdk.ts:4664`) | `2` (`isIrcEnabled = true`) | Defaults to `true` when `task` is active; overridable via `prompt.TaskIRC` hook |
| `dev.autoqa` (`tools/settings.ts:1184`) | `true` | Builder option exists (`AutoQAEnabled`); not wired (`report_issue` tool/device not ported) |
| `tools.commands` / `tools.commandDocs` (`tools/settings.ts:1122-1139`) | `true` / `"catalog"` | Wired via `prompt.ToolCommands` hook (nil until integrator assigns `internal/toolcmd`) |
| `secrets.enabled` (`sdk.ts`: `isSecretsPasteEnabled`) | `false` | Builder option `SecretsEnabled`, hook `prompt.Secrets` (nil means false; the integrator assigns it from `internal/secrets`) |
| `ovnfs.path` (`system-prompt.ts:117`) | `""` | Builder option exists (with POSIX single-quoting); not wired |
| `includeWorkspaceTree` (`session/settings.ts:479`, `system-prompt.ts:765`) | `false` | Wired via `prompt.IncludeWorkspaceTree` hook (default `false`; scans and injects `<workspace-tree>` + `<dir-context>` when enabled) |

## Changed on Purpose

- The role line reads "You are oh-my-pig's trusted coding assistant." where omp's reads "You are omp's trusted coding assistant.": oh-my-pig is an homage and does not tell the model, or through it the user, that it is omp.
- The session hook leaves out omp's unconditional `# Tool I/O` bullet "Inline references: user-tagged `<TAG id="N" …/>` … becomes `$$<TAG><N>$$`". PiG's composer does not tag attachments that way, so the model would be told about tokens it never sees. `BuildOptions.InlineReferences` renders it for the oracle comparison.
- The rich-block section (`renderBlocks`) is off in every session until `prompt.RenderBlocks` is assigned. omp turns it on whenever its TUI transcript is the reader.
- Project `model-instructions/*.md` files (`<cwd>/.pig`, `<cwd>/.omp`) are read only when the project is trusted (`projecttrust.IsTrusted`). omp reads them without a trust check. User files under `<agentDir>/model-instructions` always apply. `<cwd>/.pig/model-instructions` is an addition; it wins over `.omp` for a file of the same name.
- Model-instruction frontmatter is read by a small strict parser (`key: scalar`, `key: [a, b]`, `key:` with `- item` lines). Anything else skips the file with a warning, where omp's YAML parser would accept more.
- Model globs are translated to a regular expression (`*` and `?` stop at `/`, `**` crosses it, `[...]`, `{a,b}`) in place of `Bun.Glob`.
- A retry fallback does not keep its primary model's instructions: the hook has no notion of a fallback hop and uses the session's current model.

## Not Ported

| Upstream feature | Why omitted |
|---|---|
| Inline non-native tool catalog (`inlineToolDescriptors`, `nativeTools: false`, Harmony `namespace functions { … }`) | PiG uses native provider tool calling for all models; only the compact `# Tool Inventory` list mode is rendered. |
| Tool wire-name remapping (`customWireName`) and per-tool `readsSkillUris` capability flag | PiG's `sdk.Context.GetActiveTools()` returns tool names only (not labels, wire names, or custom capability flags). |
| Subagent extra prompt rules (`excludeAgentsMd`, appended `subagent-system-prompt.md`) | `prompt.SubagentSession` sets `Subagent: true` and `PersonalityNone` (`# 2. Hand-off`, no `# Personality`), while `excludeAgentsMd` filtering and `subagent-system-prompt.md` appending remain owned by `internal/agents`. |
| Default-on interactive blocks in live hook (`dev.autoqa`, `tui.reactions`) | `report_issue` QA reporting is not ported and `pig-tern` has no emoji reaction badges. |
| `dsm` eval prelude guidance block | The `dsm` eval prelude is not ported in `internal/eval`; `internal/prompt` renders whatever `eval.EnabledPreludes(ctx)` returns, so the `dsm` guidance block is absent until that prelude exists. (`commit` IS ported in `internal/commit` and its guidance block is rendered.) |
| Additional workspace roots in the prompt (`additionalWorkspaceRoots`, `<workspace-roots>`) | Not rendered: `{{workspace_roots}}` is always empty. |
| Other `urls.SchemeHost` inputs omp now passes (`crossInstanceAgents`, `agentMessaging`, `mcpUriAccess`, `securityEnabled`) | The fields belong to `internal/urls`; this package passes the ones that exist there. |
| Template overrides (`SYSTEM_TEMPLATE.md`, `--system-prompt-template`, `systemPromptTemplates`, `custom-system-prompt.md`) and omp's template language (`{% if %}`, `{% for %}`, filters) | PiG handles `SYSTEM.md` and `--system-prompt` natively (which our `before_agent_start` hook respects by passing through any custom prompt lacking our slot markers). The template language is not ported: `system-prompt.md` here keeps omp's static lines and names one `{{slot}}` per conditional block, which Go code fills. So the 19.8.x fixes "malformed `SYSTEM_TEMPLATE.md` warns and falls back" and "unreadable `--system-prompt` path is an error" have nothing to apply to. |
| SQLite-backed LLM skill description compression (`SkillDescriptionStore`, `createSkillDescriptionCompressor`) | Uses omp's deterministic `PreviewSkillDescription` (100-rune bounded preview) without background LLM compression or SQLite cache. |
| Third-party rule providers & TTSR streaming interruption (`.cursor/rules`, `.windsurf`, `.cline`, live TTSR trigger matching) | Sticky `RULES.md`, `.agents/rules` / `.agent/rules` / `.omp/rules` / `.pig/rules`, user `rules/`, and omp's 26 bundled default rules are ported (with `<domain-rules>`, `<generic-rules>`, and `rule://<name>` resolution); third-party IDE rule providers and TTSR streaming rule interruption are omitted. |
| Session-journaled `DateCwdReminderJournal`, per-call context message markers, `systemPrompt` guard, and mid-turn `developer` control messages | PiG's `EventContext` carries only `messages` (no `systemPrompt`, no per-call marker symbol, no `role: "developer"` message type, and no session branch-entry journal API). Mid-loop rollovers are held until the next unsent user turn rather than dropped or retroactively applied. |
| Mid-run prompt rebuild on tool-set change | PiG invokes `before_agent_start` once at run start; extensions have no mid-run system-prompt rebuild hook. |
| Multi-block `systemPrompt: string[]` return for Anthropic head cache breakpoint splitting | PiG's `before_agent_start` `systemPrompt` override accepts a single `string`, not `[]string`. The static prompt, raw eval prelude guidance blocks, and `project-prompt.md` are joined with `\n\n`. |
| `NULL_PROMPT=true` env escape hatch | Test-only internal omp harness toggle; not needed in oh-my-pig. |
