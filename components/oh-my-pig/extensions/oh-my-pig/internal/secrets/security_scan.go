package secrets

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	sdk "github.com/MichaelKinsy/PiG/extensions/sdk"
	"github.com/Pi-in-Go/oh-my-pig/components/oh-my-pig/extensions/oh-my-pig/internal/intent"
	"github.com/Pi-in-Go/oh-my-pig/components/oh-my-pig/extensions/oh-my-pig/internal/schemaorder"
	"github.com/Pi-in-Go/oh-my-pig/components/oh-my-pig/extensions/oh-my-pig/internal/toolcmd"
)

// upstream: packages/coding-agent/src/tools/security-scan.ts:1-212

// SecurityPlan is an immutable preflight plan (`secplan_<24hex>`).
type SecurityPlan struct {
	ID                 string   `json:"id"`
	Fingerprint        string   `json:"fingerprint"`
	TargetKind         string   `json:"targetKind"`
	IncludePaths       []string `json:"includePaths,omitempty"`
	ExcludePaths       []string `json:"excludePaths,omitempty"`
	BaseRevision       string   `json:"baseRevision,omitempty"`
	HeadRevision       string   `json:"headRevision,omitempty"`
	KnowledgeBasePaths []string `json:"knowledgeBasePaths,omitempty"`
	OutputRoot         string   `json:"outputRoot,omitempty"`
	ArchiveExisting    bool     `json:"archiveExisting,omitempty"`
	Cwd                string   `json:"cwd"`
	Model              string   `json:"model,omitempty"`
	CreatedAt          string   `json:"createdAt"`
}

// SecurityFinding is one finding recorded during a security scan.
type SecurityFinding struct {
	ID                 string           `json:"id"`
	Title              string           `json:"title,omitempty"`
	ValidationStatus   string           `json:"validationStatus"`
	ValidationSummary  string           `json:"validationSummary,omitempty"`
	ValidationEvidence []map[string]any `json:"validationEvidence,omitempty"`
}

// SecurityOperation tracks a started security scan (`secop_...` / `secscan_...`).
type SecurityOperation struct {
	OperationID  string            `json:"operationId"`
	ScanID       string            `json:"scanId"`
	PlanID       string            `json:"planId"`
	Phase        string            `json:"phase"` // "queued"|"running"|"completed"|"cancelled"|"failed"
	FindingCount int               `json:"findingCount"`
	Findings     []SecurityFinding `json:"findings,omitempty"`
	StartedAt    string            `json:"startedAt"`
	EndedAt      string            `json:"endedAt,omitempty"`
}

type securityCoordinator struct {
	mu    sync.Mutex
	plans map[string]*SecurityPlan
	ops   map[string]*SecurityOperation
	scans map[string]*SecurityOperation
}

var defaultSecurityCoord = &securityCoordinator{
	plans: make(map[string]*SecurityPlan),
	ops:   make(map[string]*SecurityOperation),
	scans: make(map[string]*SecurityOperation),
}

// SecurityScanSchema returns omp's exact JSON Schema for `security_scan`.
// upstream: packages/coding-agent/src/tools/security-scan.ts:2-25
func SecurityScanSchema() sdk.Schema {
	return sdk.Schema{
		"type": "object",
		"properties": map[string]any{
			"action": map[string]any{
				"type": "string",
				"enum": []string{
					"preflight", "start", "status", "cancel", "validate",
					"cloud_scans", "cloud_start", "cloud_status", "cloud_pull",
				},
			},
			"plan_id":                map[string]any{"type": "string"},
			"operation_id":           map[string]any{"type": "string"},
			"target_kind":            map[string]any{"type": "string", "enum": []string{"repository", "scoped_path", "ref_diff", "working_tree"}},
			"include_paths":          map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
			"exclude_paths":          map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
			"base_revision":          map[string]any{"type": "string"},
			"head_revision":          map[string]any{"type": "string"},
			"knowledge_base_paths":   map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
			"output_root":            map[string]any{"type": "string"},
			"archive_existing":       map[string]any{"type": "boolean"},
			"credential_id":          map[string]any{"type": "integer", "minimum": 1},
			"scan_id":                map[string]any{"type": "string"},
			"finding_id":             map[string]any{"type": "string"},
			"validation_status":      map[string]any{"type": "string", "enum": []string{"unvalidated", "validated", "rejected", "partial", "error"}},
			"validation_summary":     map[string]any{"type": "string"},
			"validation_evidence":    map[string]any{"type": "array", "items": map[string]any{"type": "object", "properties": map[string]any{"label": map[string]any{"type": "string"}, "explanation": map[string]any{"type": "string"}}, "required": []string{"label", "explanation"}}},
			"cloud_configuration_id": map[string]any{"type": "string"},
			"repository_id":          map[string]any{"type": "string"},
			"repository_url":         map[string]any{"type": "string"},
			"environment_id":         map[string]any{"type": "string"},
			"lookback_days":          map[string]any{"anyOf": []map[string]any{{"type": "integer", "minimum": 1}, {"type": "string", "enum": []string{"all"}}}},
		},
		"required":             []string{"action"},
		"additionalProperties": false,
	}
}

func isSecurityEnabled(ctx sdk.Context) bool {
	if Setting == nil {
		return false
	}
	b, _ := Setting(ctx, "security.enabled").(bool)
	return b
}

func randomHex(nBytes int) string {
	b := make([]byte, nBytes)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func computeTargetFingerprint(cwd, targetKind, baseRev, headRev string, includePaths, excludePaths, kbPaths []string) string {
	h := sha256.New()
	fmt.Fprintf(h, "cwd=%s\nkind=%s\nbase=%s\nhead=%s\n", cwd, targetKind, baseRev, headRev)
	fmt.Fprintf(h, "inc=%s\nexc=%s\n", strings.Join(includePaths, ","), strings.Join(excludePaths, ","))
	if cwd != "" {
		if out, err := exec.Command("git", "-C", cwd, "rev-parse", "HEAD").Output(); err == nil {
			h.Write(out)
		}
		if out, err := exec.Command("git", "-C", cwd, "status", "--porcelain").Output(); err == nil {
			h.Write(out)
		}
	}
	for _, p := range kbPaths {
		abs := p
		if !filepath.IsAbs(abs) && cwd != "" {
			abs = filepath.Join(cwd, abs)
		}
		if data, err := os.ReadFile(abs); err == nil {
			sum := sha256.Sum256(data)
			h.Write(sum[:])
		}
	}
	return hex.EncodeToString(h.Sum(nil))[:24]
}

func strParam(params map[string]any, key string) string {
	s, _ := params[key].(string)
	return strings.TrimSpace(s)
}

func strSliceParam(params map[string]any, key string) []string {
	switch v := params[key].(type) {
	case []string:
		return append([]string(nil), v...)
	case []any:
		var out []string
		for _, item := range v {
			if s, ok := item.(string); ok && strings.TrimSpace(s) != "" {
				out = append(out, strings.TrimSpace(s))
			}
		}
		return out
	}
	return nil
}

func executeSecurityScan(ctx sdk.Context, params map[string]any) (sdk.ToolResult, error) {
	if !isSecurityEnabled(ctx) {
		return sdk.ToolResult{}, fmt.Errorf("Security is disabled. Enable security.enabled before using security_scan.")
	}
	action := strParam(params, "action")
	cwd := cwdOf(ctx)
	switch action {
	case "preflight":
		targetKind := strParam(params, "target_kind")
		if targetKind == "" {
			targetKind = "repository"
		}
		inc := strSliceParam(params, "include_paths")
		exc := strSliceParam(params, "exclude_paths")
		baseRev := strParam(params, "base_revision")
		headRev := strParam(params, "head_revision")
		switch targetKind {
		case "scoped_path":
			if len(inc) == 0 {
				return sdk.ToolResult{}, fmt.Errorf("scoped_path security scans require at least one include path")
			}
		case "ref_diff":
			if baseRev == "" || headRev == "" {
				return sdk.ToolResult{}, fmt.Errorf("ref_diff preflight requires base_revision and head_revision")
			}
		}
		kb := strSliceParam(params, "knowledge_base_paths")
		fp := computeTargetFingerprint(cwd, targetKind, baseRev, headRev, inc, exc, kb)
		plan := &SecurityPlan{
			ID:                 "secplan_" + randomHex(12),
			Fingerprint:        fp,
			TargetKind:         targetKind,
			IncludePaths:       inc,
			ExcludePaths:       exc,
			BaseRevision:       baseRev,
			HeadRevision:       headRev,
			KnowledgeBasePaths: kb,
			OutputRoot:         strParam(params, "output_root"),
			Cwd:                cwd,
			CreatedAt:          time.Now().UTC().Format(time.RFC3339),
		}
		if b, ok := params["archive_existing"].(bool); ok {
			plan.ArchiveExisting = b
		}
		defaultSecurityCoord.mu.Lock()
		defaultSecurityCoord.plans[plan.ID] = plan
		defaultSecurityCoord.mu.Unlock()
		return sdk.ToolResult{
			Content: fmt.Sprintf("Security plan %s is ready. Fingerprint: %s. Start it with action=start and plan_id=%s.", plan.ID, plan.Fingerprint, plan.ID),
			Details: map[string]any{
				"action": "preflight",
				"plan":   map[string]any{"id": plan.ID, "fingerprint": plan.Fingerprint},
			},
		}, nil

	case "start":
		planID := strParam(params, "plan_id")
		if planID == "" {
			return sdk.ToolResult{}, fmt.Errorf("plan_id is required for this action")
		}
		defaultSecurityCoord.mu.Lock()
		plan, ok := defaultSecurityCoord.plans[planID]
		if !ok {
			defaultSecurityCoord.mu.Unlock()
			return sdk.ToolResult{}, fmt.Errorf("Unknown security plan: %s", planID)
		}
		curFP := computeTargetFingerprint(plan.Cwd, plan.TargetKind, plan.BaseRevision, plan.HeadRevision, plan.IncludePaths, plan.ExcludePaths, plan.KnowledgeBasePaths)
		if curFP != plan.Fingerprint {
			defaultSecurityCoord.mu.Unlock()
			return sdk.ToolResult{}, fmt.Errorf("Security plan %s is stale (fingerprint changed from %s to %s); run preflight again.", planID, plan.Fingerprint, curFP)
		}
		op := &SecurityOperation{
			OperationID: "secop_" + randomHex(12),
			ScanID:      "secscan_" + randomHex(12),
			PlanID:      planID,
			Phase:       "running",
			StartedAt:   time.Now().UTC().Format(time.RFC3339),
		}
		defaultSecurityCoord.ops[op.OperationID] = op
		defaultSecurityCoord.scans[op.ScanID] = op
		defaultSecurityCoord.mu.Unlock()
		return sdk.ToolResult{
			Content: fmt.Sprintf("Security scan %s started as %s.", op.ScanID, op.OperationID),
			Details: map[string]any{
				"action":    "start",
				"operation": op,
			},
		}, nil

	case "status":
		opID := strParam(params, "operation_id")
		if opID == "" {
			return sdk.ToolResult{}, fmt.Errorf("operation_id is required for this action")
		}
		defaultSecurityCoord.mu.Lock()
		op, ok := defaultSecurityCoord.ops[opID]
		defaultSecurityCoord.mu.Unlock()
		if !ok {
			return sdk.ToolResult{}, fmt.Errorf("Unknown security operation: %s", opID)
		}
		return sdk.ToolResult{
			Content: fmt.Sprintf("Security scan %s: %s; %d finding(s).", op.ScanID, op.Phase, op.FindingCount),
			Details: map[string]any{
				"action":    "status",
				"operation": op,
			},
		}, nil

	case "cancel":
		opID := strParam(params, "operation_id")
		if opID == "" {
			return sdk.ToolResult{}, fmt.Errorf("operation_id is required for this action")
		}
		defaultSecurityCoord.mu.Lock()
		op, ok := defaultSecurityCoord.ops[opID]
		cancelled := false
		if ok && (op.Phase == "running" || op.Phase == "queued") {
			op.Phase = "cancelled"
			op.EndedAt = time.Now().UTC().Format(time.RFC3339)
			cancelled = true
		}
		defaultSecurityCoord.mu.Unlock()
		msg := fmt.Sprintf("No running operation %s.", opID)
		if cancelled {
			msg = fmt.Sprintf("Cancellation requested for %s.", opID)
		}
		return sdk.ToolResult{
			Content: msg,
			Details: map[string]any{
				"action":    "cancel",
				"cancelled": cancelled,
				"operation": op,
			},
		}, nil

	case "validate":
		scanID := strParam(params, "scan_id")
		if scanID == "" {
			return sdk.ToolResult{}, fmt.Errorf("scan_id is required for this action")
		}
		findingID := strParam(params, "finding_id")
		if findingID == "" {
			return sdk.ToolResult{}, fmt.Errorf("finding_id is required for this action")
		}
		valStatus := strParam(params, "validation_status")
		if valStatus == "" {
			return sdk.ToolResult{}, fmt.Errorf("validation_status is required for this action")
		}
		summary := strParam(params, "validation_summary")
		var evidence []map[string]any
		if rawEv, ok := params["validation_evidence"].([]any); ok {
			for _, item := range rawEv {
				if m, ok := item.(map[string]any); ok {
					evidence = append(evidence, m)
				}
			}
		}
		defaultSecurityCoord.mu.Lock()
		op, ok := defaultSecurityCoord.scans[scanID]
		if !ok {
			defaultSecurityCoord.mu.Unlock()
			return sdk.ToolResult{}, fmt.Errorf("Unknown security scan: %s", scanID)
		}
		updated := false
		for i := range op.Findings {
			if op.Findings[i].ID == findingID {
				op.Findings[i].ValidationStatus = valStatus
				op.Findings[i].ValidationSummary = summary
				op.Findings[i].ValidationEvidence = evidence
				updated = true
				break
			}
		}
		if !updated {
			op.Findings = append(op.Findings, SecurityFinding{
				ID:                 findingID,
				ValidationStatus:   valStatus,
				ValidationSummary:  summary,
				ValidationEvidence: evidence,
			})
			op.FindingCount = len(op.Findings)
		}
		defaultSecurityCoord.mu.Unlock()
		evJSON, _ := json.Marshal(evidence)
		return sdk.ToolResult{
			Content: fmt.Sprintf("Updated finding %s in scan %s to %s (%d evidence item(s)).", findingID, scanID, valStatus, len(evidence)),
			Details: map[string]any{
				"action":             "validate",
				"scan_id":            scanID,
				"finding_id":         findingID,
				"validation_status":  valStatus,
				"validation_summary": summary,
				"evidence_bytes":     len(evJSON),
			},
		}, nil

	case "cloud_scans", "cloud_start", "cloud_status", "cloud_pull":
		return sdk.ToolResult{}, fmt.Errorf("Codex Security cloud action %q requires openai-codex cloud authentication not available in this host", action)

	default:
		return sdk.ToolResult{}, fmt.Errorf("Unknown security_scan action: %s", action)
	}
}

func registerSecurityScanTool(e *sdk.Extension) {
	defaultOff := false
	def := schemaorder.Apply(sdk.ToolDefinition{
		Name:          "security_scan",
		Label:         "Security Scan",
		Description:   "Run OMP-native scans and explicit Codex Security cloud operations (gated by security.enabled).",
		PromptSnippet: "Run OMP-native scans and explicit Codex Security cloud operations",
		Parameters:    SecurityScanSchema(),
		Exposure:      sdk.ToolExposureCodemode,
		DefaultActive: &defaultOff,
		Execute: func(ctx sdk.Context, params map[string]any) (any, error) {
			return executeSecurityScan(ctx, params)
		},
	})
	secEnabled := func(ctx sdk.Context) bool {
		return isSecurityEnabled(ctx)
	}
	toolcmd.RegisterGatedTool("security_scan", secEnabled, func(ctx sdk.Context) sdk.ToolDefinition {
		return intent.ToolForContext(ctx, def)
	})
	toolcmd.Mountable("security_scan", secEnabled)
}
