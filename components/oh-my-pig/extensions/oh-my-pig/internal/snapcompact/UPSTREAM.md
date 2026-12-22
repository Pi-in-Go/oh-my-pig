# Upstream Provenance — `internal/snapcompact`

Ported from **omp v19.1.1** (`github.com/can1357/oh-my-pi`, MIT). The rows marked v19.8.8 were re-checked
against that tag; the rest are as ported. Upstream moved `session/compact-modes.ts` and
`session/compaction-methods.ts` to `session/compaction/{registry,types,labels}.ts`, and
`session/shake-types.ts` to `session/compaction/shake.ts`; the line numbers in the table are v19.1.1's.

## Ported Source Files

| Upstream file | Lines | Go target | Notes |
| --- | --- | --- | --- |
| `crates/natives/src/snapcompact.rs` | 55–1240 | `fonts.go`, `render.go` | X.org BDF (`5x8`, `6x12`, `8x13`) & `unscii-8.hex` parsers, 10-color palette, `Layout` state machine (row-major grid + 2-column doc layout, `U+000E`/`U+000F` dim spans, `U+2588` full-block newline fill, 6-hue sentence ink, `lineRepeat` highlight bands), Lanczos3 stretch resampling, and pure-stdlib indexed/RGBA PNG encoding. |
| `crates/natives/src/fonts/{5x8,6x12,8x13}.bdf`, `unscii-8.hex` | — | `fonts/*.gz` | Embedded via `//go:embed` (deterministic gzip, ~104 KB total). Public-domain X.org misc-fixed BDF fonts and unscii-8 bitmap font (digit `0` already disambiguated with slash/bar). |
| `packages/snapcompact/src/snapcompact.ts` | 80–2721 | `shapes.go`, `normalize.go`, `compact.go` | `ShapeVariants` (all 17 variants), `IdealShapeVariant`, `ResolveShape`, `DenseCompanion`, `ComputeGeometry`, `ProviderImageBudget`, `FrameDataBytesBudget`, `MaxFramesForDataBudget`, `ReaderIncludesThinking`, `SerializeConversation`, `ElideDataUrls`, `Normalize`, `ScanRenderability`, `DimStopwords`, `Wrap`, `paginateCells`, `planArchive` (foveated HQ/LQ/HQ + verbatim text edges), `HistoryBlocks` (newest-first byte cap + gap notices), `ViewWithoutFrames`, and `Compact`. |
| `packages/snapcompact/src/prompts/snapcompact-summary.md` | 1–27 | `compact.go` (`renderSnapcompactSummary`) | Exact reading guide, scope legend (thinking-aware), grid notes, `FILES` and `HISTORY` sections. |
| `packages/coding-agent/src/session/compact-modes.ts` | 16–107 | `register.go` (`ParseCompactArgs`, `onInput`) | `/compact snapcompact`, `/compact soft [focus]`, `/compact handoff [focus]`, `/compact remote [focus]`, and focus-rejection on `/compact snapcompact`. |
| `packages/coding-agent/src/session/compaction-methods.ts` | 45–51 | `register.go` (`DefaultMethodOrder`, `wantsSnapcompactForMethodOrder`) | Honors `compaction.methodOrder` (default at v19.8.8 `["remote", "snapcompact", "handoff", "spotlight", "shake", "smolscan", "soft"]`) and `snapcompact.shape`. |
| `packages/coding-agent/src/session/session-maintenance.ts` | 1554–1665, 4287–4467 | `register.go`, `compact.go` (`ComputeMaxFrames`, `onSessionBeforeCompact`) | Local vision-model gating, 5% renderability preflight, standing payload byte cap with 2-pass re-render shrink, and fallback to PiG's default LLM compaction (`soft`) when unavailable. |
| `packages/agent/src/compaction/messages.ts` | 248–268 | `register.go` (`onContext`) | Re-attaches persisted snapcompact PNG frames + verbatim text edges on `EventContext` by rewriting `compactionSummary` into a multimodal `user` message (`[{type:"text", text:summary}, ...HistoryBlocks]`), with automatic `ViewWithoutFrames` text-only fallback for non-vision or thinking-scrubbed readers. |
| `packages/coding-agent/src/session/shake-types.ts` | 8–58 | `shake.go` (`ShakeMode`, `ShakeResult`, `FormatShakeSummary`) | `/shake` modes (`elide`, `images`, `thinking`, `all`) and summary formatting. |
| `packages/coding-agent/src/slash-commands/builtin-lifecycle.ts` | 123–130, 320–347 | `shake.go` (`ParseShakeMode`, `shakeCompletions`, `registerShake`) | `/shake [elide\|images\|thinking\|all]` slash command with completions and `EventInput` interception. |
| `packages/coding-agent/src/session/session-maintenance.ts` | 865–910, 1025–1247 | `shake.go` (`planShakeOnBranch`, `applyShakeOnContext`, `elideLargeToolResults`, `elideSupersededReads`) | Immediate `EventContext` stripping + durable `context_edit` boundary drafts at `EventTurnEnd`; large (>8 KB) older `toolResult` head/tail elision with `WriteSpill` hook and conservative `compaction.supersedeReads` pruning. |
| `packages/agent/src/compaction/pruning.ts` | 668–687 | `shake.go` (`parseReadSupersedeKey`, `elideSupersededReads`) | Same-file + same-range read superseding with write/edit/bash mutation invalidation. |
| `packages/coding-agent/src/session/context-settings.ts` | 76–87, 106–206, 282–286 | `midturn.go` (`ResolveMidTurnThreshold`, settings readers) | `compaction.enabled`, `compaction.midTurnEnabled`, `compaction.thresholdPercent`, `compaction.thresholdTokens`, `compaction.keepRecentTokens`, `contextPromotion.enabled`, `contextPromotion.target` / `modelRoles.slow`. |
| `packages/coding-agent/src/session/session-maintenance.ts` | 738–740, 2569, 3210, 3357–3600, 3925–4000 | `midturn.go` (`onTurnEnd`, `maybeBuildMidTurnCompaction`, `onSessionCompactFailed`, `onAgentBeforeSettle`) | Mid-turn snapcompact compaction boundary drafts during active tool loops (`len(toolResults) > 0`), threshold precedence (`thresholdTokens` > `thresholdPercent` > 90% fallback), and overflow context promotion via `ctx.SetModelNamed` + `context_edit` omission + `continue: true` (1-per-turn loop guard). |
| `packages/agent/src/compaction/compaction.ts` | 403–437 | `midturn.go` (`ResolveMidTurnThreshold`) | Fixed token threshold precedence over percent threshold and fallback clamp. |
| `packages/coding-agent/src/session/snapcompact-inline.ts` | 1–891 | `inline.go` (`PlanInlineSwaps`, `EncodeReadForFrames`, `CountFrames`, `RenderMany`, `ReaderImagesReadResults`, `onContextWithSystem`) | Per-request inline imaging on `EventContextWithSystem` (`snapcompact.systemPrompt`: `"none"`\|`"agents-md"`\|`"all"`, `snapcompact.toolResults`: bool); strict default no-op, vision gate, savings gate (`0.9`), `MAX_SYSTEM_PROMPT_FRAMES = 6`, `MIN_TOOL_RESULT_TOKENS = 3000`, `read` indentation brackets + header lift, source-image preservation, `imageLimit` cap backstop retracting newest swaps first, and per-session render cache with stale eviction. |
| `packages/coding-agent/src/prompts/system/snapcompact-{system-stub,system-frames-note,context-stub,context-frames-note,toolresult-note,read-note}.md` | 1–7 | `inline.go` | Verbatim prompt stubs, frame headers, tool-result note, and indentation legend. |
| `packages/coding-agent/src/session/context-settings.ts` | 415–454 | `inline.go` (`resolveInlineOptions`) | `snapcompact.systemPrompt` and `snapcompact.toolResults` settings (both default off). |

## Re-checked at v19.8.8

| Upstream | Port |
| --- | --- |
| `snapcompact.ts` `providerFrameBudget`: half the provider image budget, at least one frame (`ffcfb95ef4`) | `ProviderFrameBudget`, and through it `ComputeMaxFrames`. |
| `providers/stencil.kdl`: 90 images, 58,720,256 inline image bytes, on Stencil Cloud's own host only | `ProviderImageBudget`, `FrameDataBytesBudget` (`isStencilBudgetedHost`). |
| `snapcompact-inline.ts` `planInlineSwaps` `decided`, `SentToolResultForms` (`fa42b655ce`): a tool result keeps the form it was first sent in | `InlinePlanInput.Decided`, `inlineState.sentForms`. omp keeps the memory for one sent-form epoch of the model; the port keeps it per model until `inlineState.clear()` (compaction, session switch) or until tool-result imaging is turned off. |
| `session-manager.ts` `snapcompactHistoryBlocks(archive, maxFrameDataBytes)` (`3e68168c4f`) | Already so: `onContext` passes `FrameDataBytesBudget(target)` to `HistoryBlocks`. |
| `compaction/registry.ts` `DEFAULT_COMPACTION_METHOD_ORDER` gained `spotlight` and `smolscan` | `DefaultMethodOrder` lists them; the walk passes over both, so the outcome is unchanged. |

Not ported from the same range:

| Upstream | Why |
| --- | --- |
| `compaction.idleEnabled` (default now `true`), `compaction.idleMethodOrder`, cold-resume and model-switch compaction (`session-maintenance.ts` `runIdleCompaction`, `evaluateIdleCompactionGate`) | The port has no idle compaction. It needs the prompt-cache state of the model and a timer on an idle session, which the host owns. The setting is in the schema and read by nothing. |
| `spotlight` and `smolscan` compaction methods | Spotlight ranks history against the current request; smolscan asks a small model what to prune. Neither is ported; an order naming only them leaves compaction to PiG's summary. |
| `stampCapRetractions` sent-form stamps (`prunedAt`) | The port never stamped cap retractions; a retracted result goes out as text and is then remembered as text. |
| Budgeted shake sheds thinking before files (`packages/agent/src/compaction/shake.ts` `planProgressiveShake`, `c8fa5a45c0`) | The port's `/shake` runs one named mode at a time and has no token-budgeted progressive plan. |
| Next method after a failed or oversized remote compaction (`session-maintenance.ts`) | `remote` is the host's; the port skips it in the order. |
| Count and byte clamps that remember what they evicted (`provider-image-budget.ts`) | Request-level image eviction is not in this package. |
| Bundled DejaVu Sans Mono fallback for hosts without fonts (`crates/natives/src/snapcompact.rs`) | Not needed: the port embeds its bitmap fonts and never reads system fonts. |

## Deliberate Omissions & Host-SDK Notes

| Upstream feature | Reason |
| --- | --- |
| Embedded `Silver.ttf` (3.7 MB, CC BY 4.0) TrueType CJK fallback | Zero third-party Go deps (stdlib only) and compact binary size. `8x13.bdf` (3,703 glyphs) and `6x12.bdf` (4,531 glyphs) cover ASCII, Latin, Greek, Cyrillic, box-drawing, and math; CJK-heavy transcripts exceeding the 5% unrenderable ceiling cleanly fall back to PiG's LLM summarization (`soft`). |
| Externalized `blob:sha256:` session blob store | PiG has no session blob store; frames persist directly inside `CompactionEntry.Details["snapcompact"]` (capped by `FrameDataBytesBudget`). Unresolved `blob:sha256:` references degrade cleanly to omp's unavailable-frame marker. |
