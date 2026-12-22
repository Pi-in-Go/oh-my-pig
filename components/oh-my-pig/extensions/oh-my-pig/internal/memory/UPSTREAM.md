# Upstream Reference: `internal/memory`

Port of omp's memory backends (`local`, `mnemopi`, `hindsight`), memory tools (`retain`, `recall`, `reflect`, `memory_edit`, `learn`), and `memory://` internal URL handler (`https://github.com/can1357/oh-my-pi`, MIT, release tag `v19.1.1`, commit `31ffee513f`).

## Upstream files followed (`v19.1.1`)

- `packages/coding-agent/src/memory-backend/settings.ts:12-40` + `global-scope.ts:23-32` → `settings.go` (`BackendFor`, `RetainRecallReflectActive`, `MemoryEditActive`, `LearnActive`, `IsGlobalMemoryScopeAvailable`).
- `packages/coding-agent/src/memory-backend/redact.ts:1-149` + `memories/index.ts:1469-1492` → `redact.go` (`RedactMemorySecrets`, `NeutralizeInjection`, `NormalizeLearnedText`).
- `packages/coding-agent/src/memories/index.ts:1444-1588` + `memory-backend/local-backend.ts:19-47` → `local.go` (`SaveLearnedLesson` → `<agentDir>/memories/<encodedCwd>/learned.md`, newest-first bullet list, deduplication, 100-entry cap, per-path mutex + atomic temp-file rename, injection neutralization + secret redaction on write and read, `buildLocalInstructions`).
- `packages/coding-agent/src/mnemopi/{settings,config,state}.ts` → `mnemopi.go` (`LoadMnemopiConfig`, per-bank atomic JSON store under `<dbDir>/banks/<bank>.json`, `working`/`episodic`/`fact` stores, `MnemopiRemember`, `MnemopiRecall`, `MnemopiGetScopedMemory`, `MnemopiEditScopedMemory`, `FormatMnemopiRecallWithIDs`, `FormatMnemopiReflectContext`, optional OpenAI-compatible HTTP embeddings via `mnemopi.embeddingApiUrl`).
- `packages/coding-agent/src/hindsight/{settings,config,bank,client,content,outbox,state}.ts` → `hindsight.go` (`LoadHindsightConfig`, `ComputeHindsightBankScope`, pure `net/http` `HindsightClient`, `FormatHindsightMemories`, durable JSONL outbox under `<agentDir>/memories/hindsight/` with tag-grouped batch flush).
- `packages/coding-agent/src/tools/memory-{retain,recall,reflect,edit}.ts` + `tools/learn.ts` → `tools.go` (`Register`, `ExecuteRetain`, `ExecuteRecall`, `ExecuteReflect`, `ExecuteMemoryEdit`, `ExecuteLearn`, `BuildMemoryPromptInstructions`, `DefaultActive: false` + `toolcmd.RegisterAutoActivate` + `intent.Tool` + `intent.RegisterSync`).
- `packages/coding-agent/src/internal-urls/memory-protocol.ts:1-491` → `protocol.go` (`MemoryHandler` for `memory://root[/<subpath>]` under `local` and `memory://<id>` under `mnemopi`; `PromptDoc` returns `""` unless `host.MemoryBackend == "local"`).
- `packages/coding-agent/src/prompts/tools/{retain,recall,reflect,memory-edit,learn}.md`, `prompts/internal-urls/memory.md`, `prompts/system/{mnemopi,hindsight}-instructions.md`, `prompts/memories/read-path.md` → `prompts/*.md` (embedded verbatim).
- `packages/coding-agent/src/slash-commands/builtin-lifecycle.ts:523-610`, `modes/controllers/command-controller.ts:1024-1356`, `hindsight/client.ts:484-579`, `hindsight/mental-models.ts:89-132`, `hindsight/seeds.json` → `command.go` (`/memory` slash command: `view`, `stats`, `diagnose`, `clear`, `reset`, `enqueue`, `rebuild`, `sync`, `queue`, `mm <list|show|refresh|history|seed|reload|delete>`).

## Stdlib-Only Adaptations (Zero Third-Party Deps / Zero cgo)

| Area | Upstream implementation | Port adaptation |
|---|---|---|
| Mnemopi persistence & search | `bun:sqlite` FTS5 + local ONNX/fastembed embeddings | Pure-Go per-bank atomic JSON store (`<dbDir>/banks/<bank>.json`) with per-bank mutex, deterministic BM25 + token-overlap + recency + importance scoring, plus optional `net/http` embedding calls when `mnemopi.embeddingApiUrl` is configured (graceful fallback to lexical scoring). |
| Hindsight outbox | One JSON file per event under `<agentDir>/hindsight-outbox/<dest>/` with POSIX flock | Atomic JSONL outbox under `<agentDir>/memories/hindsight/outbox-<destKey>.jsonl` with per-path mutex, secret/token redaction, deterministic deduplicating IDs, and tag-grouped batch flush via `net/http`. |
| Local rollout consolidation | Background LLM stage-1/phase-2 SQLite pipeline (`memories/storage.ts`) | Not ported; `local` backend provides `learned.md` lesson capture/reading, `memory_summary.md` prompt rendering, and `memory://root[/<subpath>]` resolution without SQLite or background LLM calls. |

## Settings

| Key | Default | Honoured | Notes |
|---|---|---|---|
| `memory.backend` | `"off"` | Yes | `"off" \| "local" \| "mnemopi" \| "hindsight"`; default `"off"` keeps all 5 tools inactive and `memory://` prompt doc empty. |
| `mnemopi.{dbPath,bank,bankId,scoping,recallLimit,noEmbeddings,embeddingModel,embeddingApiUrl,embeddingApiKey,embeddingQueryPrefix,injectionTokenLimit}` | upstream defaults | Yes | `mnemopi.scoping` defaults to `"per-project"`. |
| `hindsight.{apiUrl,apiToken,apiKey,bankId,bankIdPrefix,scoping,globalScope,bankMission,retainMission,retainContext,recallBudget,recallMaxTokens,recallTypes,requestTimeoutMs,recallTimeoutMs,reflectTimeoutMs,retainTimeoutMs}` | upstream defaults | Yes | `hindsight.apiUrl` must be non-empty for Hindsight tool activation. |
| `hindsight.mentalModelsEnabled` | `true` | Yes | Required alongside `memory.backend=hindsight` for `/memory mm ...` subcommands. |
| `autolearn.enabled` | `false` | Yes | Required alongside a live memory backend to activate `learn`. |

## Re-checked at v19.8.8

Only the items below follow tag `v19.8.8`; the rest of this package is as it was at `v19.1.1`.

- `tools/learn.ts` `requestedSkill`: a `skill` object whose `name`, `description` and `body` are all blank is a lesson-only call (`RequestedSkill`, used by `ExecuteLearn`). The approval tier for the same case is decided in `internal/approval`.
- `prompts/tools/{recall,memory-edit}.md`: byte-identical to v19.8.8 (the preview note no longer names `truncated` and `full_length`, which the model never saw).
- `prompts/tools/{learn,retain}.md`, `prompts/memories/read-path.md`: same text as v19.8.8 in the `{{#if}}` spelling the port's renderer reads.
- `prompts/tools/reflect.md`, `prompts/system/hindsight-instructions.md`: byte-identical to v19.8.8.

Changed on purpose:

- `prompts/system/mnemopi-instructions.md` ends with omp's `autoRetain` off line ("Turns are not retained automatically..."). omp picks that line or "Automatic retention of completed turns is enabled for this session." from `mnemopi.autoRetain`; the port never retains a turn on its own, so it always sends the off line.

Not applicable or not ported from the v19.6.0 to v19.8.8 range:

| Change | Why |
|---|---|
| Local extraction re-stats session files before claiming stage 1 jobs (`memories/index.ts` `restatThreads`, `storage.ts` `listRecentThreads`) | The local consolidation pipeline is SQLite-backed and not ported. |
| Memory backend start awaited before the first prompt (`session/session-memory.ts`) | The port's Mnemopi store is opened on each call; there is no asynchronous start to race. |
| `mnemopi.autoRetain`, `mnemopi.autoRecall` turn hooks | Not ported; see the prompt note above. |
