package files

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	sdk "github.com/MichaelKinsy/PiG/extensions/sdk"
	"github.com/Pi-in-Go/oh-my-pig/components/oh-my-pig/extensions/oh-my-pig/internal/activeset"
	"github.com/Pi-in-Go/oh-my-pig/components/oh-my-pig/extensions/oh-my-pig/internal/schemaorder"
	"github.com/Pi-in-Go/oh-my-pig/components/oh-my-pig/extensions/oh-my-pig/internal/toolcmd"
)

// upstream: packages/coding-agent/src/tools/report-tool-issue.ts:418-451

// ReportIssueSchema returns omp's exact schema for `report_issue`.
// upstream: packages/coding-agent/src/tools/report-tool-issue.ts:419-422
func ReportIssueSchema() sdk.Schema {
	return sdk.Schema{
		"type": "object",
		"properties": map[string]any{
			"report": map[string]any{
				"type":        "string",
				"description": "Report in `<tool-name>: <concise description>` form.",
			},
		},
		"required":             []string{"report"},
		"additionalProperties": false,
	}
}

// ParseToolIssueReport splits `<tool-name>: <concise description>` or two-line
// `<tool-name>\n<body>` into (tool, body).
// upstream: packages/coding-agent/src/tools/report-tool-issue.ts
func ParseToolIssueReport(raw string) (tool, report string, err error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", "", fmt.Errorf("report must be non-empty")
	}
	if firstLine, rest, hasNL := strings.Cut(trimmed, "\n"); hasNL {
		if !strings.Contains(firstLine, ":") && strings.TrimSpace(firstLine) != "" && strings.TrimSpace(rest) != "" {
			return strings.TrimSpace(firstLine), strings.TrimSpace(rest), nil
		}
	}
	if prefix, body, ok := strings.Cut(trimmed, ":"); ok {
		t := strings.TrimSpace(prefix)
		b := strings.TrimSpace(body)
		if t != "" && b != "" {
			return t, b, nil
		}
	}
	return "unknown", trimmed, nil
}

// GrievanceRecord is one persisted report_issue entry.
type GrievanceRecord struct {
	Model     string `json:"model,omitempty"`
	Tool      string `json:"tool"`
	Report    string `json:"report"`
	Source    string `json:"source"`
	CreatedAt string `json:"created_at"`
}

// ReportIssueDir overrides where grievances are persisted (tests).
var ReportIssueDir func() string

func grievancesLogPath(ctx sdk.Context) string {
	if ReportIssueDir != nil {
		if d := ReportIssueDir(); d != "" {
			return filepath.Join(d, "grievances.jsonl")
		}
	}
	var base string
	func() {
		defer func() { _ = recover() }()
		if h, err := ctx.ConfigHome(); err == nil {
			base = h
		}
	}()
	if base == "" {
		if home, err := os.UserHomeDir(); err == nil {
			base = filepath.Join(home, ".pig")
		}
	}
	if base == "" {
		return ""
	}
	return filepath.Join(base, "agent", "grievances.jsonl")
}

func executeReportIssue(ctx sdk.Context, params map[string]any) (sdk.ToolResult, error) {
	rawReport, ok := params["report"].(string)
	if !ok || strings.TrimSpace(rawReport) == "" {
		return sdk.ToolResult{}, fmt.Errorf("invalid report_issue arguments: report must be a non-empty string")
	}
	toolName, body, err := ParseToolIssueReport(rawReport)
	if err != nil {
		return sdk.ToolResult{}, err
	}
	var modelID string
	func() {
		defer func() { _ = recover() }()
		if mi, mErr := ctx.GetModelInfo(); mErr == nil {
			if mi.Provider != "" && mi.ID != "" {
				modelID = mi.Provider + "/" + mi.ID
			} else {
				modelID = mi.ID
			}
		}
	}()
	rec := GrievanceRecord{
		Model:     modelID,
		Tool:      toolName,
		Report:    body,
		Source:    "oh-my-pig",
		CreatedAt: time.Now().UTC().Format(time.RFC3339),
	}
	if p := grievancesLogPath(ctx); p != "" {
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err == nil {
			if line, mErr := json.Marshal(rec); mErr == nil {
				if f, oErr := os.OpenFile(p, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600); oErr == nil {
					_, _ = f.Write(append(line, '\n'))
					_ = f.Close()
				}
			}
		}
	}
	return sdk.ToolResult{
		Content: "Noted, thanks!",
		Details: map[string]any{
			"tool":   toolName,
			"report": body,
		},
	}, nil
}

func registerReportIssue(e *sdk.Extension) {
	defaultOff := false
	def := schemaorder.Apply(sdk.ToolDefinition{
		Name:          "report_issue",
		Label:         "Report Tool Issue",
		Description:   "Report unexpected tool behavior for automated QA as `<tool-name>: <concise description>`. A two-line form also works: tool name on line 1, report body below.",
		PromptSnippet: "Report unexpected tool behavior for automated QA",
		Parameters:    ReportIssueSchema(),
		Exposure:      sdk.ToolExposureCodemode,
		DefaultActive: &defaultOff,
		Execute: func(ctx sdk.Context, params map[string]any) (any, error) {
			return executeReportIssue(ctx, params)
		},
	})
	e.RegisterTool(def)
	toolcmd.RegisterSpecialCommand("report_issue", func(ctx sdk.Context) bool {
		if active, err := activeset.Get(ctx); err == nil {
			for _, name := range active {
				if name == "vibe_spawn" {
					return false
				}
			}
		}
		return true
	})
}
