package skillshare

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// SkillshareError represents a registry HTTP error response (status + server error message).
// upstream: packages/coding-agent/src/skillshare/client.ts:24-32
type SkillshareError struct {
	Status  int
	Message string
}

func (e *SkillshareError) Error() string {
	return e.Message
}

// SkillSpec is a parsed `@scope/name[@range]` package specifier.
// upstream: packages/coding-agent/src/skillshare/client.ts:34-39
type SkillSpec struct {
	Scope    string
	Name     string
	Range    string
	HasRange bool
}

// ParseSkillSpec parses `@scope/name[@range]`, returning false when spec is invalid.
// upstream: packages/coding-agent/src/skillshare/client.ts:42-48
func ParseSkillSpec(spec string) (SkillSpec, bool) {
	m := SkillSpecRE.FindStringSubmatch(strings.TrimSpace(spec))
	if m == nil {
		return SkillSpec{}, false
	}
	scope, name := m[1], m[2]
	if len(name) > SkillNameMax {
		return SkillSpec{}, false
	}
	if m[3] == "" {
		return SkillSpec{Scope: scope, Name: name}, true
	}
	return SkillSpec{Scope: scope, Name: name, Range: m[3], HasRange: true}, true
}

// ClientOptions configures a Skillshare HTTP client.
type ClientOptions struct {
	RegistryURL string
	HTTPClient  *http.Client
}

// SearchOptions configures a registry search query.
type SearchOptions struct {
	Sort SkillSearchSort
	Page int
}

// Client is an HTTP client for a Skillshare registry (`skills.omp.sh`).
// upstream: packages/coding-agent/src/skillshare/client.ts:95-287
type Client struct {
	RegistryURL string
	httpClient  *http.Client
}

func normalizeRegistryURL(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	u, err := url.Parse(trimmed)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return "", fmt.Errorf("invalid skill registry URL: %s", raw)
	}
	if u.Scheme != "https" && u.Scheme != "http" {
		return "", fmt.Errorf("skill registry URL must use http or https: %s", raw)
	}
	return u.Scheme + "://" + u.Host + strings.TrimRight(u.Path, "/"), nil
}

// NewClient constructs a Client using opts.RegistryURL (defaulting to DefaultSkillsURL).
func NewClient(opts ClientOptions) (*Client, error) {
	rawURL := strings.TrimSpace(opts.RegistryURL)
	if rawURL == "" {
		rawURL = DefaultSkillsURL
	}
	normalized, err := normalizeRegistryURL(rawURL)
	if err != nil {
		return nil, err
	}
	hc := opts.HTTPClient
	if hc == nil {
		hc = &http.Client{Timeout: 15 * time.Second}
	}
	return &Client{
		RegistryURL: normalized,
		httpClient:  hc,
	}, nil
}

// Home fetches the registry home payload (`GET /api/v1/home`).
func (c *Client) Home(ctx context.Context) (*SkillHome, error) {
	var out SkillHome
	if err := c.getJSON(ctx, RouteHome, nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// Search queries the skill registry (`GET /api/v1/search`).
func (c *Client) Search(ctx context.Context, query string, opts SearchOptions) (*SkillSearchResponse, error) {
	params := url.Values{}
	params.Set("q", query)
	if opts.Sort != "" {
		params.Set("sort", string(opts.Sort))
	}
	if opts.Page > 0 {
		params.Set("page", strconv.Itoa(opts.Page))
	}
	var out SkillSearchResponse
	if err := c.getJSON(ctx, RouteSearch, params, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// Packument fetches a package's packument (`GET /api/v1/skills/@scope/name`).
func (c *Client) Packument(ctx context.Context, scope, name string) (*SkillPackument, error) {
	var out SkillPackument
	if err := c.getJSON(ctx, RoutePackument(scope, name), nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// Version fetches a specific version or dist-tag manifest.
func (c *Client) Version(ctx context.Context, scope, name, versionOrTag string) (*SkillVersionManifest, error) {
	var out SkillVersionManifest
	if err := c.getJSON(ctx, RouteVersion(scope, name, url.PathEscape(versionOrTag)), nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// Tarball downloads the `.tgz` bytes for a package version, following redirects.
func (c *Client) Tarball(ctx context.Context, scope, name, version string) ([]byte, error) {
	return c.doRequest(ctx, http.MethodGet, RouteTarball(scope, name, url.PathEscape(version)), nil, 32*1024*1024)
}

func (c *Client) getJSON(ctx context.Context, route string, query url.Values, dst any) error {
	body, err := c.doRequest(ctx, http.MethodGet, route, query, 4*1024*1024)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(body, dst); err != nil {
		return &SkillshareError{
			Status:  http.StatusOK,
			Message: fmt.Sprintf("unexpected non-JSON response from %s", c.RegistryURL),
		}
	}
	return nil
}

func (c *Client) doRequest(ctx context.Context, method, route string, query url.Values, maxBytes int64) ([]byte, error) {
	target := c.RegistryURL + route
	if len(query) > 0 {
		target += "?" + query.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, method, target, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("cannot reach skill registry %s: %w", c.RegistryURL, err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBytes+1))
	if err != nil {
		return nil, fmt.Errorf("cannot reach skill registry %s: %w", c.RegistryURL, err)
	}
	if int64(len(body)) > maxBytes {
		return nil, fmt.Errorf("response from %s exceeds %d bytes", c.RegistryURL, maxBytes)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		var errPayload struct {
			Error string `json:"error"`
		}
		if json.Unmarshal(body, &errPayload) == nil && errPayload.Error != "" {
			return nil, &SkillshareError{Status: resp.StatusCode, Message: errPayload.Error}
		}
		statusText := http.StatusText(resp.StatusCode)
		if statusText == "" {
			statusText = "request failed"
		}
		return nil, &SkillshareError{
			Status:  resp.StatusCode,
			Message: fmt.Sprintf("%d %s", resp.StatusCode, statusText),
		}
	}
	return body, nil
}

// IsNotFound reports whether err is a 404 SkillshareError.
func IsNotFound(err error) bool {
	var se *SkillshareError
	return errors.As(err, &se) && se.Status == http.StatusNotFound
}
