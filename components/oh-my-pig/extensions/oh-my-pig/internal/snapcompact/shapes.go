package snapcompact

import (
	"math"
	"net/url"
	"regexp"
	"strings"
)

// upstream: packages/snapcompact/src/snapcompact.ts (Shapes, billing, budgets)

const (
	// MinConfiguredFrameSize is the renderer's 64px floor.
	MinConfiguredFrameSize = 64
	// MaxConfiguredFrameSize is the largest edge any variant renders at.
	MaxConfiguredFrameSize = 2576

	// FrameSizeLegacy is the 5x8 legacy edge.
	FrameSizeLegacy = 2576
	// MaxFramesDefault caps archive growth while staying well under wire limits.
	MaxFramesDefault = 80
	// HQEdgeFrames is the high-quality frame count at each chronological edge
	// when foveating a long archive (HQ/LQ/HQ).
	HQEdgeFrames = 3
	// FrameTokenEstimate is the conservative per-frame token estimate.
	FrameTokenEstimate = 5024
	// FrameDataBytesEstimate is the conservative per-frame base64 size estimate.
	FrameDataBytesEstimate = 170_000
	// DefaultFrameDataBytesBudget caps standing base64 frame bytes per request.
	DefaultFrameDataBytesBudget = 3_000_000
	// DefaultProviderImageBudget is the safe floor for uncataloged hosts.
	DefaultProviderImageBudget = 5

	// PreserveKey is the key under Details/PreserveData holding the Archive.
	PreserveKey = "snapcompact"
)

// Shape describes one frame's font, cell geometry, ink variant, and billing.
type Shape struct {
	Font                string `json:"font"`
	CellWidth           int    `json:"cellWidth"`
	CellHeight          int    `json:"cellHeight"`
	Stretch             *bool  `json:"stretch,omitempty"`
	Variant             string `json:"variant"`
	StopwordDim         bool   `json:"stopwordDim,omitempty"`
	Columns             int    `json:"columns,omitempty"`
	LineRepeat          int    `json:"lineRepeat"`
	FrameSize           int    `json:"frameSize"`
	FrameTokenEstimate  int    `json:"frameTokenEstimate"`
	FrameTokensVerified bool   `json:"frameTokensVerified,omitempty"`
	ImageDetail         string `json:"imageDetail,omitempty"`
}

// Geometry holds the character grid dimensions of one frame.
type Geometry struct {
	Cols     int
	Rows     int
	Capacity int
}

// ModelTarget describes the active reading model for shape/billing/budget choices.
type ModelTarget struct {
	API              string
	ID               string
	Provider         string
	ContextWindow    int
	Input            []string // e.g. ["text", "image"]
	BaseURL          string
	Transport        string
	CustomStreamHook bool
}

// SupportsImages reports whether target advertises image input capability.
func (m ModelTarget) SupportsImages() bool {
	if len(m.Input) == 0 {
		// Fall back to known vision model IDs when Input metadata isn't populated.
		return inferVisionFromID(m.ID)
	}
	for _, in := range m.Input {
		if strings.EqualFold(in, "image") {
			return true
		}
	}
	return false
}

var knownVisionIDRe = regexp.MustCompile(`(?i)(claude|gemini|gpt-4o|gpt-4\.1|gpt-5|gpt-6|codex|o3|o4|qwen.*vl|kimi|glm-4\.\d+v|pixtral|llama-4|sonnet|opus|haiku)`)

func inferVisionFromID(id string) bool {
	return id != "" && knownVisionIDRe.MatchString(id)
}

// ShapeVariants mirrors packages/snapcompact/src/snapcompact.ts SHAPE_VARIANTS.
var ShapeVariants = map[string]Shape{
	"8x8r-bw":            {Font: "8x8", CellWidth: 8, CellHeight: 8, Variant: "bw", LineRepeat: 2, FrameSize: 1568},
	"8x8r-sent":          {Font: "8x8", CellWidth: 8, CellHeight: 8, Variant: "sent", LineRepeat: 2, FrameSize: 1568},
	"8x8u-bw":            {Font: "8x8", CellWidth: 8, CellHeight: 8, Variant: "bw", LineRepeat: 1, FrameSize: 1568},
	"8x8u-sent":          {Font: "8x8", CellWidth: 8, CellHeight: 8, Variant: "sent", LineRepeat: 1, FrameSize: 1568},
	"6x6u-bw":            {Font: "8x8", CellWidth: 6, CellHeight: 6, Variant: "bw", LineRepeat: 1, FrameSize: 1568},
	"6x6u-sent":          {Font: "8x8", CellWidth: 6, CellHeight: 6, Variant: "sent", LineRepeat: 1, FrameSize: 1568},
	"5x8-bw":             {Font: "5x8", CellWidth: 5, CellHeight: 8, Variant: "bw", LineRepeat: 1, FrameSize: 2576},
	"5x8-sent":           {Font: "5x8", CellWidth: 5, CellHeight: 8, Variant: "sent", LineRepeat: 1, FrameSize: 2576},
	"6x12-dim":           {Font: "6x12", CellWidth: 6, CellHeight: 12, Variant: "bw", StopwordDim: true, LineRepeat: 1, FrameSize: 1568},
	"8x13-bw":            {Font: "8x13", CellWidth: 8, CellHeight: 13, Variant: "bw", LineRepeat: 1, FrameSize: 1568},
	"8on16-bw":           {Font: "8x13", CellWidth: 8, CellHeight: 16, Stretch: new(false), Variant: "bw", LineRepeat: 1, FrameSize: 1568},
	"8on22-bw":           {Font: "8x13", CellWidth: 8, CellHeight: 22, Stretch: new(false), Variant: "bw", LineRepeat: 1, FrameSize: 1568},
	"11on16-bw":          {Font: "8x13", CellWidth: 11, CellHeight: 16, Stretch: new(false), Variant: "bw", LineRepeat: 1, FrameSize: 1568},
	"silver16-bw":        {Font: "silver", CellWidth: 16, CellHeight: 16, Variant: "bw", LineRepeat: 1, FrameSize: 1568},
	"doc-8on16-bw":       {Font: "8x13", CellWidth: 8, CellHeight: 16, Stretch: new(false), Variant: "bw", Columns: 2, LineRepeat: 1, FrameSize: 1568},
	"doc-8on16-sent":     {Font: "8x13", CellWidth: 8, CellHeight: 16, Stretch: new(false), Variant: "sent", Columns: 2, LineRepeat: 1, FrameSize: 1568},
	"doc-8on16-sent-dim": {Font: "8x13", CellWidth: 8, CellHeight: 16, Stretch: new(false), Variant: "sent", StopwordDim: true, Columns: 2, LineRepeat: 1, FrameSize: 1568},
}

// IsShapeVariantName reports whether name is a known SHAPE_VARIANTS key.
func IsShapeVariantName(name string) bool {
	_, ok := ShapeVariants[name]
	return ok
}

type apiFamily string

const (
	familyAnthropic apiFamily = "anthropic"
	familyGoogle    apiFamily = "google"
	familyOpenAI    apiFamily = "openai"
	familyUnknown   apiFamily = "unknown"
)

func detectAPIFamily(api string) apiFamily {
	switch api {
	case "anthropic-messages", "bedrock-converse-stream":
		return familyAnthropic
	case "openai-completions", "openai-responses", "openai-codex-responses", "azure-openai-responses":
		return familyOpenAI
	case "google-generative-ai", "google-gemini-cli", "google-vertex", "google-interactions":
		return familyGoogle
	default:
		return familyUnknown
	}
}

func familyDefaultVariant(f apiFamily) string {
	switch f {
	case familyAnthropic:
		return "11on16-bw"
	case familyGoogle, familyOpenAI:
		return "8on22-bw"
	default:
		return "8on22-bw"
	}
}

var (
	reClaudeHighRes        = regexp.MustCompile(`(?i)claude.*(fable|mythos|opus[-_. ]?(4[-_.]([789]|\d{2})|[5-9]))`)
	reClaude               = regexp.MustCompile(`(?i)claude`)
	reGemini4Hydrogen      = regexp.MustCompile(`(?i)(?:^|/)gemini-4-hydrogen(?:-(?:low|medium|high|xhigh|1m)|:batch)?$`)
	reGeminiHydrogenLatest = regexp.MustCompile(`(?i)^~google/gemini-hydrogen-latest$`)
	reGemini               = regexp.MustCompile(`(?i)gemini`)
	reOpenAI               = regexp.MustCompile(`(?i)(gpt|codex)`)
	reKimi                 = regexp.MustCompile(`(?i)kimi`)
	reGLM                  = regexp.MustCompile(`(?i)glm`)
)

// IdealShape holds the eval-winning variant and optional frameSize for a model line.
type IdealShape struct {
	Variant   string
	FrameSize int
}

// IdealShapeVariant returns the eval-winning variant for modelID, matching
// packages/snapcompact/src/snapcompact.ts idealShapeVariant.
func IdealShapeVariant(modelID string) (IdealShape, bool) {
	if modelID == "" {
		return IdealShape{}, false
	}
	switch {
	case reClaudeHighRes.MatchString(modelID):
		return IdealShape{Variant: "11on16-bw", FrameSize: 1932}, true
	case reClaude.MatchString(modelID):
		return IdealShape{Variant: "11on16-bw"}, true
	case reGemini4Hydrogen.MatchString(modelID) || reGeminiHydrogenLatest.MatchString(modelID):
		return IdealShape{Variant: "8on22-bw", FrameSize: 1568}, true
	case reGemini.MatchString(modelID):
		return IdealShape{Variant: "8on22-bw", FrameSize: 2048}, true
	case reOpenAI.MatchString(modelID):
		return IdealShape{Variant: "8on22-bw"}, true
	case reKimi.MatchString(modelID):
		return IdealShape{Variant: "8on22-bw"}, true
	case reGLM.MatchString(modelID):
		return IdealShape{Variant: "8on16-bw"}, true
	default:
		return IdealShape{}, false
	}
}

// ReaderIncludesThinking reports whether an archive read by target may carry
// assistant reasoning (`¶think:`). Claude models trip the reasoning_extraction
// classifier when earlier reasoning is quoted back as input, so Claude readers
// return false (matching packages/catalog classifier-cot-extraction).
func ReaderIncludesThinking(target ModelTarget) bool {
	if reClaude.MatchString(target.ID) {
		return false
	}
	if strings.EqualFold(target.Provider, "anthropic") || strings.EqualFold(target.Provider, "gitlab-duo") {
		if target.ID == "" || reClaude.MatchString(target.ID) {
			return false
		}
	}
	return true
}

func resolveHostImageMaxEdge(target ModelTarget) int {
	if strings.EqualFold(target.Provider, "cursor") {
		if reClaude.MatchString(target.ID) || reOpenAI.MatchString(target.ID) || strings.EqualFold(target.ID, "default") {
			return 1024
		}
	}
	return 0
}

// estimateFrameTokens computes the billed-token estimate for a square frame of
// edge size under the reader's billing regime (packages/catalog image-tokenization).
func estimateFrameTokens(target ModelTarget, frameSize int) (tokens int, verified bool) {
	if frameSize <= 0 {
		return FrameTokenEstimate, false
	}
	fam := detectAPIFamily(target.API)
	switch {
	case strings.EqualFold(target.Provider, "google-ai-ultra") && target.API == "google-interactions" && isGoogleAIUltraBundledID(target.ID):
		return 1089, true
	case reGemini.MatchString(target.ID) || fam == familyGoogle:
		// Gemini 3+ bills a fixed media_resolution budget (1,120 tokens/image).
		return 1120, reGemini.MatchString(target.ID)
	case reClaudeHighRes.MatchString(target.ID):
		// Anthropic high-res: 28px patches capped at 4,784 tokens.
		patches := int(math.Ceil(float64(frameSize)/28.0)) * int(math.Ceil(float64(frameSize)/28.0))
		if patches > 4784 {
			patches = 4784
		}
		return patches, true
	case reClaude.MatchString(target.ID) || fam == familyAnthropic:
		// Standard Claude: (w*h)/750 capped at 1,568px edge (~1,600 tokens).
		edge := frameSize
		if edge > 1568 {
			edge = 1568
		}
		return int(math.Ceil(float64(edge*edge) / 750.0)), reClaude.MatchString(target.ID)
	case reOpenAI.MatchString(target.ID) || fam == familyOpenAI:
		// OpenAI 32px patches * 1.2 at detail: "original".
		patches := int(math.Ceil(float64(frameSize)/32.0)) * int(math.Ceil(float64(frameSize)/32.0))
		return int(math.Ceil(float64(patches) * 1.2)), reOpenAI.MatchString(target.ID)
	default:
		return FrameTokenEstimate, false
	}
}

// ResolveShape selects the eval-validated frame Shape for target and an optional
// explicit variant override ("auto" or "" selects automatically).
// upstream: packages/snapcompact/src/snapcompact.ts resolveShape
func ResolveShape(target ModelTarget, variant string) Shape {
	var base Shape
	if variant != "" && variant != "auto" {
		if v, ok := ShapeVariants[variant]; ok {
			base = v
		}
	}
	if base.Font == "" {
		if ideal, ok := IdealShapeVariant(target.ID); ok {
			base = ShapeVariants[ideal.Variant]
			if ideal.FrameSize > 0 {
				base.FrameSize = ideal.FrameSize
			}
		} else {
			base = ShapeVariants[familyDefaultVariant(detectAPIFamily(target.API))]
		}
	}
	if maxEdge := resolveHostImageMaxEdge(target); maxEdge > 0 && base.FrameSize > maxEdge {
		base.FrameSize = maxEdge
	}
	tokens, verified := estimateFrameTokens(target, base.FrameSize)
	base.FrameTokenEstimate = tokens
	base.FrameTokensVerified = verified
	if detectAPIFamily(target.API) == familyOpenAI {
		base.ImageDetail = "original"
	}
	return base
}

// PlannedFrameTokens mirrors packages/snapcompact/src/snapcompact.ts plannedFrameTokens.
func PlannedFrameTokens(shape Shape) int {
	if shape.FrameTokensVerified && shape.FrameTokenEstimate > 0 {
		return shape.FrameTokenEstimate
	}
	if shape.FrameTokenEstimate > FrameTokenEstimate {
		return shape.FrameTokenEstimate
	}
	return FrameTokenEstimate
}

// DenseMaxFrameSize returns the max frame edge at which the foveated middle
// still drops down to the denser 8on16-bw grid (catalog
// `snapcompact-dense-max-frame-size`). Returns 0 when unrestricted.
func DenseMaxFrameSize(target ModelTarget) int {
	if reGemini.MatchString(target.ID) || detectAPIFamily(target.API) == familyGoogle {
		return 1568
	}
	return 0
}

// DenseCompanion returns the denser low-quality companion shape for the
// foveated archive middle (HQ/LQ/HQ).
// upstream: packages/snapcompact/src/snapcompact.ts denseCompanion
func DenseCompanion(high Shape) Shape {
	if high.Columns == 2 || high.Font == "silver" {
		return high
	}
	low := ShapeVariants["8on16-bw"]
	low.FrameSize = high.FrameSize
	low.FrameTokenEstimate = high.FrameTokenEstimate
	low.FrameTokensVerified = high.FrameTokensVerified
	low.ImageDetail = high.ImageDetail
	if ComputeGeometry(low, low.FrameSize).Capacity > ComputeGeometry(high, high.FrameSize).Capacity {
		return low
	}
	return high
}

// DenseCompanionForTarget applies catalog `snapcompact-dense-max-frame-size`
// before choosing the dense middle shape.
func DenseCompanionForTarget(high Shape, target ModelTarget) Shape {
	if maxDense := DenseMaxFrameSize(target); maxDense > 0 && high.FrameSize > maxDense {
		return high
	}
	return DenseCompanion(high)
}

func isGoogleAIUltraBundledID(id string) bool {
	switch id {
	case "gemini-4-hydrogen", "gemini-4-neon", "gemini-4-carbon", "gemini-3.5-flash-lite":
		return true
	default:
		return false
	}
}

const googleAIUltraBundledHost = "generativelanguage.googleapis.com"

// isGoogleAIUltraCatalogEndpointURL mirrors packages/catalog/src/compat/catalog-endpoint.ts
// isCatalogEndpointUrl for google-ai-ultra: requires a non-empty valid HTTPS URL
// whose hostname matches the bundled host (generativelanguage.googleapis.com).
func isGoogleAIUltraCatalogEndpointURL(rawURL string) bool {
	if rawURL == "" {
		return false
	}
	parsed, err := url.Parse(rawURL)
	if err != nil {
		return false
	}
	if !strings.EqualFold(parsed.Scheme, "https") {
		return false
	}
	return strings.EqualFold(parsed.Hostname(), googleAIUltraBundledHost)
}

// isGoogleAIUltraBudgetedHost mirrors reachesBudgetedHost for google-ai-ultra
// (`catalog-endpoint-budgets #true` on `google-interactions`): allows an unset
// baseUrl or an HTTPS URL on the provider's bundled host.
// upstream: packages/ai/src/providers/anthropic-state.ts:50-55 + providers/google-ai-ultra.kdl:21-24
func isGoogleAIUltraBudgetedHost(target ModelTarget) bool {
	if !strings.EqualFold(target.Provider, "google-ai-ultra") || target.API != "google-interactions" {
		return false
	}
	return target.BaseURL == "" || isGoogleAIUltraCatalogEndpointURL(target.BaseURL)
}

// isStencilBudgetedHost reports a request that reaches Stencil Cloud itself: an unset base URL or an HTTPS
// URL on cloud.stencil.so. A custom base URL keeps the unbudgeted floor.
// upstream: packages/catalog/src/compat/rules/providers/stencil.kdl (`base-url`, `catalog-endpoint-budgets`)
func isStencilBudgetedHost(target ModelTarget) bool {
	if target.BaseURL == "" {
		return true
	}
	u, err := url.Parse(target.BaseURL)
	return err == nil && u.Scheme == "https" && strings.EqualFold(u.Hostname(), "cloud.stencil.so")
}

// isGoogleAIUltraCatalogEndpoint mirrors readerImagesReadResults's "catalog-endpoint"
// gate for google-ai-ultra (`google-interactions`): requires direct transport (no
// transport override, no custom provider stream hook) and a valid HTTPS catalog
// endpoint URL (failing closed on empty baseUrl).
// upstream: packages/snapcompact/src/snapcompact.ts:579-587 + catalog-endpoint.ts:30-43
func isGoogleAIUltraCatalogEndpoint(target ModelTarget) bool {
	if !strings.EqualFold(target.Provider, "google-ai-ultra") || target.API != "google-interactions" {
		return false
	}
	if target.Transport != "" || target.CustomStreamHook {
		return false
	}
	return isGoogleAIUltraCatalogEndpointURL(target.BaseURL)
}

// ComputeGeometry returns the character grid dimensions for shape at size.
// upstream: packages/snapcompact/src/snapcompact.ts geometry
func ComputeGeometry(shape Shape, size int) Geometry {
	if size <= 0 {
		size = shape.FrameSize
	}
	repeat := shape.LineRepeat
	if repeat < 1 {
		repeat = 1
	}
	cellW := shape.CellWidth
	if cellW < 1 {
		cellW = 8
	}
	cellH := shape.CellHeight
	if cellH < 1 {
		cellH = 16
	}
	gridCols := size / cellW
	rows := size / cellH / repeat
	if shape.Columns == 2 {
		cols := 0
		if gridCols > docGutter {
			cols = (gridCols - docGutter) / 2
		}
		return Geometry{Cols: cols, Rows: rows, Capacity: 2 * cols * rows}
	}
	return Geometry{Cols: gridCols, Rows: rows, Capacity: gridCols * rows}
}

// ProviderImageBudget returns the max images allowed per request for target.
// upstream: packages/catalog/src/compat/request-size.ts + provider KDL rules
func ProviderImageBudget(target ModelTarget) int {
	prov := strings.ToLower(target.Provider)
	switch prov {
	case "anthropic":
		if target.ContextWindow > 0 && target.ContextWindow <= 200_000 {
			return 100
		}
		return 600
	case "openai", "openai-codex":
		return 200
	case "google", "google-gemini-cli", "google-vertex":
		return 200
	case "google-ai-ultra":
		// upstream: providers/google-ai-ultra.kdl:19-24 + provider-image-budget.test.ts:268-270
		// Only direct google-interactions requests on the catalog host get 200;
		// proxies and other wire APIs keep the unbudgeted floor (DefaultProviderImageBudget = 5).
		if isGoogleAIUltraBudgetedHost(target) {
			return 200
		}
		return DefaultProviderImageBudget
	case "amazon-bedrock":
		return 90
	case "stencil":
		// upstream: providers/stencil.kdl (`catalog-endpoint-budgets #true`, `image-count-budget 90`)
		if isStencilBudgetedHost(target) {
			return 90
		}
		return DefaultProviderImageBudget
	case "github-copilot":
		return 80
	case "cursor":
		if reClaude.MatchString(target.ID) || reOpenAI.MatchString(target.ID) {
			return 20
		}
		return 60
	case "google-antigravity":
		return 60
	case "openrouter":
		return 60
	case "groq":
		return 5
	}
	switch detectAPIFamily(target.API) {
	case familyAnthropic:
		return 90
	case familyGoogle, familyOpenAI:
		return 80
	default:
		return DefaultProviderImageBudget
	}
}

// ProviderFrameBudget is the archive frame cap for target: half its image budget (at least one frame),
// never above MaxFramesDefault. Archive frames are a request's oldest images, so an archive that filled
// the budget would lose a frame to the eviction of every later screenshot, each loss rewriting the cached
// prompt from the first message. Half leaves live images the other half.
// upstream: packages/snapcompact/src/snapcompact.ts providerFrameBudget (ffcfb95ef4)
func ProviderFrameBudget(target ModelTarget) int {
	return min(max(1, ProviderImageBudget(target)/2), MaxFramesDefault)
}

// FrameDataBytesBudget returns the max standing base64 bytes for archive frames.
// upstream: packages/snapcompact/src/snapcompact.ts frameDataBytesBudget
func FrameDataBytesBudget(target ModelTarget) int {
	switch strings.ToLower(target.Provider) {
	case "anthropic":
		return 60_000_000
	case "google-ai-ultra":
		// upstream: snapcompact.ts:515-520 (half of inline-image-byte-budget 120_000_000).
		if isGoogleAIUltraBudgetedHost(target) {
			return 60_000_000
		}
		return DefaultFrameDataBytesBudget
	case "stencil":
		// upstream: providers/stencil.kdl (half of `inline-image-byte-budget 58720256`)
		if isStencilBudgetedHost(target) {
			return 29_360_128
		}
		return DefaultFrameDataBytesBudget
	case "deepseek":
		return 20_971_520
	case "devin":
		return 12_000_000
	case "factory-droid":
		return 1_750_000
	default:
		return DefaultFrameDataBytesBudget
	}
}

// MaxFramesForDataBudget estimates how many frames fit within budget base64 bytes.
// upstream: packages/snapcompact/src/snapcompact.ts maxFramesForDataBudget
func MaxFramesForDataBudget(shape Shape, budget int) int {
	if budget <= 0 {
		return 1
	}
	areaPriced := (shape.Font == "8x13" && shape.CellWidth == 8 && shape.CellHeight == 22 && shape.Variant == "bw" && shape.Columns <= 1 && !shape.StopwordDim && shape.LineRepeat <= 1) ||
		(shape.Font == "8x13" && shape.CellWidth == 11 && shape.CellHeight == 16 && shape.Variant == "bw" && shape.Columns <= 1 && !shape.StopwordDim && shape.LineRepeat <= 1)
	areaRatio := 1.0
	if areaPriced && shape.FrameSize > 0 {
		r := float64(shape.FrameSize) / 1932.0
		areaRatio = r * r
	}
	frameBytes := int(math.Ceil(float64(FrameDataBytesEstimate) * areaRatio))
	if frameBytes > FrameDataBytesEstimate {
		frameBytes = FrameDataBytesEstimate
	}
	if frameBytes < 1 {
		frameBytes = 1
	}
	n := budget / frameBytes
	if n < 1 {
		return 1
	}
	return n
}
