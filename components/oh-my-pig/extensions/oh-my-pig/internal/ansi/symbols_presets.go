package ansi

import "strings"

// symbolSet holds omp's theme symbol presets (`unicode`, `nerd`, `ascii`)
// transcribed directly from packages/tui/src/theme/data/symbols.json.
type symbolSet struct {
	preset string

	// Status
	statusSuccess  string
	statusError    string
	statusWarning  string
	statusInfo     string
	statusPending  string
	statusDisabled string
	statusEnabled  string
	statusRunning  string
	statusShadowed string
	statusAborted  string
	statusDone     string

	// Navigation
	navCursor   string
	navSelected string
	navExpand   string
	navCollapse string
	navBack     string

	// Tree
	treeBranch string
	treeLast   string
	treeVert   string
	treeHoriz  string
	treeHook   string

	// Progress & context gauge
	progressFilled     string
	progressEmpty      string
	contextSpeculation string
	contextCompaction  string

	// Box drawing
	boxTopLeft     string
	boxTopRight    string
	boxBottomLeft  string
	boxBottomRight string
	boxHoriz       string
	boxVert        string
	boxTeeRight    string
	boxTeeLeft     string

	// Separators
	sepPowerline      string
	sepPowerlineThin  string
	sepPowerlineLeft  string
	sepPowerlineRight string
	sepPowerlineThinL string
	sepPowerlineThinR string
	sepPowerlineCapL  string
	sepBlock          string
	sepSpace          string
	sepAsciiLeft      string
	sepAsciiRight     string
	sepDot            string
	sepSlash          string
	sepPipe           string

	// Thinking levels
	thinkingMinimal     string
	thinkingLow         string
	thinkingMedium      string
	thinkingHigh        string
	thinkingXhigh       string
	thinkingMax         string
	thinkingAutoPending string

	// Checkboxes & radio
	checkboxChecked   string
	checkboxUnchecked string
	radioSelected     string
	radioUnselected   string

	// Added at omp v19.8.8 (packages/tui/src/theme/data/symbols.json): the commit
	// chip, the /debug menu icons, the queued compaction mark, a shell draft's
	// language icons and the rich Markdown block marks.
	iconCommit    string
	iconFlame     string
	iconRam       string
	iconList      string
	iconTerminal  string
	contextShrink string
	langShell     string
	langPython    string
	mdCalloutBar  string
	mdNote        string
	mdTip         string
	mdImportant   string
	mdWarning     string
	mdCaution     string
	mdInsight     string
	mdFold        string
	// Formatting & markdown
	formatBullet       string
	formatDash         string
	formatBracketLeft  string
	formatBracketRight string
	mdQuoteBorder      string
	mdHrChar           string
	mdBullet           string
	advisorRail        string
	skillRail          string
	btwRail            string

	// Icons
	iconModel         string
	iconPlan          string
	iconPrewalk       string
	iconGoal          string
	iconPrecise       string
	iconPause         string
	iconLoop          string
	iconFolder        string
	iconWorktree      string
	iconSearch        string
	iconScratchFolder string
	iconFile          string
	iconGit           string
	iconBranch        string
	iconPR            string
	iconPin           string
	iconTokens        string
	iconContext       string
	iconCost          string
	iconSubscription  string
	iconAdvisor       string
	iconAdvisorClosed string
	iconTime          string
	iconOmp           string
	iconGhost         string
	iconAgents        string
	iconJob           string
	iconCache         string
	iconCacheMiss     string
	iconCacheWarm     string
	iconCacheCold     string
	iconInput         string
	iconOutput        string
	iconThroughput    string
	iconHost          string
	iconServer        string
	iconSession       string
	iconPID           string
	iconPackage       string
	iconWarning       string
	iconRewind        string
	iconMinimize      string
	iconAuto          string
	iconFast          string
	iconExtTool       string
	iconVimNormal     string
	iconVimInsert     string
	iconVimVisual     string
	iconVimVisualLine string
	iconVimReplace    string
	cmdQuestion       string
	cmdRocket         string

	// Tool icons
	toolMcp string

	// Spinners
	statusFrames   []string
	activityFrames []string
}

var unicodeSymbolSet = symbolSet{
	iconCommit:    "○",
	iconFlame:     "🔥",
	iconRam:       "▦",
	iconList:      "☰",
	iconTerminal:  ">_",
	contextShrink: "⇲",
	langShell:     "💻",
	langPython:    "🐍",
	mdCalloutBar:  "┃",
	mdNote:        "ⓘ",
	mdTip:         "💡",
	mdImportant:   "❢",
	mdWarning:     "⚠",
	mdCaution:     "🛑",
	mdInsight:     "★",
	mdFold:        "▾",
	preset:        "unicode",

	statusSuccess:  "✓",
	statusError:    "✘",
	statusWarning:  "▲",
	statusInfo:     "ⓘ",
	statusPending:  "⏳",
	statusDisabled: "⦸",
	statusEnabled:  "●",
	statusRunning:  "⟳",
	statusShadowed: "○",
	statusAborted:  "■",
	statusDone:     "✓",

	navCursor:   "❯",
	navSelected: "➤",
	navExpand:   "▸",
	navCollapse: "▾",
	navBack:     "⟵",

	treeBranch: "├─",
	treeLast:   "└─",
	treeVert:   "│",
	treeHoriz:  "─",
	treeHook:   "└",

	progressFilled:     "━",
	progressEmpty:      "─",
	contextSpeculation: "╎",
	contextCompaction:  "┃",

	boxTopLeft:     "╭",
	boxTopRight:    "╮",
	boxBottomLeft:  "╰",
	boxBottomRight: "╯",
	boxHoriz:       "─",
	boxVert:        "│",
	boxTeeRight:    "├",
	boxTeeLeft:     "┤",

	sepPowerline:      "▕",
	sepPowerlineThin:  "┆",
	sepPowerlineLeft:  "▶",
	sepPowerlineRight: "◀",
	sepPowerlineThinL: ">",
	sepPowerlineThinR: "<",
	sepPowerlineCapL:  "",
	sepBlock:          "▌",
	sepSpace:          " ",
	sepAsciiLeft:      ">",
	sepAsciiRight:     "<",
	sepDot:            " · ",
	sepSlash:          " / ",
	sepPipe:           " │ ",

	thinkingMinimal:     "○ min",
	thinkingLow:         "◔ low",
	thinkingMedium:      "◑ med",
	thinkingHigh:        "◒ high",
	thinkingXhigh:       "◕ xhigh",
	thinkingMax:         "◉ max",
	thinkingAutoPending: "⟳",

	checkboxChecked:   "▣",
	checkboxUnchecked: "☐",
	radioSelected:     "◉",
	radioUnselected:   "○",

	formatBullet:       "•",
	formatDash:         "—",
	formatBracketLeft:  "⟦",
	formatBracketRight: "⟧",
	mdQuoteBorder:      "▏",
	mdHrChar:           "─",
	mdBullet:           "•",
	advisorRail:        "▎",
	skillRail:          "▎",
	btwRail:            "▎",

	iconModel:         "⬢",
	iconPlan:          "🗺️",
	iconPrewalk:       "🏃",
	iconGoal:          "🎯",
	iconPrecise:       "⌖",
	iconPause:         "⏸️",
	iconLoop:          "↻",
	iconFolder:        "📁",
	iconWorktree:      "🌳",
	iconSearch:        "🔍",
	iconScratchFolder: "🗑️",
	iconFile:          "📄",
	iconGit:           "⎇",
	iconBranch:        "⑂",
	iconPR:            "⤴️",
	iconPin:           "📌",
	iconTokens:        "🪙",
	iconContext:       "◫",
	iconCost:          "💲",
	iconSubscription:  "(sub)",
	iconAdvisor:       "👁️",
	iconAdvisorClosed: "🙈",
	iconTime:          "⏱️",
	iconOmp:           "π",
	iconGhost:         "👻",
	iconAgents:        "👥",
	iconJob:           "⚙️",
	iconCache:         "💾",
	iconCacheMiss:     "⊘",
	iconCacheWarm:     "●",
	iconCacheCold:     "⊘",
	iconInput:         "⤵️",
	iconOutput:        "⤴️",
	iconThroughput:    "⚡",
	iconHost:          "🖥️",
	iconServer:        "🗄️",
	iconSession:       "🆔",
	iconPID:           "#",
	iconPackage:       "📦",
	iconWarning:       "⚠️",
	iconRewind:        "↶",
	iconMinimize:      "⇲",
	iconAuto:          "⟲",
	iconFast:          "⚡",
	iconExtTool:       "🛠️",
	iconVimNormal:     "■",
	iconVimInsert:     "▎",
	iconVimVisual:     "◉",
	iconVimVisualLine: "≡",
	iconVimReplace:    "▁",
	cmdQuestion:       "❓",
	cmdRocket:         "🚀",

	toolMcp: "🔌",

	statusFrames:   []string{"⣾", "⣽", "⣻", "⢿", "⡿", "⣟", "⣯", "⣷"},
	activityFrames: []string{"⠋", "⠙", "⠹", "⠸", "⠼", "⠴", "⠦", "⠧", "⠇", "⠏"},
}

var nerdSymbolSet = symbolSet{
	iconCommit:    "\uf417",
	iconFlame:     "\uf06d",
	iconRam:       "\uefc5",
	iconList:      "\uf03a",
	iconTerminal:  "\uf120",
	contextShrink: "\U000f0615",
	langShell:     "\ue795",
	langPython:    "\ue606",
	mdCalloutBar:  "┃",
	mdNote:        "\uf05a",
	mdTip:         "\uf0eb",
	mdImportant:   "\uf06a",
	mdWarning:     "\uf071",
	mdCaution:     "\uf28d",
	mdInsight:     "\uf005",
	mdFold:        "▾",
	preset:        "nerd",

	statusSuccess:  "\uf00c",
	statusError:    "\uf00d",
	statusWarning:  "\uf12a",
	statusInfo:     "\uf129",
	statusPending:  "\uf254",
	statusDisabled: "\uf05e",
	statusEnabled:  "\uf111",
	statusRunning:  "\uf110",
	statusShadowed: "\uf10c",
	statusAborted:  "\uf04d",
	statusDone:     "\uf00c",

	navCursor:   "\uf054",
	navSelected: "\uf178",
	navExpand:   "\uf0da",
	navCollapse: "\uf0d7",
	navBack:     "\uf060",

	treeBranch: "├─",
	treeLast:   "└─",
	treeVert:   "│",
	treeHoriz:  "─",
	treeHook:   "└",

	progressFilled:     "━",
	progressEmpty:      "─",
	contextSpeculation: "\U000f055d",
	contextCompaction:  "\U000f0068",

	boxTopLeft:     "╭",
	boxTopRight:    "╮",
	boxBottomLeft:  "╰",
	boxBottomRight: "╯",
	boxHoriz:       "─",
	boxVert:        "│",
	boxTeeRight:    "├",
	boxTeeLeft:     "┤",

	sepPowerline:      "\ue0b0",
	sepPowerlineThin:  "\ue0b1",
	sepPowerlineLeft:  "\ue0b0",
	sepPowerlineRight: "\ue0b2",
	sepPowerlineThinL: "\ue0b1",
	sepPowerlineThinR: "\ue0b3",
	sepPowerlineCapL:  "\ue0b6",
	sepBlock:          "█",
	sepSpace:          " ",
	sepAsciiLeft:      ">",
	sepAsciiRight:     "<",
	sepDot:            " · ",
	sepSlash:          "\ue0bb",
	sepPipe:           "\ue0b3",

	thinkingMinimal:     "\U000f0765 min",
	thinkingLow:         "\U000f0a9e low",
	thinkingMedium:      "\U000f0a9f med",
	thinkingHigh:        "\U000f0aa0 high",
	thinkingXhigh:       "\U000f0aa1 xhigh",
	thinkingMax:         "\U000f0aa2 max",
	thinkingAutoPending: "\uf110",

	checkboxChecked:   "\uf14a",
	checkboxUnchecked: "\uf096",
	radioSelected:     "\uf192",
	radioUnselected:   "\uf10c",

	formatBullet:       "•",
	formatDash:         "—",
	formatBracketLeft:  "⟦",
	formatBracketRight: "⟧",
	mdQuoteBorder:      "▏",
	mdHrChar:           "─",
	mdBullet:           "•",
	advisorRail:        "▎",
	skillRail:          "▎",
	btwRail:            "▎",

	iconModel:         "\uec19",
	iconPlan:          "\uf2d2",
	iconPrewalk:       "\uf29d",
	iconGoal:          "\uf140",
	iconPrecise:       "\uf05b",
	iconPause:         "\uf04c",
	iconLoop:          "\uf021",
	iconFolder:        "\uf115",
	iconWorktree:      "\uf0e8",
	iconSearch:        "\uf002",
	iconScratchFolder: "\uf014",
	iconFile:          "\uf15b",
	iconGit:           "\uf1d3",
	iconBranch:        "\uf126",
	iconPR:            "\uea64",
	iconPin:           "\uf08d",
	iconTokens:        "\ue26b",
	iconContext:       "\ue70f",
	iconCost:          "\uf155",
	iconSubscription:  "\U000f067a",
	iconAdvisor:       "\uea70",
	iconAdvisorClosed: "\ueae7",
	iconTime:          "\uf017",
	iconOmp:           "\U000f0d57",
	iconGhost:         "\U000f02a0",
	iconAgents:        "\uf0c0",
	iconJob:           "\uf013",
	iconCache:         "\uf1c0",
	iconCacheMiss:     "\uf05e",
	iconCacheWarm:     "\U000f1632",
	iconCacheCold:     "\U000f1631",
	iconInput:         "\uf090",
	iconOutput:        "\uf08b",
	iconThroughput:    "\uf0e4",
	iconHost:          "\uf109",
	iconServer:        "\uf233",
	iconSession:       "\U000f0051",
	iconPID:           "#",
	iconPackage:       "\uf487",
	iconWarning:       "\uf071",
	iconRewind:        "\uf0e2",
	iconMinimize:      "\uf2d1",
	iconAuto:          "\U000f0068",
	iconFast:          "\uf0e7",
	iconExtTool:       "\uf0ad",
	iconVimNormal:     "\ue62b",
	iconVimInsert:     "\uf040",
	iconVimVisual:     "\uf06e",
	iconVimVisualLine: "\uf039",
	iconVimReplace:    "\uf044",
	cmdQuestion:       "\uf128",
	cmdRocket:         "\uf135",

	toolMcp: "\uf1e6",

	statusFrames:   []string{"\U000f1456", "\U000f144b", "\U000f144c", "\U000f144d", "\U000f144e", "\U000f144f", "\U000f1450", "\U000f1451", "\U000f1452", "\U000f1453", "\U000f1454", "\U000f1455"},
	activityFrames: []string{"⠋", "⠙", "⠹", "⠸", "⠼", "⠴", "⠦", "⠧", "⠇", "⠏"},
}

var asciiSymbolSet = symbolSet{
	iconCommit:    "[C]",
	iconFlame:     "",
	iconRam:       "",
	iconList:      "",
	iconTerminal:  "",
	contextShrink: "<",
	langShell:     "sh",
	langPython:    "py",
	mdCalloutBar:  "|",
	mdNote:        "(i)",
	mdTip:         "(*)",
	mdImportant:   "(!)",
	mdWarning:     "/!\\",
	mdCaution:     "(x)",
	mdInsight:     "*",
	mdFold:        "v",
	preset:        "ascii",

	statusSuccess:  "[+]",
	statusError:    "[-]",
	statusWarning:  "[!]",
	statusInfo:     "[i]",
	statusPending:  "[ ]",
	statusDisabled: "[ ]",
	statusEnabled:  "[x]",
	statusRunning:  "[~]",
	statusShadowed: "[/]",
	statusAborted:  "[#]",
	statusDone:     "[+]",

	navCursor:   ">",
	navSelected: "->",
	navExpand:   "+",
	navCollapse: "-",
	navBack:     "<-",

	treeBranch: "|-",
	treeLast:   "'-",
	treeVert:   "|",
	treeHoriz:  "-",
	treeHook:   "`-",

	progressFilled:     "=",
	progressEmpty:      "-",
	contextSpeculation: ":",
	contextCompaction:  "|",

	boxTopLeft:     "+",
	boxTopRight:    "+",
	boxBottomLeft:  "+",
	boxBottomRight: "+",
	boxHoriz:       "-",
	boxVert:        "|",
	boxTeeRight:    "+",
	boxTeeLeft:     "+",

	sepPowerline:      ">",
	sepPowerlineThin:  ">",
	sepPowerlineLeft:  ">",
	sepPowerlineRight: "<",
	sepPowerlineThinL: ">",
	sepPowerlineThinR: "<",
	sepPowerlineCapL:  "",
	sepBlock:          "#",
	sepSpace:          " ",
	sepAsciiLeft:      ">",
	sepAsciiRight:     "<",
	sepDot:            " - ",
	sepSlash:          " / ",
	sepPipe:           " | ",

	thinkingMinimal:     "[min]",
	thinkingLow:         "[low]",
	thinkingMedium:      "[med]",
	thinkingHigh:        "[high]",
	thinkingXhigh:       "[xhigh]",
	thinkingMax:         "[max]",
	thinkingAutoPending: "[auto]",

	checkboxChecked:   "[x]",
	checkboxUnchecked: "[ ]",
	radioSelected:     "(*)",
	radioUnselected:   "( )",

	formatBullet:       "*",
	formatDash:         "-",
	formatBracketLeft:  "[",
	formatBracketRight: "]",
	mdQuoteBorder:      "|",
	mdHrChar:           "-",
	mdBullet:           "*",
	advisorRail:        "|",
	skillRail:          "|",
	btwRail:            "|",

	iconModel:         "[M]",
	iconPlan:          "",
	iconPrewalk:       "",
	iconGoal:          "",
	iconPrecise:       "",
	iconPause:         "||",
	iconLoop:          "loop",
	iconFolder:        "[D]",
	iconWorktree:      "[wt]",
	iconSearch:        "[/]",
	iconScratchFolder: "[T]",
	iconFile:          "[F]",
	iconGit:           "git:",
	iconBranch:        "@",
	iconPR:            "PR",
	iconPin:           "*",
	iconTokens:        "tok:",
	iconContext:       "ctx:",
	iconCost:          "$",
	iconSubscription:  "(sub)",
	iconAdvisor:       "(adv)",
	iconAdvisorClosed: "(adv)",
	iconTime:          "t:",
	iconOmp:           "pi",
	iconGhost:         "@",
	iconAgents:        "AG",
	iconJob:           "bg",
	iconCache:         "cache",
	iconCacheMiss:     "!",
	iconCacheWarm:     "cache",
	iconCacheCold:     "!cache",
	iconInput:         "in:",
	iconOutput:        "out:",
	iconThroughput:    "tok/s:",
	iconHost:          "host",
	iconServer:        "srv",
	iconSession:       "id",
	iconPID:           "#",
	iconPackage:       "[P]",
	iconWarning:       "[!]",
	iconRewind:        "<-",
	iconMinimize:      "min",
	iconAuto:          "[A]",
	iconFast:          ">>",
	iconExtTool:       "TL",
	iconVimNormal:     "N",
	iconVimInsert:     "I",
	iconVimVisual:     "V",
	iconVimVisualLine: "L",
	iconVimReplace:    "R",
	cmdQuestion:       "?",
	cmdRocket:         ">>",

	toolMcp: "MCP",

	statusFrames:   []string{"[|]", "[/]", "[-]", "[\\]"},
	activityFrames: []string{"-", "\\", "|", "/"},
}

// activeSymbolsFor returns the symbolSet for the given preset name
// (`unicode`, `nerd`, `ascii`; defaults to `unicode`).
func activeSymbolsFor(preset string) symbolSet {
	switch strings.ToLower(strings.TrimSpace(preset)) {
	case "nerd":
		return nerdSymbolSet
	case "ascii":
		return asciiSymbolSet
	default:
		return unicodeSymbolSet
	}
}

// SymbolPresetNames lists the supported symbol presets.
func SymbolPresetNames() []string {
	return []string{"unicode", "nerd", "ascii"}
}

func formatThinkingDisplayFor(syms symbolSet, level string) string {
	switch strings.ToLower(strings.TrimSpace(level)) {
	case "off":
		return syms.statusDisabled + " off"
	case "minimal":
		return syms.thinkingMinimal
	case "low":
		return syms.thinkingLow
	case "medium", "med":
		return syms.thinkingMedium
	case "high":
		return syms.thinkingHigh
	case "xhigh":
		return syms.thinkingXhigh
	case "max":
		return syms.thinkingMax
	default:
		return level
	}
}
