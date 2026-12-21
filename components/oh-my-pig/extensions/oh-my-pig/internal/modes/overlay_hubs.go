package modes

import (
	"fmt"
	"sort"
	"strings"

	sdk "github.com/MichaelKinsy/PiG/extensions/sdk"
	"github.com/MichaelKinsy/PiG/extensions/sdk/tui"
	"github.com/Pi-in-Go/oh-my-pig/components/oh-my-pig/extensions/oh-my-pig/internal/ansi"
)

// Fullscreen hub & dashboard overlay ports matching omp 19.4.7:
//   - /model      (ui/overlays/pickers/model-hub.tsx + styles/pickers/model-hub.ts)
//   - /settings   (ui/overlays/settings/settings.tsx + packages/tui/src/term/painters/prefs.ts)
//   - /extensions (ui/overlays/panels/extensions-dashboard.tsx + styles/panels/extensions.ts)
//   - /git        (ui/apps/git/ + diff split viewer)

// ── /model (Models Hub overlay) ──────────────────────────────────────────────

type modelHubEntry struct {
	provider   string
	id         string
	name       string
	reasoning  bool
	contextWin int
	inCost     float64
	outCost    float64
}

type modelSidebarItem struct {
	id         string
	kind       string // "roles" | "all" | "separator" | "provider"
	label      string
	annotation string
	locked     bool
}

type modelHubOverlay struct {
	theme       sdk.UITheme
	models      []modelHubEntry
	sidebar     []modelSidebarItem
	activeSide  int
	focusSide   bool
	kindIdx     int
	query       string
	selected    int
	maxRows     int
	heightFn    func() int
	currentID   string
	currentProv string
}

var modelKindTabs = []string{"all", "chat", "tiny", "image", "tts", "stt", "search", "judge", "embedding", "rerank"}

func newModelHubOverlay(theme sdk.UITheme, rawModels []map[string]any, allModels []map[string]any, curProv, curID string) *modelHubOverlay {
	models := make([]modelHubEntry, 0, len(rawModels))
	provCounts := map[string]int{}
	for _, m := range rawModels {
		id, _ := m["id"].(string)
		prov, _ := m["provider"].(string)
		name, _ := m["name"].(string)
		if id == "" {
			continue
		}
		reasoning, _ := m["reasoning"].(bool)
		cw := 0
		if v, ok := m["contextWindow"].(float64); ok {
			cw = int(v)
		}
		inC, outC := 0.0, 0.0
		if costMap, ok := m["cost"].(map[string]any); ok {
			inC, _ = costMap["input"].(float64)
			outC, _ = costMap["output"].(float64)
		}
		models = append(models, modelHubEntry{
			provider:   prov,
			id:         id,
			name:       name,
			reasoning:  reasoning,
			contextWin: cw,
			inCost:     inC,
			outCost:    outC,
		})
		if prov != "" {
			provCounts[prov]++
		}
	}
	provs := make([]string, 0, len(provCounts))
	for p := range provCounts {
		provs = append(provs, p)
	}
	sort.Strings(provs)

	lockedSet := map[string]bool{}
	for _, m := range allModels {
		prov, _ := m["provider"].(string)
		if prov != "" && provCounts[prov] == 0 {
			lockedSet[prov] = true
		}
	}
	lockedProvs := make([]string, 0, len(lockedSet))
	for p := range lockedSet {
		lockedProvs = append(lockedProvs, p)
	}
	sort.Strings(lockedProvs)

	sidebar := []modelSidebarItem{
		{id: "roles", kind: "roles", label: "Roles", annotation: "1/16"},
		{id: "all", kind: "all", label: "All models", annotation: fmt.Sprintf("%d", len(models))},
		{id: "sep1", kind: "separator"},
	}
	for _, p := range provs {
		sidebar = append(sidebar, modelSidebarItem{
			id:         "prov:" + p,
			kind:       "provider",
			label:      p,
			annotation: fmt.Sprintf("%d", provCounts[p]),
		})
	}
	if len(lockedProvs) > 0 {
		sidebar = append(sidebar, modelSidebarItem{id: "sep2", kind: "separator"})
		for _, p := range lockedProvs {
			sidebar = append(sidebar, modelSidebarItem{
				id:     "prov:" + p,
				kind:   "provider",
				label:  p,
				locked: true,
			})
		}
	}
	return &modelHubOverlay{
		theme:       theme,
		models:      models,
		sidebar:     sidebar,
		activeSide:  1, // All models
		focusSide:   true,
		maxRows:     overlayDefaultMaxRows,
		currentProv: curProv,
		currentID:   curID,
	}
}

func (o *modelHubOverlay) visibleModels() []modelHubEntry {
	side := o.sidebar[o.activeSide]
	q := strings.ToLower(strings.TrimSpace(o.query))
	var out []modelHubEntry
	for _, m := range o.models {
		if side.kind == "provider" && m.provider != side.label {
			continue
		}
		if q != "" {
			hay := strings.ToLower(m.provider + "/" + m.id + " " + m.name)
			if !strings.Contains(hay, q) {
				continue
			}
		}
		out = append(out, m)
	}
	return out
}

func formatModelCost(inC, outC float64) string {
	if inC == 0 && outC == 0 {
		return "free"
	}
	return fmt.Sprintf("$%.4g/%.4g", inC, outC)
}

func (o *modelHubOverlay) Render(width int) []string {
	if width < 20 {
		return []string{"Models"}
	}
	sideW := 26
	if width < 70 {
		sideW = 18
	}
	bodyW := max(10, width-sideW-7)
	bodyH := max(1, resolveOverlayRows(o.heightFn, o.maxRows)-4)

	// Build sidebar rows.
	sideRows := make([]string, 0, bodyH)
	for i, s := range o.sidebar {
		if len(sideRows) >= bodyH {
			break
		}
		if s.kind == "separator" {
			sideRows = append(sideRows, ansi.Fg(o.theme, "border", strings.Repeat("─", sideW)))
			continue
		}
		active := i == o.activeSide
		cur := " "
		if active {
			cur = ansi.Fg(o.theme, "accent", "❯")
		}
		icon := "●"
		iconCol := "success"
		switch s.kind {
		case "roles":
			icon = "✦"
			iconCol = "accent"
		case "all":
			icon = "⬢"
			iconCol = "accent"
		}
		if s.locked {
			icon = "○"
			iconCol = "dim"
		}
		lbl := s.label
		if active {
			lbl = ansi.Bold(o.theme, ansi.Fg(o.theme, "accent", lbl))
		}
		left := cur + " " + ansi.Fg(o.theme, iconCol, icon) + " " + lbl
		ann := ansi.Fg(o.theme, "dim", s.annotation)
		pad := strings.Repeat(" ", max(1, sideW-tui.VisibleWidth(left)-tui.VisibleWidth(ann)))
		sideRows = append(sideRows, truncateVisibleEllipsis(left+pad+ann, sideW))
	}
	for len(sideRows) < bodyH {
		sideRows = append(sideRows, "")
	}

	// Build body rows.
	bodyRows := make([]string, 0, bodyH)
	side := o.sidebar[o.activeSide]
	if side.kind == "roles" {
		bodyRows = append(bodyRows, " "+ansi.Bold(o.theme, "Model Roles"))
		bodyRows = append(bodyRows, "")
		cur := o.currentProv + "/" + o.currentID
		if cur == "/" {
			cur = "(unset)"
		}
		bodyRows = append(bodyRows, " ❯ default   "+ansi.Fg(o.theme, "accent", cur))
		bodyRows = append(bodyRows, "   smol      "+ansi.Fg(o.theme, "dim", "(inherit)"))
		bodyRows = append(bodyRows, "   slow      "+ansi.Fg(o.theme, "dim", "(inherit)"))
	} else {
		header := "All available models"
		if side.kind == "provider" {
			header = side.label
		}
		bodyRows = append(bodyRows, " "+ansi.Fg(o.theme, "muted", header))
		kindBar := " Kind: ◀ " + ansi.Bold(o.theme, modelKindTabs[o.kindIdx]) + " ▶  " + ansi.Fg(o.theme, "dim", strings.Join(modelKindTabs[1:], " ┆ "))
		bodyRows = append(bodyRows, truncateVisibleEllipsis(kindBar, bodyW))
		bodyRows = append(bodyRows, " 🔍 > "+o.query)
		bodyRows = append(bodyRows, "")

		vis := o.visibleModels()
		if o.selected >= len(vis) {
			o.selected = max(0, len(vis)-1)
		}
		listH := max(1, bodyH-len(bodyRows))
		if len(vis) == 0 {
			bodyRows = append(bodyRows, ansi.Fg(o.theme, "muted", "  No matching models"))
		} else {
			start, end := overlayScrollWindow(len(vis), o.selected, listH, -1)
			overflow := len(vis) > listH
			rowW := bodyW
			var bar []string
			if overflow {
				rowW = bodyW - 1
				bar = overlayScrollbar(o.theme, len(vis), start, listH, end-start, "dim")
			}
			for i := start; i < end; i++ {
				m := vis[i]
				ptr := "  "
				if i == o.selected && !o.focusSide {
					ptr = ansi.Fg(o.theme, "accent", "❯ ")
				}
				qual := m.provider + "/" + m.id
				if m.provider == "" {
					qual = m.id
				}
				cw := ""
				if m.contextWin > 0 {
					cw = fmt.Sprintf("%4s ◫", strings.ToLower(formatCompactTokens(m.contextWin)))
				}
				cost := fmt.Sprintf("%9s", formatModelCost(m.inCost, m.outCost))
				right := ansi.Fg(o.theme, "dim", cw+"  "+cost)
				avail := max(10, rowW-tui.VisibleWidth(ptr)-tui.VisibleWidth(right)-1)
				name := truncateVisibleEllipsis(qual, avail)
				if i == o.selected && !o.focusSide {
					name = ansi.Fg(o.theme, "accent", name)
				}
				pad := strings.Repeat(" ", max(1, rowW-tui.VisibleWidth(ptr)-tui.VisibleWidth(name)-tui.VisibleWidth(right)))
				line := ptr + name + pad + right
				if overflow {
					fit := truncateVisiblePlain(line, rowW)
					p2 := strings.Repeat(" ", max(0, rowW-tui.VisibleWidth(fit)))
					line = fit + p2 + bar[i-start]
				}
				bodyRows = append(bodyRows, line)
			}
		}
	}
	for len(bodyRows) < bodyH {
		bodyRows = append(bodyRows, "")
	}

	leftPaneW := sideW + 2
	rightPaneW := bodyW + 2
	out := make([]string, 0, bodyH+4)
	out = append(out, overlayBoxTopSplit(o.theme, leftPaneW, rightPaneW, "Models"))
	for i := range bodyH {
		out = append(out, overlayBoxRowSplit(o.theme, leftPaneW, rightPaneW, sideRows[i], bodyRows[i]))
	}
	out = append(out, overlayBoxRule(o.theme, width))
	out = append(out, overlayBoxRow(o.theme, width, ansi.Fg(o.theme, "dim", "↑/↓ navigate · ←/→ pane · Tab kind · ⏎ select · ⎋ close")))
	out = append(out, tui.CursorMarker+overlayBoxBottom(o.theme, width))
	return out
}

func (o *modelHubOverlay) moveSidebar(delta int) {
	n := len(o.sidebar)
	if n == 0 {
		return
	}
	idx := o.activeSide
	for range n {
		idx += delta
		if idx < 0 {
			idx = 0
			break
		}
		if idx >= n {
			idx = n - 1
			break
		}
		if o.sidebar[idx].kind != "separator" {
			o.activeSide = idx
			o.selected = 0
			return
		}
	}
}

func (o *modelHubOverlay) HandleInput(data string) (sdk.RemoteComponentResult, error) {
	vis := o.visibleModels()
	switch data {
	case "\x1b", "\x03":
		return sdk.RemoteComponentResult{Done: true}, nil
	case "\x1b[C": // Right -> focus model list
		o.focusSide = false
	case "\x1b[D": // Left -> focus sidebar
		o.focusSide = true
	case "\t":
		o.kindIdx = (o.kindIdx + 1) % len(modelKindTabs)
		o.selected = 0
	case "\x1b[B": // Down
		if o.focusSide {
			o.moveSidebar(1)
		} else if len(vis) > 0 {
			o.selected = min(len(vis)-1, o.selected+1)
		}
	case "\x1b[A": // Up
		if o.focusSide {
			o.moveSidebar(-1)
		} else if len(vis) > 0 {
			o.selected = max(0, o.selected-1)
		}
	case "\x1b[6~": // PgDn
		if o.focusSide {
			o.moveSidebar(5)
		} else if len(vis) > 0 {
			o.selected = min(len(vis)-1, o.selected+10)
		}
	case "\x1b[5~": // PgUp
		if o.focusSide {
			o.moveSidebar(-5)
		} else if len(vis) > 0 {
			o.selected = max(0, o.selected-10)
		}
	case "\x1b[H", "\x1b[1~":
		if o.focusSide {
			o.activeSide = 0
		} else {
			o.selected = 0
		}
	case "\x1b[F", "\x1b[4~":
		if o.focusSide {
			o.activeSide = len(o.sidebar) - 1
		} else if len(vis) > 0 {
			o.selected = len(vis) - 1
		}
	case "\r", "\n":
		if o.focusSide {
			o.focusSide = false
		} else if len(vis) > 0 && o.selected < len(vis) {
			m := vis[o.selected]
			return sdk.RemoteComponentResult{Done: true, Value: m.provider + "/" + m.id}, nil
		}
	default:
		if next, ok := handleTextEditKey(o.query, data); ok {
			o.query = next
			o.focusSide = false
			o.selected = 0
		}
	}
	return sdk.RemoteComponentResult{}, nil
}

func (m *manager) handleModelCommand(ctx sdk.Context, args string) error {
	trimmed := strings.TrimSpace(args)
	if trimmed != "" {
		return m.handleSwitchCommand(ctx, trimmed)
	}
	avail, _ := ctx.ModelRegistry().GetAvailable()
	allModels, _ := ctx.ModelRegistry().GetAll()
	curProv, curID := "", ""
	if mi, err := ctx.GetModelInfo(); err == nil && mi != nil {
		curProv, curID = mi.Provider, mi.ID
	}
	if !ctx.HasUI() {
		notifyInfo(ctx, fmt.Sprintf("Current model: %s/%s (%d available)", curProv, curID, len(avail)))
		return nil
	}
	ov := newModelHubOverlay(ctx.UITheme(), avail, allModels, curProv, curID)
	ov.heightFn = overlayHeight(ctx)
	val, err := showFullscreenOverlay(ctx, "Models", ov)
	if err != nil {
		return err
	}
	if chosen, ok := val.(string); ok && chosen != "" {
		if SetSetting != nil {
			_ = SetSetting(ctx, "modelRoles.default", chosen, true)
		}
		return m.handleSwitchCommand(ctx, chosen)
	}
	return nil
}

// ── /extensions (Extension Control Center overlay) ───────────────────────────

type extDashItem struct {
	name        string
	source      string
	description string
	active      bool
}

type extensionsOverlay struct {
	theme     sdk.UITheme
	items     []extDashItem
	query     string
	selected  int
	maxRows   int
	heightFn  func() int
	onToggle  func(item extDashItem) (active bool, err error)
	statusMsg string
}

func newExtensionsOverlay(theme sdk.UITheme, cmds []sdk.CommandInfo, tools []sdk.ToolInfo, activeTools []string, onToggle func(extDashItem) (bool, error)) *extensionsOverlay {
	activeSet := map[string]bool{}
	for _, name := range activeTools {
		activeSet[name] = true
	}
	items := make([]extDashItem, 0, len(cmds)+len(tools))
	for _, c := range cmds {
		if c.Source == "skill" {
			items = append(items, extDashItem{
				name:        strings.TrimPrefix(c.Name, "skill:"),
				source:      "Skills",
				description: c.Description,
				active:      true,
			})
		}
	}
	sort.Slice(items, func(i, j int) bool { return items[i].name < items[j].name })
	toolItems := make([]extDashItem, 0, len(tools))
	for _, t := range tools {
		isActive := len(activeSet) == 0 || activeSet[t.Name]
		toolItems = append(toolItems, extDashItem{
			name:        t.Name,
			source:      "Tools",
			description: t.Description,
			active:      isActive,
		})
	}
	sort.Slice(toolItems, func(i, j int) bool { return toolItems[i].name < toolItems[j].name })
	items = append(items, toolItems...)
	return &extensionsOverlay{
		theme:    theme,
		items:    items,
		maxRows:  overlayDefaultMaxRows,
		onToggle: onToggle,
	}
}

func (o *extensionsOverlay) filtered() []extDashItem {
	q := strings.ToLower(strings.TrimSpace(o.query))
	if q == "" {
		return o.items
	}
	var out []extDashItem
	for _, it := range o.items {
		if strings.Contains(strings.ToLower(it.name+" "+it.description), q) {
			out = append(out, it)
		}
	}
	return out
}

func (o *extensionsOverlay) Render(width int) []string {
	if width < 20 {
		return []string{"Extension Control Center"}
	}
	inner := width - 4
	leftW := inner / 2
	rightW := inner - leftW - 3
	bodyH := max(1, resolveOverlayRows(o.heightFn, o.maxRows)-6)
	tabLine := ansi.Bold(o.theme, ansi.Fg(o.theme, "accent", fmt.Sprintf(" ALL (%d) ", len(o.items)))) +
		"   " + ansi.Fg(o.theme, "muted", "Agent Dirs (.agent/.agents)   Builtin Defaults   OMP Extension Packages")

	vis := o.filtered()
	if o.selected >= len(vis) {
		o.selected = max(0, len(vis)-1)
	}

	leftRows := []string{
		"Search: " + o.query,
		"",
	}
	listH := max(1, bodyH-2)
	start, end := overlayScrollWindow(len(vis), o.selected, listH, -1)
	overflow := len(vis) > listH
	var bar []string
	rowW := leftW
	if overflow {
		rowW = leftW - 1
		bar = overlayScrollbar(o.theme, len(vis), start, listH, end-start, "dim")
	}
	for i := start; i < end; i++ {
		it := vis[i]
		ptr := "   "
		if i == o.selected {
			ptr = ansi.Fg(o.theme, "accent", " ❯ ")
		}
		dot := ansi.Fg(o.theme, "success", "●")
		if !it.active {
			dot = ansi.Fg(o.theme, "dim", "○")
		}
		lbl := it.name
		if i == o.selected {
			lbl = ansi.Fg(o.theme, "accent", lbl)
		} else if !it.active {
			lbl = ansi.Fg(o.theme, "dim", lbl)
		}
		line := ptr + dot + " " + lbl
		if overflow {
			fit := truncateVisibleEllipsis(line, rowW)
			pad := strings.Repeat(" ", max(0, rowW-tui.VisibleWidth(fit)))
			line = fit + pad + bar[i-start]
		}
		leftRows = append(leftRows, line)
	}
	for len(leftRows) < bodyH {
		leftRows = append(leftRows, "")
	}

	// Inspector on right pane.
	var rightRows []string
	if len(vis) > 0 && o.selected < len(vis) {
		sel := vis[o.selected]
		rightRows = append(rightRows, ansi.Bold(o.theme, sel.name))
		rightRows = append(rightRows, "")
		if sel.active {
			rightRows = append(rightRows, ansi.Fg(o.theme, "success", "● Active"))
		} else {
			rightRows = append(rightRows, ansi.Fg(o.theme, "dim", "○ Disabled"))
		}
		rightRows = append(rightRows, "")
		if sel.description != "" {
			for _, w := range wrapPlainLine(sel.description, max(10, rightW)) {
				rightRows = append(rightRows, w)
			}
		}
		rightRows = append(rightRows, "")
		rightRows = append(rightRows, ansi.Fg(o.theme, "dim", "Origin: "+sel.source))
	} else {
		rightRows = append(rightRows, ansi.Fg(o.theme, "muted", "No extensions match."))
	}
	for len(rightRows) < bodyH {
		rightRows = append(rightRows, "")
	}

	leftPaneW := leftW + 2
	rightPaneW := rightW + 2
	out := make([]string, 0, bodyH+6)
	out = append(out, overlayBoxTop(o.theme, width, "Extension Control Center"))
	out = append(out, overlayBoxRow(o.theme, width, tabLine))
	out = append(out, overlayBoxRule(o.theme, width))
	for i := range bodyH {
		out = append(out, overlayBoxRowSplit(o.theme, leftPaneW, rightPaneW, leftRows[i], rightRows[i]))
	}
	out = append(out, overlayBoxRule(o.theme, width))
	hint := "↑/↓ select · type to search · ⎋ close"
	if o.onToggle != nil {
		hint = "↑/↓ select · Space toggle tool · type to search · ⎋ close"
	}
	if o.statusMsg != "" {
		hint = o.statusMsg
	}
	out = append(out, overlayBoxRow(o.theme, width, ansi.Fg(o.theme, "dim", hint)))
	out = append(out, tui.CursorMarker+overlayBoxBottom(o.theme, width))
	return out
}

func (o *extensionsOverlay) HandleInput(data string) (sdk.RemoteComponentResult, error) {
	vis := o.filtered()
	switch data {
	case "\x1b", "\x03":
		return sdk.RemoteComponentResult{Done: true}, nil
	case "\x1b[B":
		if len(vis) > 0 {
			o.selected = min(len(vis)-1, o.selected+1)
		}
	case "\x1b[A":
		if len(vis) > 0 {
			o.selected = max(0, o.selected-1)
		}
	case "\x1b[6~":
		if len(vis) > 0 {
			o.selected = min(len(vis)-1, o.selected+10)
		}
	case "\x1b[5~":
		if len(vis) > 0 {
			o.selected = max(0, o.selected-10)
		}
	case "\x1b[H", "\x1b[1~":
		o.selected = 0
	case "\x1b[F", "\x1b[4~":
		if len(vis) > 0 {
			o.selected = len(vis) - 1
		}
	case " ":
		if o.onToggle != nil && len(vis) > 0 && o.selected < len(vis) {
			sel := vis[o.selected]
			if sel.source == "Tools" {
				nextActive, err := o.onToggle(sel)
				if err != nil {
					o.statusMsg = err.Error()
				} else {
					for idx := range o.items {
						if o.items[idx].name == sel.name && o.items[idx].source == sel.source {
							o.items[idx].active = nextActive
							break
						}
					}
					if nextActive {
						o.statusMsg = "Enabled " + sel.name
					} else {
						o.statusMsg = "Disabled " + sel.name
					}
				}
			}
		}
	default:
		if next, ok := handleTextEditKey(o.query, data); ok {
			o.query = next
			o.selected = 0
		}
	}
	return sdk.RemoteComponentResult{}, nil
}

// ── /git (Git split diff overlay) ────────────────────────────────────────────

type gitFileEntry struct {
	status string
	staged bool
	path   string
	diff   []string
}

type gitOverlay struct {
	theme         sdk.UITheme
	rev           string
	subject       string
	files         []gitFileEntry
	selected      int
	offset        int
	maxRows       int
	heightFn      func() int
	onToggleStage func(f gitFileEntry) ([]gitFileEntry, string)
	statusMsg     string
}

func newGitOverlay(theme sdk.UITheme, rev, subject string, files []gitFileEntry, onToggleStage func(gitFileEntry) ([]gitFileEntry, string)) *gitOverlay {
	return &gitOverlay{
		theme:         theme,
		rev:           rev,
		subject:       subject,
		files:         files,
		maxRows:       overlayDefaultMaxRows,
		onToggleStage: onToggleStage,
	}
}

func (o *gitOverlay) Render(width int) []string {
	if width < 20 {
		return []string{"Git"}
	}
	bodyH := max(1, resolveOverlayRows(o.heightFn, o.maxRows)-3)
	sideW := min(38, width/3)
	diffW := max(10, width-sideW-3)

	topFile := "Git"
	if len(o.files) > 0 && o.selected < len(o.files) {
		topFile = o.files[o.selected].path
	}
	hintText := "↑/↓ move · PgUp/PgDn scroll · q quit"
	if o.onToggleStage != nil {
		hintText = "↑/↓ move · s stage/unstage · PgUp/PgDn scroll · q quit"
	}
	if o.statusMsg != "" {
		hintText = o.statusMsg
	}
	topBar := " " + ansi.Bold(o.theme, topFile) + "   " + ansi.Fg(o.theme, "muted", hintText)
	subBar := "  " + ansi.Fg(o.theme, "accent", o.rev)

	var diffLines []string
	if len(o.files) > 0 && o.selected < len(o.files) {
		diffLines = o.files[o.selected].diff
	}
	if len(diffLines) == 0 {
		diffLines = []string{ansi.Fg(o.theme, "dim", "No diff content.")}
	}

	sideLines := []string{
		o.subject,
		"",
		ansi.Fg(o.theme, "border", strings.Repeat("─", sideW)),
		fmt.Sprintf("%d file(s) in %s", len(o.files), o.rev),
	}
	for i, f := range o.files {
		mark := " "
		if i == o.selected {
			mark = ansi.Fg(o.theme, "accent", "▎")
		}
		sideLines = append(sideLines, fmt.Sprintf("%s%s %s", mark, f.status, f.path))
	}

	out := make([]string, 0, bodyH+2)
	out = append(out, truncateVisiblePlain(topBar, width))
	out = append(out, truncateVisiblePlain(subBar, width))
	v := ansi.Fg(o.theme, "border", "│")
	for i := range bodyH {
		dl := ""
		if idx := o.offset + i; idx < len(diffLines) {
			dl = diffLines[idx]
		}
		sl := ""
		if i < len(sideLines) {
			sl = sideLines[i]
		}
		dFit := truncateVisiblePlain(dl, diffW)
		dPad := strings.Repeat(" ", max(0, diffW-tui.VisibleWidth(dFit)))
		sFit := truncateVisiblePlain(sl, sideW)
		out = append(out, dFit+dPad+v+" "+sFit)
	}
	if len(out) > 0 {
		out[len(out)-1] = tui.CursorMarker + out[len(out)-1]
	}
	return out
}

func (o *gitOverlay) HandleInput(data string) (sdk.RemoteComponentResult, error) {
	switch data {
	case "\x1b", "\x03", "q", "Q":
		return sdk.RemoteComponentResult{Done: true}, nil
	case "\x1b[B", "j":
		if len(o.files) > 1 {
			o.selected = min(len(o.files)-1, o.selected+1)
			o.offset = 0
		} else {
			o.offset++
		}
	case "\x1b[A", "k":
		if len(o.files) > 1 {
			o.selected = max(0, o.selected-1)
			o.offset = 0
		} else {
			o.offset = max(0, o.offset-1)
		}
	case "\x1b[6~":
		o.offset += 10
	case "\x1b[5~":
		o.offset = max(0, o.offset-10)
	case "\x1b[H", "\x1b[1~":
		o.offset = 0
		o.selected = 0
	case "\x1b[F", "\x1b[4~":
		if len(o.files) > 0 {
			o.selected = len(o.files) - 1
		}
	case "s":
		if o.onToggleStage != nil && len(o.files) > 0 && o.selected < len(o.files) {
			updated, msg := o.onToggleStage(o.files[o.selected])
			if updated != nil {
				o.files = updated
				if o.selected >= len(o.files) {
					o.selected = max(0, len(o.files)-1)
				}
			}
			o.statusMsg = msg
		}
	}
	return sdk.RemoteComponentResult{}, nil
}

func loadGitOverlayFiles(ctx sdk.Context) ([]gitFileEntry, bool) {
	var files []gitFileEntry
	if r, err := ctx.Exec("git", []string{"status", "--short"}); err == nil && r.ExitCode == 0 && strings.TrimSpace(r.Stdout) != "" {
		for _, line := range strings.Split(strings.TrimRight(r.Stdout, "\n"), "\n") {
			if len(line) < 4 {
				continue
			}
			x, y := line[0], line[1]
			staged := x != ' ' && x != '?'
			st := strings.TrimSpace(line[:2])
			if st == "" {
				st = "M"
			}
			p := strings.TrimSpace(line[3:])
			diffArgs := []string{"diff", "--", p}
			if staged && y == ' ' {
				diffArgs = []string{"diff", "--cached", "--", p}
			}
			var diffLines []string
			if dr, derr := ctx.Exec("git", diffArgs); derr == nil && dr.ExitCode == 0 && strings.TrimSpace(dr.Stdout) != "" {
				diffLines = strings.Split(strings.TrimRight(dr.Stdout, "\n"), "\n")
			}
			files = append(files, gitFileEntry{status: st, staged: staged, path: p, diff: diffLines})
		}
		return files, true
	}
	if r, err := ctx.Exec("git", []string{"show", "--name-status", "--pretty=format:", "HEAD"}); err == nil && r.ExitCode == 0 {
		for _, line := range strings.Split(strings.TrimSpace(r.Stdout), "\n") {
			fields := strings.Fields(line)
			if len(fields) < 2 {
				continue
			}
			st := fields[0]
			p := fields[1]
			var diffLines []string
			if dr, derr := ctx.Exec("git", []string{"show", "--pretty=format:", "HEAD", "--", p}); derr == nil && dr.ExitCode == 0 && strings.TrimSpace(dr.Stdout) != "" {
				diffLines = strings.Split(strings.TrimRight(dr.Stdout, "\n"), "\n")
			}
			files = append(files, gitFileEntry{status: st, path: p, diff: diffLines})
		}
	}
	return files, false
}

func (m *manager) showGitOverlay(ctx sdk.Context) error {
	rev := "HEAD"
	subject := "Working tree"
	if r, err := ctx.Exec("git", []string{"rev-parse", "--short=8", "HEAD"}); err == nil && r.ExitCode == 0 {
		if s := strings.TrimSpace(r.Stdout); s != "" {
			rev = s
		}
	}
	if r, err := ctx.Exec("git", []string{"log", "-1", "--pretty=%s"}); err == nil && r.ExitCode == 0 {
		if s := strings.TrimSpace(r.Stdout); s != "" {
			subject = s
		}
	}
	files, dirty := loadGitOverlayFiles(ctx)
	var toggle func(gitFileEntry) ([]gitFileEntry, string)
	if dirty {
		toggle = func(f gitFileEntry) ([]gitFileEntry, string) {
			var res *sdk.ExecResult
			var err error
			if f.staged {
				res, err = ctx.Exec("git", []string{"reset", "HEAD", "--", f.path})
			} else {
				res, err = ctx.Exec("git", []string{"add", "--", f.path})
			}
			if err != nil || res == nil || res.ExitCode != 0 {
				return nil, fmt.Sprintf("git stage toggle failed for %s", f.path)
			}
			next, _ := loadGitOverlayFiles(ctx)
			if f.staged {
				return next, "Unstaged " + f.path
			}
			return next, "Staged " + f.path
		}
	}
	ov := newGitOverlay(ctx.UITheme(), rev, subject, files, toggle)
	ov.heightFn = overlayHeight(ctx)
	_, err := showFullscreenOverlay(ctx, "Git", ov)
	return err
}
