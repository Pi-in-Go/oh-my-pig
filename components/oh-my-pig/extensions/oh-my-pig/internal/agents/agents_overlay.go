package agents

import (
	"fmt"
	"sort"
	"strings"
	"unicode/utf8"

	sdk "github.com/MichaelKinsy/PiG/extensions/sdk"
	"github.com/MichaelKinsy/PiG/extensions/sdk/tui"
)

func agFg(theme sdk.UITheme, token, text string) string {
	return theme.Fg(token, text)
}

func agBold(theme sdk.UITheme, text string) string {
	return theme.Bold(text)
}

// agentsHubOverlay implements omp 19.4.7's `/agents` fullscreen hub
// (ui/overlays/pickers/agents-hub.tsx + ui/styles/pickers/agents-hub.ts).
type agentsHubEntry struct {
	name        string
	source      string // "user" | "project" | "bundled"
	model       string
	description string
}

type agentsHubSidebar struct {
	id         string
	kind       string // "all" | "source" | "separator" | "new"
	label      string
	annotation string
}

type agentsHubOverlay struct {
	theme      sdk.UITheme
	entries    []agentsHubEntry
	sidebar    []agentsHubSidebar
	activeSide int
	focusSide  bool
	query      string
	selected   int
	maxRows    int
}

func newAgentsHubOverlay(theme sdk.UITheme, defs []AgentDefinition) *agentsHubOverlay {
	entries := make([]agentsHubEntry, 0, len(defs))
	counts := map[string]int{}
	for _, d := range defs {
		src := strings.ToLower(strings.TrimSpace(string(d.Source)))
		if src == "" {
			src = "bundled"
		}
		model := ""
		if len(d.Model) > 0 {
			model = d.Model[0]
		}
		entries = append(entries, agentsHubEntry{
			name:        d.Name,
			source:      src,
			model:       model,
			description: d.Description,
		})
		counts[src]++
	}
	// Sort: user first, then project, then bundled; alphabetical within source.
	order := map[string]int{"user": 0, "project": 1, "bundled": 2}
	sort.Slice(entries, func(i, j int) bool {
		oi, oj := order[entries[i].source], order[entries[j].source]
		if oi != oj {
			return oi < oj
		}
		return entries[i].name < entries[j].name
	})

	sidebar := []agentsHubSidebar{
		{id: "all", kind: "all", label: "All agents", annotation: fmt.Sprintf("%d", len(entries))},
		{id: "sep1", kind: "separator"},
	}
	if counts["project"] > 0 {
		sidebar = append(sidebar, agentsHubSidebar{id: "project", kind: "source", label: "Project", annotation: fmt.Sprintf("%d", counts["project"])})
	}
	if counts["user"] > 0 {
		sidebar = append(sidebar, agentsHubSidebar{id: "user", kind: "source", label: "User", annotation: fmt.Sprintf("%d", counts["user"])})
	}
	if counts["bundled"] > 0 {
		sidebar = append(sidebar, agentsHubSidebar{id: "bundled", kind: "source", label: "Bundled", annotation: fmt.Sprintf("%d", counts["bundled"])})
	}
	sidebar = append(sidebar,
		agentsHubSidebar{id: "sep2", kind: "separator"},
		agentsHubSidebar{id: "new", kind: "new", label: "New agent"},
	)

	return &agentsHubOverlay{
		theme:      theme,
		entries:    entries,
		sidebar:    sidebar,
		activeSide: 0,
		focusSide:  false,
		maxRows:    40,
	}
}

func (o *agentsHubOverlay) visibleEntries() []agentsHubEntry {
	side := o.sidebar[o.activeSide]
	q := strings.ToLower(strings.TrimSpace(o.query))
	var out []agentsHubEntry
	for _, e := range o.entries {
		if side.kind == "source" && e.source != side.id {
			continue
		}
		if q != "" && !strings.Contains(strings.ToLower(e.name+" "+e.description+" "+e.source), q) {
			continue
		}
		out = append(out, e)
	}
	return out
}

func (o *agentsHubOverlay) Render(width int) []string {
	if width < 20 {
		return []string{"Agents"}
	}
	sideW := 16
	bodyW := max(10, width-sideW-7)
	bodyH := max(1, o.maxRows-4)
	sideRows := make([]string, 0, bodyH)
	for i, s := range o.sidebar {
		if len(sideRows) >= bodyH {
			break
		}
		if s.kind == "separator" {
			sideRows = append(sideRows, agFg(o.theme, "border", strings.Repeat("─", sideW)))
			continue
		}
		active := i == o.activeSide
		cur := " "
		if active && o.focusSide {
			cur = agFg(o.theme, "accent", "❯")
		}
		icon := agFg(o.theme, "success", "●")
		switch s.kind {
		case "all":
			icon = agFg(o.theme, "accent", "⬢")
		case "new":
			icon = agFg(o.theme, "accent", "+")
		}
		lbl := s.label
		if active {
			lbl = agBold(o.theme, agFg(o.theme, "accent", lbl))
		}
		left := cur + " " + icon + " " + lbl
		ann := agFg(o.theme, "dim", s.annotation)
		pad := strings.Repeat(" ", max(1, sideW-tui.VisibleWidth(left)-tui.VisibleWidth(ann)))
		line := left
		if s.annotation != "" {
			line = left + pad + ann
		}
		sideRows = append(sideRows, tui.TruncateToWidth(line, sideW, "…", false))
	}
	for len(sideRows) < bodyH {
		sideRows = append(sideRows, "")
	}

	// Body rows.
	vis := o.visibleEntries()
	totalRows := len(vis) + 1 // +1 for "+ New agent…"
	if o.selected >= totalRows {
		o.selected = max(0, totalRows-1)
	}
	side := o.sidebar[o.activeSide]
	header := fmt.Sprintf(" %s · %d", side.label, len(vis))
	search := " search: " + o.query
	if o.query == "" {
		search = " " + agFg(o.theme, "dim", "search: type to filter")
	}
	bodyRows := []string{
		agFg(o.theme, "muted", header),
		search,
		"",
	}
	for i, e := range vis {
		ptr := "  "
		if i == o.selected && !o.focusSide {
			ptr = agFg(o.theme, "accent", "❯ ")
		}
		dot := agFg(o.theme, "success", "●")
		name := e.name
		if i == o.selected && !o.focusSide {
			name = agFg(o.theme, "accent", name)
		}
		namePad := strings.Repeat(" ", max(1, 20-tui.VisibleWidth(e.name)))
		src := agFg(o.theme, "dim", e.source)
		left := " " + ptr + dot + " " + name + namePad + src
		right := agFg(o.theme, "dim", e.model)
		if e.model != "" {
			gap := strings.Repeat(" ", max(1, bodyW-tui.VisibleWidth(left)-tui.VisibleWidth(right)-1))
			bodyRows = append(bodyRows, tui.TruncateToWidth(left+gap+right, bodyW, "…", false))
		} else {
			bodyRows = append(bodyRows, tui.TruncateToWidth(left, bodyW, "…", false))
		}
	}
	newPtr := "  "
	if o.selected == len(vis) && !o.focusSide {
		newPtr = agFg(o.theme, "accent", "❯ ")
	}
	bodyRows = append(bodyRows, " "+newPtr+agFg(o.theme, "accent", "+ New agent…"))
	for len(bodyRows) < bodyH {
		bodyRows = append(bodyRows, "")
	}
	if len(bodyRows) > bodyH {
		bodyRows = bodyRows[:bodyH]
	}

	leftPaneW := sideW + 2
	rightPaneW := bodyW + 2
	bdr := func(s string) string { return agFg(o.theme, "border", s) }
	v := bdr("│")
	title := " Agents "
	topFill := max(0, leftPaneW-1-tui.VisibleWidth(title))
	topLine := bdr("╭─") + agBold(o.theme, agFg(o.theme, "accent", title)) +
		bdr(strings.Repeat("─", topFill)+"┬"+strings.Repeat("─", rightPaneW)+"╮")

	out := make([]string, 0, bodyH+4)
	out = append(out, topLine)
	for i := range bodyH {
		lFit := tui.TruncateToWidth(sideRows[i], sideW, "", false)
		lPad := strings.Repeat(" ", max(0, sideW-tui.VisibleWidth(lFit)))
		rFit := tui.TruncateToWidth(bodyRows[i], bodyW, "", false)
		rPad := strings.Repeat(" ", max(0, bodyW-tui.VisibleWidth(rFit)))
		out = append(out, v+" "+lFit+lPad+" "+v+" "+rFit+rPad+" "+v)
	}
	out = append(out, bdr("├"+strings.Repeat("─", max(0, width-2))+"┤"))
	hint := agFg(o.theme, "dim", "↑/↓ select · ←/→ pane · type to filter · ⎋ close")
	hPad := strings.Repeat(" ", max(0, width-4-tui.VisibleWidth(hint)))
	out = append(out, v+" "+hint+hPad+" "+v)
	out = append(out, tui.CursorMarker+bdr("╰"+strings.Repeat("─", max(0, width-2))+"╯"))
	return out
}

func (o *agentsHubOverlay) moveSidebar(delta int) {
	idx := o.activeSide
	for range len(o.sidebar) {
		idx += delta
		if idx < 0 {
			idx = 0
			break
		}
		if idx >= len(o.sidebar) {
			idx = len(o.sidebar) - 1
			break
		}
		if o.sidebar[idx].kind != "separator" {
			o.activeSide = idx
			o.selected = 0
			return
		}
	}
}

func (o *agentsHubOverlay) HandleInput(data string) (sdk.RemoteComponentResult, error) {
	total := len(o.visibleEntries()) + 1
	switch data {
	case "\x1b", "\x03":
		return sdk.RemoteComponentResult{Done: true}, nil
	case "\x1b[D":
		o.focusSide = true
	case "\x1b[C":
		o.focusSide = false
	case "\x1b[B":
		if o.focusSide {
			o.moveSidebar(1)
		} else {
			o.selected = min(total-1, o.selected+1)
		}
	case "\x1b[A":
		if o.focusSide {
			o.moveSidebar(-1)
		} else {
			o.selected = max(0, o.selected-1)
		}
	case "\x1b[6~":
		if !o.focusSide {
			o.selected = min(total-1, o.selected+10)
		}
	case "\x1b[5~":
		if !o.focusSide {
			o.selected = max(0, o.selected-10)
		}
	case "\x1b[H", "\x1b[1~":
		o.selected = 0
	case "\x1b[F", "\x1b[4~":
		o.selected = max(0, total-1)
	case "\x7f", "\x08":
		if len(o.query) > 0 {
			_, sz := utf8.DecodeLastRuneInString(o.query)
			o.query = o.query[:len(o.query)-sz]
			o.selected = 0
		}
	default:
		if len(data) > 0 && !strings.HasPrefix(data, "\x1b") {
			r, sz := utf8.DecodeRuneInString(data)
			if sz == len(data) && r >= 0x20 && r != 0x7f {
				o.query += data
				o.focusSide = false
				o.selected = 0
			}
		}
	}
	return sdk.RemoteComponentResult{}, nil
}
