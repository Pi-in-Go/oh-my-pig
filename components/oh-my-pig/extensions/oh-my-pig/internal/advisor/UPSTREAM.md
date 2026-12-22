# Upstream: `internal/advisor`

Follows omp release tag **`v19.1.1`** (`31ffee513f`) plus wolfiesch's **PR #17563** (`minSeverity` floor).

## Upstream files followed

- `packages/coding-agent/src/slash-commands/builtin-collaboration.ts:63-179` (`/advisor [on|off|toggle|status|severity [nit|concern|blocker]|dump [raw]|configure]`)
- `packages/coding-agent/src/advisor/settings.ts` (`advisor.enabled`, `advisor.immuneTurns`, `advisor.reviewMode`, `advisor.reviewInterval`, `advisor.maxNotesPerUpdate`, `advisor.continueSeverity`, `advisor.syncBacklog`, `advisor.evictStaleResults`, plus PR #17563 `PIG_ADVISOR_MIN_SEVERITY` env fallback)
- `packages/coding-agent/src/advisor/config.ts` (`WATCHDOG.yml` / `WATCHDOG.yaml` discovery, per-slug merge, tool filtering, `minSeverity` / `min_severity` floor parsing, edit path resolution)
- `packages/coding-agent/src/advisor/watchdog.ts` (`collectConfigCandidates`, `discoverWatchdogFiles`)
- `packages/coding-agent/src/advisor/emission-guard.ts` (`normalizeAdvisorNote`, `SUPPRESSED_NORMALIZED_PHRASES`, PR #17563 `SuppressBelowFloor` checked BEFORE dedupe history and budget consumption, rank-aware session dedupe, per-update non-blocker budget with blocker exemption)
- `packages/coding-agent/src/advisor/advise-tool.ts` (`formatAdvisorBatchContent`, `<advisory>` XML framing with `guidance="weigh, don't blindly obey"`, `isAdvisorInterruptImmuneTurnActive`, `AdviseTool`)
- `packages/coding-agent/src/advisor/runtime.ts` (`quarantineAdvisorUnsafeOutput`, background review execution, quota error handling)
- `packages/coding-agent/src/advisor/transcript-recorder.ts` (`__advisor.jsonl` / `__advisor.<slug>.jsonl` persistence and cost loading)
- `packages/coding-agent/src/session/session-advisors.ts:3149-3231` (`formatAdvisorStatus`, `formatAdvisorHistoryAsText`)
- `packages/coding-agent/src/prompts/advisor/system.md` (tag `v19.8.8`, embedded as `prompts/system.md`) and `advise-tool.md` (tag `v19.8.8`, unchanged since `v19.1.1`)

## Stdlib-only & PiG SDK adaptations

- **YAML parser**: `ParseWatchdogYAML` parses omp's `WATCHDOG.yml` subset with Go stdlib only (no third-party YAML library) to honour zero external dependencies.
- **Child-only `advise` tool**: `advise` is never registered on primary sessions; it is passed solely via `sdk.CreateAgentSessionOptions.CustomTools` to advisor child sessions (or via the `SpawnAdvisorSubagent` hook).
- **Advisory delivery**: Pending `<advisory>` notes are injected on the next primary turn via `EventBeforeAgentStart` (hidden custom message `advisor-notes`) instead of omp's live mid-stream steer channel (PiG SDK does not expose mid-turn advisor steering).
- **Cost & history persistence**: Recorded via stdlib JSONL scanning/appending in `<sessionDir>/__advisor[.<slug>].jsonl` (no SQLite) and published to Tern's composer footer via `surface.SetComposerMeta` (`AdvisorCost`).
- **`/advisor configure`**: Prints resolved project/user `WATCHDOG.yml` paths, active files, warnings, and a starter schema template instead of opening omp's custom TUI overlay.
- **Default off**: `advisor.enabled` defaults to `false`; when disabled, zero background calls, zero `<advisory>` injections, and zero extra tools are created.
- **Minimum severity floor (PR #17563)**: Configured per-advisor or top-level in `WATCHDOG.yml` (`minSeverity` / `min_severity`), session-level via `/advisor severity [nit|concern|blocker]`, or via the `PIG_ADVISOR_MIN_SEVERITY` env var (without adding a new key to `internal/settings/schema.json`). Defaults to `"nit"` (unchanged behavior). Notes below the floor are dropped with `SuppressBelowFloor` (`"below-floor"`) BEFORE budget counting, dedupe recording, deferred/pending storage, or wake/interrupt tracking.

## Re-checked at v19.8.8

- `prompts/advisor/system.md` is now embedded whole. Until this pass the port sent a hand-copied prompt that stopped after `<communication>` and had lost its backticks, so the advisor never saw the `<critical>` and `<completeness>` sections.
- `advisor/runtime.ts`, `session/session-advisors.ts`, `slash-commands/builtin-collaboration.ts`: the v19.6.0 to v19.8.8 changes are provider-state and view-session plumbing (latches, wire tools, telemetry ids, `viewSession`). Nothing in them applies to a PiG child session. Thinking budgets for advisor requests are set by the PiG host, not here.

Changed on purpose in `prompts/system.md` (two lines removed, nothing added):

- "`[in progress — more steps follow]` update heading..." is removed: the port reviews finished turns and sends no such heading.
- "Tool transcript fields labeled `Ask input` or `Tool result` are rendered evidence..." is removed: the port's delta shows `[tool_call: name args]` lines and no tool results.

Not re-checked: the v19.1.1 to v19.6.0 changes to `advisor/runtime.ts` (178 lines), `loop-guard.ts`, `transcript-recorder.ts` and `session/session-advisors.ts` (609 lines).
