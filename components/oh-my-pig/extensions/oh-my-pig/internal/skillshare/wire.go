// Package skillshare ports omp's Skillshare registry client, package installer,
// manifest/lockfile management, deterministic tar reader/writer, and learned-skill
// provenance formatting.
//
// upstream: packages/wire/src/skillshare.ts
// upstream: packages/coding-agent/src/skillshare/{client,installer,manifest,tar,pack}.ts
// upstream: packages/coding-agent/src/autolearn/managed-skills.ts
package skillshare

import (
	"fmt"
	"regexp"
)

const (
	// DefaultSkillsURL is the default Skillshare registry base URL.
	// upstream: packages/wire/src/skillshare.ts:18
	DefaultSkillsURL = "https://skills.omp.sh"

	// SkillNameMax is the maximum length of a registry skill name.
	// upstream: packages/wire/src/skillshare.ts:24
	SkillNameMax = 64

	// SkillsManifestFile is the skillshare manifest filename (`skills.json`).
	// upstream: packages/coding-agent/src/skillshare/manifest.ts:15
	SkillsManifestFile = "skills.json"

	// SkillsLockFile is the skillshare lockfile filename (`skills.lock.json`).
	// upstream: packages/coding-agent/src/skillshare/manifest.ts:16
	SkillsLockFile = "skills.lock.json"

	// SkillsLockVersion is the supported lockfile format version.
	// upstream: packages/coding-agent/src/skillshare/manifest.ts:17
	SkillsLockVersion = 1

	// StoreIntegrityFile records the verified tarball integrity inside each store directory.
	// upstream: packages/coding-agent/src/skillshare/manifest.ts:106
	StoreIntegrityFile = ".skillshare-integrity"

	// SkillsTokenEnv is the environment variable holding a registry publish token.
	// upstream: packages/wire/src/skillshare.ts:75
	SkillsTokenEnv = "SKILLS_TOKEN"
)

// SkillLimits defines publish and unpack safety limits matching the wire contract.
// upstream: packages/wire/src/skillshare.ts:29-41
var SkillLimits = struct {
	TarballBytes      int
	UnpackedBytes     int
	Files             int
	PathLength        int
	DescriptionLength int
	Keywords          int
	KeywordLength     int
	DeprecationLength int
}{
	TarballBytes:      5 * 1024 * 1024,
	UnpackedBytes:     20 * 1024 * 1024,
	Files:             1000,
	PathLength:        255,
	DescriptionLength: 1024,
	Keywords:          20,
	KeywordLength:     50,
	DeprecationLength: 500,
}

// SkillDefaultIgnores lists paths excluded when packing a skill in addition to `.skillignore`.
// upstream: packages/wire/src/skillshare.ts:44-52
var SkillDefaultIgnores = []string{
	".git",
	".DS_Store",
	"node_modules",
	"__pycache__",
	"*.pyc",
	"evals",
	".skillignore",
}

// Validation regular expressions from the wire contract and manifest.
var (
	SkillScopeRE   = regexp.MustCompile(`^[a-z0-9][a-z0-9_]{2,31}$`)
	SkillNameRE    = regexp.MustCompile(`^[a-z0-9]+(?:-[a-z0-9]+)*$`)
	SkillSpecRE    = regexp.MustCompile(`^@([a-z0-9][a-z0-9_]{2,31})/([a-z0-9]+(?:-[a-z0-9]+)*)(?:@(.+))?$`)
	SkillIDRE      = regexp.MustCompile(`^@[a-z0-9][a-z0-9_]{2,31}/[a-z0-9]+(?:-[a-z0-9]+)*$`)
	StrictSemverRE = regexp.MustCompile(`^\d+\.\d+\.\d+(?:-[0-9A-Za-z.-]+)?(?:\+[0-9A-Za-z.-]+)?$`)
	ExactSemverRE  = regexp.MustCompile(`^v?(\d+\.\d+\.\d+(?:-[0-9A-Za-z.-]+)?(?:\+[0-9A-Za-z.-]+)?)$`)
)

// Route builders matching SKILLS_ROUTES in packages/wire/src/skillshare.ts:290-323.
const (
	RouteHome   = "/api/v1/home"
	RouteSearch = "/api/v1/search"
)

func routePackage(scope, name string) string {
	return fmt.Sprintf("/api/v1/skills/@%s/%s", scope, name)
}

// RoutePackument returns the registry route for a package's packument.
func RoutePackument(scope, name string) string {
	return routePackage(scope, name)
}

// RouteVersion returns the registry route for a specific version or dist-tag manifest.
func RouteVersion(scope, name, version string) string {
	return fmt.Sprintf("%s/versions/%s", routePackage(scope, name), version)
}

// RouteTarball returns the registry route for a version's tarball.
func RouteTarball(scope, name, version string) string {
	return fmt.Sprintf("%s/versions/%s/tarball", routePackage(scope, name), version)
}

// SkillUser is the public identity of a registry account.
type SkillUser struct {
	Username string `json:"username"`
	Avatar   string `json:"avatar"`
}

// SkillReportedProvenance is optional CI/local provenance reported at publish time.
type SkillReportedProvenance struct {
	OmpVersion string `json:"ompVersion"`
	GitRemote  string `json:"gitRemote,omitempty"`
	GitCommit  string `json:"gitCommit,omitempty"`
}

// SkillVerifiedProvenance is OIDC-verified GitHub Actions provenance.
type SkillVerifiedProvenance struct {
	Kind       string `json:"kind"`
	Repository string `json:"repository"`
	Workflow   string `json:"workflow"`
	Ref        string `json:"ref"`
	SHA        string `json:"sha"`
	RunURL     string `json:"runUrl"`
}

// SkillProvenance describes the publisher and optional provenance of a version.
type SkillProvenance struct {
	Publisher SkillUser                `json:"publisher"`
	ViaToken  bool                     `json:"viaToken"`
	Reported  *SkillReportedProvenance `json:"reported,omitempty"`
	Verified  *SkillVerifiedProvenance `json:"verified,omitempty"`
}

// SkillFile describes one file inside a published skill version.
type SkillFile struct {
	Path       string `json:"path"`
	Size       int64  `json:"size"`
	SHA256     string `json:"sha256"`
	Executable bool   `json:"executable"`
}

// SkillVersionSummary represents one version entry inside a packument.
type SkillVersionSummary struct {
	Version      string    `json:"version"`
	PublishedAt  int64     `json:"publishedAt"`
	Publisher    SkillUser `json:"publisher"`
	Integrity    string    `json:"integrity"`
	Size         int64     `json:"size"`
	UnpackedSize int64     `json:"unpackedSize"`
	FileCount    int       `json:"fileCount"`
	HasScripts   bool      `json:"hasScripts"`
	Yanked       bool      `json:"yanked"`
	Deprecated   string    `json:"deprecated,omitempty"`
}

// SkillDownloads holds weekly/total download statistics.
type SkillDownloads struct {
	Weekly int     `json:"weekly"`
	Total  int     `json:"total"`
	Daily  [][]any `json:"daily,omitempty"`
}

// SkillPackument is the metadata document returned by GET /api/v1/skills/@scope/name.
type SkillPackument struct {
	Scope       string                         `json:"scope"`
	Name        string                         `json:"name"`
	Description string                         `json:"description"`
	Keywords    []string                       `json:"keywords"`
	License     string                         `json:"license,omitempty"`
	Repository  string                         `json:"repository,omitempty"`
	Homepage    string                         `json:"homepage,omitempty"`
	Owners      []SkillUser                    `json:"owners"`
	DistTags    map[string]string              `json:"distTags"`
	Versions    map[string]SkillVersionSummary `json:"versions"`
	CreatedAt   int64                          `json:"createdAt"`
	UpdatedAt   int64                          `json:"updatedAt"`
	Downloads   SkillDownloads                 `json:"downloads"`
	CanManage   bool                           `json:"canManage"`
}

// SkillVersionManifest is the full manifest returned by GET /api/v1/skills/@scope/name/versions/:version.
type SkillVersionManifest struct {
	SkillVersionSummary
	Scope         string            `json:"scope"`
	Name          string            `json:"name"`
	Description   string            `json:"description"`
	License       string            `json:"license,omitempty"`
	Compatibility string            `json:"compatibility,omitempty"`
	AllowedTools  string            `json:"allowedTools,omitempty"`
	Metadata      map[string]string `json:"metadata"`
	Keywords      []string          `json:"keywords"`
	Repository    string            `json:"repository,omitempty"`
	Homepage      string            `json:"homepage,omitempty"`
	Files         []SkillFile       `json:"files"`
	ReadmePath    string            `json:"readmePath"`
	Provenance    SkillProvenance   `json:"provenance"`
}

// SkillSearchHit represents one search hit returned by GET /api/v1/search.
type SkillSearchHit struct {
	Scope           string    `json:"scope"`
	Name            string    `json:"name"`
	Description     string    `json:"description"`
	Keywords        []string  `json:"keywords"`
	Version         string    `json:"version"`
	Publisher       SkillUser `json:"publisher"`
	UpdatedAt       int64     `json:"updatedAt"`
	WeeklyDownloads int       `json:"weeklyDownloads"`
	Deprecated      string    `json:"deprecated,omitempty"`
}

// SkillSearchSort selects the search ordering.
type SkillSearchSort string

const (
	SortRelevance SkillSearchSort = "relevance"
	SortDownloads SkillSearchSort = "downloads"
	SortRecent    SkillSearchSort = "recent"
)

// SkillSearchResponse is returned by GET /api/v1/search.
type SkillSearchResponse struct {
	Total   int              `json:"total"`
	Page    int              `json:"page"`
	PerPage int              `json:"perPage"`
	Hits    []SkillSearchHit `json:"hits"`
}

// SkillHome is returned by GET /api/v1/home.
type SkillHome struct {
	Stats struct {
		Packages        int `json:"packages"`
		Versions        int `json:"versions"`
		Publishers      int `json:"publishers"`
		WeeklyDownloads int `json:"weeklyDownloads"`
	} `json:"stats"`
	Recent   []SkillSearchHit `json:"recent"`
	Popular  []SkillSearchHit `json:"popular"`
	Trending []SkillSearchHit `json:"trending"`
	Keywords [][]any          `json:"keywords"`
}
