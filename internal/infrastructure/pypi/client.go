package pypi

// Package pypi provides a minimal PyPI project metadata client used for
// explicit EOL / deprecation detection (description phrase + successor).
//
// DDD Layer: Infrastructure
// Responsibility: External HTTP call to https://pypi.org/pypi/<project>/json
// with narrow field extraction required by successor/EOL evaluator.

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/future-architect/uzomuzo-oss/internal/common"
	"github.com/future-architect/uzomuzo-oss/internal/common/ttlcache"
	domain "github.com/future-architect/uzomuzo-oss/internal/domain/analysis"
	"github.com/future-architect/uzomuzo-oss/internal/infrastructure/httpclient"
)

// pypiUserAgent is the User-Agent sent on all PyPI HTTP requests.
const pypiUserAgent = "uzomuzo-pypi-client/1.0 (+https://github.com/future-architect/uzomuzo-oss)"

// Client fetches PyPI project JSON metadata.
type Client struct {
	http    *httpclient.Client
	baseURL string

	cache        ttlcache.Cache[*ProjectInfo]
	versionCache ttlcache.Cache[*VersionInfo] // key: "name@version" (lowercased name)

	importCacheFields // wheel-based import name cache (zero value usable)
}

// NewClient returns a PyPI client with sensible HTTP defaults.
func NewClient() *Client { // nolint: revive
	hc := &http.Client{Timeout: 5 * time.Second}
	c := &Client{
		http:    httpclient.NewClient(hc, httpclient.RegistryRetryConfig()),
		baseURL: "https://pypi.org",
	}
	c.cache.SetTTL(10 * time.Minute)
	c.versionCache.SetTTL(10 * time.Minute)
	c.importCache.SetTTL(10 * time.Minute)
	return c
}

// SetHTTPClient overrides the underlying http.Client (tests).
// Uses RegistryRetryConfig so injected test clients exercise the same retry
// policy as production (DefaultRetryConfig was a prod/test parity gap).
func (c *Client) SetHTTPClient(h *http.Client) { // replaces underlying client preserving retry defaults
	if h == nil {
		return
	}
	c.http = httpclient.NewClient(h, httpclient.RegistryRetryConfig())
}

// SetRetryConfig overrides retry configuration (tests / tuning).
func (c *Client) SetRetryConfig(cfg httpclient.RetryConfig) {
	if c.http == nil {
		c.http = httpclient.NewClient(&http.Client{Timeout: 5 * time.Second}, cfg)
		return
	}
	// Rebuild new client with same underlying timeout / transport.
	underlying := c.http
	// Cannot extract original http.Client safely; create new.
	c.http = httpclient.NewClient(&http.Client{Timeout: 5 * time.Second}, cfg)
	_ = underlying // kept to clarify intent; GC handles old instance
}

// SetBaseURL overrides the base host (tests).
func (c *Client) SetBaseURL(u string) { c.baseURL = strings.TrimRight(u, "/") }

// SetCacheTTL sets the in-memory cache TTL (<=0 disables caching).
// Fans the same TTL to all caches (project, version, and wheel import names).
func (c *Client) SetCacheTTL(d time.Duration) {
	c.cache.SetTTL(d)
	c.versionCache.SetTTL(d)
	c.importCache.SetTTL(d)
}

// resolvedBaseURL returns the configured base URL or the default.
func (c *Client) resolvedBaseURL() string {
	if c.baseURL != "" {
		return c.baseURL
	}
	return "https://pypi.org"
}

// SameProject reports whether a response's project name is the project that
// was requested. Names compare under PEP 503 normalization (case-insensitive;
// runs of "-", "_" and "." are equal); an empty returned name never matches.
func SameProject(requested, returned string) bool {
	returned = strings.TrimSpace(returned)
	return returned != "" && domain.NormalizePyPIName(strings.TrimSpace(requested)) == domain.NormalizePyPIName(returned)
}

// ProjectInfo is the minimal subset of PyPI project metadata we need.
type ProjectInfo struct {
	Name string
	// FromOtherHost is true when a redirect delivered the 200 from a host other
	// than the one requested; it is cached with the result.
	FromOtherHost bool
	Summary       string
	Description   string
	Classifiers   []string
	ProjectURLs   map[string]string // e.g. "Repository" -> "https://github.com/..."
	HomePage      string

	// Version is info.version: the release PyPI presents as current. Empty when
	// PyPI omits it.
	Version string
	// Yanked is info.yanked for Version. PyPI orders non-yanked releases first
	// when choosing the release it reports, so a true here also means every
	// release of the project is yanked. See ADR-0022.
	Yanked bool
	// YankedReason mirrors info.yanked_reason. Empty when PyPI has none, which
	// happens even for yanked releases.
	YankedReason string
	// ReleasePublishedAt holds the earliest file upload time for each release.
	ReleasePublishedAt map[string]time.Time
}

// VersionInfo is the minimal subset of PyPI version-level metadata we need.
// Used for yanked-version detection during EOL evaluation and for the
// young-release marker's publish time (ADR-0031).
type VersionInfo struct {
	Name string
	// FromOtherHost is true when a redirect delivered the 200 from a host other
	// than the one requested; it is cached with the result.
	FromOtherHost bool
	Version       string
	Yanked        bool
	YankedReason  string // info.yanked_reason; optional
	// PublishedAt is the earliest valid urls[].upload_time_iso_8601; zero when none parse.
	PublishedAt time.Time
}

// GetVersion retrieves PyPI version-level metadata. Returns (info, found, err).
// On 404 -> (nil, false, nil). Other non-200 -> error.
//
// Yanked is true when info.yanked is true OR every entry in urls[] is yanked.
// Partial yanks (some distributions yanked, others not) are not considered
// project-level EOL and yield Yanked = false.
func (c *Client) GetVersion(ctx context.Context, name, version string) (*VersionInfo, bool, error) {
	n := strings.TrimSpace(name)
	v := strings.TrimSpace(version)
	if n == "" || v == "" {
		return nil, false, nil
	}
	lower := strings.ToLower(n)
	key := lower + "@" + v
	if info, ok := c.versionCache.Get(key); ok {
		slog.Debug("pypi: version cache hit", "name", lower, "version", v)
		return info, true, nil
	}
	apiURL := fmt.Sprintf("%s/pypi/%s/%s/json", c.resolvedBaseURL(), url.PathEscape(n), url.PathEscape(v))
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, apiURL, nil)
	if err != nil {
		return nil, false, fmt.Errorf("pypi version request build failed: %w", err)
	}
	req.Header.Set("User-Agent", pypiUserAgent)
	resp, err := c.http.Do(ctx, req)
	if err != nil {
		return nil, false, fmt.Errorf("pypi version http failed: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode == http.StatusNotFound {
		return nil, false, nil
	}
	if resp.StatusCode != http.StatusOK {
		return nil, false, fmt.Errorf("pypi version http status %d", resp.StatusCode)
	}
	var raw struct {
		Info struct {
			Name         string `json:"name"`
			Version      string `json:"version"`
			Yanked       bool   `json:"yanked"`
			YankedReason string `json:"yanked_reason"`
		} `json:"info"`
		URLs []struct {
			Yanked     bool   `json:"yanked"`
			UploadTime string `json:"upload_time_iso_8601"`
		} `json:"urls"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxJSONResponseSize)).Decode(&raw); err != nil {
		return nil, false, fmt.Errorf("pypi version decode failed: %w", err)
	}
	yanked := raw.Info.Yanked
	if !yanked && len(raw.URLs) > 0 {
		allYanked := true
		for _, u := range raw.URLs {
			if !u.Yanked {
				allYanked = false
				break
			}
		}
		yanked = allYanked
	}
	// A 200 whose body names no project is not an answer about the version.
	// Reporting it as found would assert "not yanked" from an empty body.
	if strings.TrimSpace(raw.Info.Name) == "" {
		return nil, false, fmt.Errorf("pypi version response for %q@%q carried no project name", n, v)
	}
	_, moved := redirectedHost(req, resp)
	info := &VersionInfo{
		FromOtherHost: moved,
		Name:          raw.Info.Name,
		Version:       raw.Info.Version,
		Yanked:        yanked,
		YankedReason:  raw.Info.YankedReason,
	}
	for _, u := range raw.URLs {
		info.PublishedAt = earlierUpload(info.PublishedAt, u.UploadTime)
	}
	c.versionCache.Set(key, info)
	return info, true, nil
}

// GetProject retrieves project info. Returns (info, found, err).
// On 404 -> (nil, false, nil). Other non-200 -> error.
func (c *Client) GetProject(ctx context.Context, name string) (*ProjectInfo, bool, error) {
	n := strings.TrimSpace(name)
	if n == "" {
		return nil, false, nil
	}
	lower := strings.ToLower(n)
	if info, ok := c.cache.Get(lower); ok {
		slog.Debug("pypi: cache hit", "name", lower)
		return info, true, nil
	}
	apiURL := fmt.Sprintf("%s/pypi/%s/json", c.resolvedBaseURL(), url.PathEscape(n))
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, apiURL, nil)
	if err != nil {
		return nil, false, fmt.Errorf("pypi request build failed: %w", err)
	}
	req.Header.Set("User-Agent", pypiUserAgent)
	resp, err := c.http.Do(ctx, req)
	if err != nil {
		return nil, false, fmt.Errorf("pypi http failed: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode == http.StatusNotFound {
		if host, moved := redirectedHost(req, resp); moved {
			return nil, false, fmt.Errorf("pypi HTTP 404 from redirected host %q", host)
		}
		return nil, false, nil
	}
	if resp.StatusCode != http.StatusOK {
		return nil, false, fmt.Errorf("pypi http status %d", resp.StatusCode)
	}
	var raw struct {
		Info struct {
			Name         string            `json:"name"`
			Summary      string            `json:"summary"`
			Description  string            `json:"description"`
			Classifiers  []string          `json:"classifiers"`
			ProjectURLs  map[string]string `json:"project_urls"`
			HomePage     string            `json:"home_page"`
			Version      string            `json:"version"`
			Yanked       bool              `json:"yanked"`
			YankedReason string            `json:"yanked_reason"`
		} `json:"info"`
		Releases map[string][]struct {
			UploadTime string `json:"upload_time_iso_8601"`
		} `json:"releases"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxJSONResponseSize)).Decode(&raw); err != nil {
		return nil, false, fmt.Errorf("pypi decode failed: %w", err)
	}
	// A 200 whose body names no project is not an answer about the project.
	// Reporting it as found would assert "nothing yanked" from an empty body.
	if strings.TrimSpace(raw.Info.Name) == "" {
		return nil, false, fmt.Errorf("pypi project response for %q carried no project name", n)
	}
	_, moved := redirectedHost(req, resp)
	info := &ProjectInfo{
		FromOtherHost:      moved,
		Name:               raw.Info.Name,
		Summary:            raw.Info.Summary,
		Description:        raw.Info.Description,
		Classifiers:        raw.Info.Classifiers,
		ProjectURLs:        raw.Info.ProjectURLs,
		HomePage:           raw.Info.HomePage,
		Version:            strings.TrimSpace(raw.Info.Version),
		Yanked:             raw.Info.Yanked,
		YankedReason:       raw.Info.YankedReason,
		ReleasePublishedAt: make(map[string]time.Time),
	}
	for version, files := range raw.Releases {
		for _, file := range files {
			info.ReleasePublishedAt[version] = earlierUpload(info.ReleasePublishedAt[version], file.UploadTime)
		}
	}
	c.cache.Set(lower, info)
	return info, true, nil
}

// earlierUpload returns the earlier of current and raw parsed as RFC 3339, or
// current when raw is not a valid time.
//
// A time that parses but cannot be written as JSON (a zone offset of 24 hours
// or more) is treated as invalid here, before it can displace a valid upload
// time of the same release and then be dropped by a later JSON-safety check.
func earlierUpload(current time.Time, raw string) time.Time {
	at, err := time.Parse(time.RFC3339Nano, raw)
	if err != nil {
		return current
	}
	if _, err := at.MarshalJSON(); err != nil {
		return current
	}
	if current.IsZero() || at.Before(current) {
		return at
	}
	return current
}

// GetRepoURL resolves a GitHub repository URL for a PyPI package by inspecting
// the project_urls and home_page fields from the PyPI JSON API.
func (c *Client) GetRepoURL(ctx context.Context, name string) (string, error) {
	info, found, err := c.GetProject(ctx, name)
	if err != nil {
		return "", fmt.Errorf("pypi GetRepoURL failed for %s: %w", name, err)
	}
	if !found || info == nil {
		return "", nil
	}
	return extractRepoURL(info), nil
}

// extractRepoURL picks the best GitHub URL from PyPI project metadata.
func extractRepoURL(info *ProjectInfo) string {
	if info == nil {
		return ""
	}

	// Priority 1: project_urls with repository-like keys
	repoKeys := []string{
		"Repository", "Source", "Source Code", "GitHub", "Code",
		"Homepage", "Home", "Project",
	}
	for _, key := range repoKeys {
		for k, v := range info.ProjectURLs {
			if !strings.EqualFold(k, key) {
				continue
			}
			if u := normalizeGitHub(v); u != "" {
				return u
			}
		}
	}

	// Priority 2: any project_url that points to a GitHub repository
	for _, v := range info.ProjectURLs {
		if u := normalizeGitHub(v); u != "" {
			return u
		}
	}

	// Priority 3: home_page field
	return normalizeGitHub(info.HomePage)
}

// normalizeGitHub trims a GitHub repository URL to https://github.com/owner/repo form.
// It returns "" unless the host satisfies common.IsGitHubHost and the path names an owner and a repository.
func normalizeGitHub(raw string) string {
	u := parseGitHubURL(raw)
	if u == nil || !common.IsGitHubHost(u.Hostname()) {
		return ""
	}
	path := strings.Trim(u.EscapedPath(), "/")
	path = strings.TrimSuffix(path, ".git")
	parts := strings.SplitN(path, "/", 3)
	if len(parts) < 2 || parts[0] == "" || parts[1] == "" {
		return ""
	}
	return "https://github.com/" + parts[0] + "/" + parts[1]
}

// parseGitHubURL parses a PyPI project URL after dropping a git+ or git:// prefix
// and defaulting a missing scheme to https. It returns nil for empty or unparsable input.
func parseGitHubURL(raw string) *url.URL {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	raw = strings.TrimPrefix(raw, "git+")
	raw = strings.TrimPrefix(raw, "git://")
	u, err := url.Parse(common.EnsureURLScheme(raw))
	if err != nil {
		return nil
	}
	return u
}

// redirectedHost reports the host name of the final request when a redirect
// took the request away from the host it was sent to. Host names compare
// without the port and ignoring case, so a redirect that only changes the port
// stays on the same host. A 404 from another host does
// not show that PyPI lacks the project (ADR-0043).
func redirectedHost(req *http.Request, resp *http.Response) (string, bool) {
	if resp == nil || resp.Request == nil || resp.Request.URL == nil || req == nil || req.URL == nil {
		return "", false
	}
	host := resp.Request.URL.Hostname()
	return host, !strings.EqualFold(host, req.URL.Hostname())
}
