package hashline

import sdk "github.com/MichaelKinsy/PiG/extensions/sdk"

// AnchorsEnabled reports whether a session's file-like output (read, grep,
// ast_grep, ast_edit) carries `[path#TAG]` headers and `LINE:TEXT` rows. Only
// the hashline edit mode consumes them. The files package installs it; nil
// means anchors are always shown.
// upstream: packages/coding-agent/src/utils/file-display-mode.ts (resolveFileDisplayMode)
var AnchorsEnabled func(ctx sdk.Context) bool

// UsesAnchors reports whether ctx's session shows hashline anchors.
func UsesAnchors(ctx sdk.Context) bool {
	return AnchorsEnabled == nil || AnchorsEnabled(ctx)
}
