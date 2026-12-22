# Changelog

All notable changes to `oh-my-pig` are documented in this file.

## [Unreleased]

### Changed
- The extension follows omp `v19.8.8` (was `v19.6.0`). `edit.mode` defaults to `sloppy`; the bash and tool interceptor defaults are the `v19.8.8` ones; the settings schema is the `v19.8.8` schema (719 settings).
- The model is shown the `edit` and `read` descriptions of the session's own edit mode.
- Approval prompts for `read`, `grep`, `glob`, `ast_grep`, `find` and `web_search` name the path, pattern or query; a tool without rows of its own shows its arguments.
- `glob` clamps a `limit` over 200 instead of refusing it.
- A print or JSON run's prompt leaves out the lines meant for a rendered reply.

### Removed
- The `out://` reply channel and the settings omp retired: `async.enabled`, `bash.autoBackground.*`, `bash.reapBackground`, `display.showTokenUsage`, `display.showTurnTime`, `encourageEdits`, `eval.autoBackground.*`, `out.enabled`, `provider.appendOnlyContext`. A config that still sets one loads as before.

### Fixed
- A forced or recursive `rm` of the root, a system folder or a home root is treated as critical however the command is quoted and wherever it stands in the command.
- `glob` approval follows the `pattern` argument, so a grant for one folder no longer covers a pattern that searches another.
- An `edit` prompt names every file the payload touches in the session's edit mode.
- A background job's tool command that needs approval is refused instead of prompting after its call has returned.
- `ssh.multiplexing: false` is honoured; `browser-relay install` honours `browser.relayBrowser`.
- Validation errors list the tool's parameters when an argument name is missing or unknown.

## [0.1.0]

### Added
- Initial `oh-my-pig` Piglet derived from `pig-tern`, shipping omp's tools (`read`, `write`, `edit`, `bash`, `grep`, `glob`, `find`), system prompt, and slash commands as a fused Go extension.
- Native omp plugin, MCP server, and skills drop-in bridge with `PIG_DISABLE_HARNESS_DISCOVERY` opt-out, `settings.json` `harnessDiscovery` configuration, and `/dropin [status|on|off]` command.
- Omp-style inline band composer with unboxed `╰─` prompt gutter, italic startup tip, and `(sub)` badge.
- Framed startup notices (`startupNoticeStyle: framed`), modern autocomplete popup (`autocompleteStyle: modern`, `autocompleteMaxVisible: 10`), and clean-screen startup (`clearOnStart: true`).

### Changed
- Set Piglet default settings (`tuiMode: regular`, `quietStartup: header`) for inline composer placement and a clean startup header.

### Fixed
- Placed the band-editor cursor directly after the `╰─` gutter and shaded the π logo with omp's magenta-to-purple-to-cyan diagonal gradient.
- Rendered the `Tip:` label in `titaniumGold` (`customMessageLabel`) to match omp's welcome banner.
- Recorded ported provenance and used `sdk.AgentDir()` in the advisor extension.
