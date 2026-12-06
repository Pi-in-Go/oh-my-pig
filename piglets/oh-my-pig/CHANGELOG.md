# Changelog

All notable changes to `oh-my-pig` are documented in this file.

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
