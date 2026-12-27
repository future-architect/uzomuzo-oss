package pypi

// Wheel-based import name resolution for PyPI packages.
//
// DDD Layer: Infrastructure
// Responsibility: Download the smallest wheel for a PyPI package and extract
// the actual Python import module names from its metadata (top_level.txt,
// RECORD, or directory listing), including the modules inside namespace
// packages. This is a last-resort fallback used when heuristic name
// guessing produces zero coupling matches.

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"slices"
	"sort"
	"strings"

	"github.com/future-architect/uzomuzo-oss/internal/common/ttlcache"
)

// maxWheelSize is the maximum wheel file size we are willing to download (5 MB).
// Wheels larger than this are skipped to avoid excessive network and memory usage.
const maxWheelSize = 5 << 20

// maxEntrySize caps the decompressed size of a single ZIP entry (1 MB).
// This prevents zip-bomb attacks where a tiny compressed entry expands to
// gigabytes of data.
const maxEntrySize = 1 << 20

// maxJSONResponseSize caps the PyPI JSON API response body (10 MB).
const maxJSONResponseSize = 10 << 20

// getImportCached returns cached import names if the TTL has not expired.
// A (nil, true) result is a valid negative-cache hit (package has no import names).
func (c *Client) getImportCached(name string) ([]string, bool) {
	return c.importCache.Get(name)
}

// setImportCache stores resolved import names in the cache.
// Stores nil slices to represent negative cache results.
func (c *Client) setImportCache(name string, names []string) {
	// Cache the names unconditionally (including nil, for negative caching).
	// ttlcache.Set is a no-op when TTL <= 0, matching old behavior.
	c.importCache.Set(name, names)
}

// wheelURL describes a single distribution file from the PyPI JSON API urls array.
type wheelURL struct {
	Filename    string `json:"filename"`
	PackageType string `json:"packagetype"`
	Size        int64  `json:"size"`
	URL         string `json:"url"`
}

// ResolveImportNames fetches the actual Python import module names for a PyPI
// package by downloading and inspecting the smallest wheel file.
//
// It returns nil, nil when the package name is empty or when no suitable wheel
// can be used to resolve import names. It may return a non-nil error for wheel
// lookup or download failures; callers should treat those as non-fatal fallback
// failures and fall back to heuristic names.
func (c *Client) ResolveImportNames(ctx context.Context, packageName string) ([]string, error) {
	n := strings.TrimSpace(packageName)
	if n == "" {
		return nil, nil
	}
	lower := strings.ToLower(n)

	// Check cache first.
	if names, ok := c.getImportCached(lower); ok {
		slog.Debug("pypi_wheel: import name cache hit", "package", lower)
		return names, nil
	}

	// Fetch the wheel URL.
	wURL, err := c.selectSmallestWheel(ctx, n)
	if err != nil {
		return nil, fmt.Errorf("pypi wheel URL lookup failed for %s: %w", n, err)
	}
	if wURL == "" {
		slog.Debug("pypi_wheel: no suitable wheel found", "package", n)
		c.setImportCache(lower, nil) // cache negative result
		return nil, nil
	}

	// Download the wheel.
	wheelData, err := c.downloadWheel(ctx, wURL)
	if err != nil {
		return nil, fmt.Errorf("pypi wheel download failed for %s: %w", n, err)
	}

	// Extract import names from the ZIP.
	names := extractImportNamesFromWheel(wheelData)
	slog.Debug("pypi_wheel: resolved import names", "package", n, "names", names)

	c.setImportCache(lower, names)
	return names, nil
}

// selectSmallestWheel fetches the PyPI JSON API and returns the URL of the
// smallest bdist_wheel distribution that fits within maxWheelSize.
func (c *Client) selectSmallestWheel(ctx context.Context, packageName string) (string, error) {
	apiURL := fmt.Sprintf("%s/pypi/%s/json", c.resolvedBaseURL(), url.PathEscape(packageName))
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, apiURL, nil)
	if err != nil {
		return "", fmt.Errorf("build request: %w", err)
	}
	req.Header.Set("User-Agent", pypiUserAgent)

	resp, err := c.http.Do(ctx, req)
	if err != nil {
		return "", fmt.Errorf("http failed: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode == http.StatusNotFound {
		slog.Debug("pypi_wheel: package not found on PyPI", "package", packageName)
		return "", nil
	}
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("http status %d", resp.StatusCode)
	}

	var raw struct {
		URLs []wheelURL `json:"urls"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxJSONResponseSize)).Decode(&raw); err != nil {
		return "", fmt.Errorf("decode failed: %w", err)
	}

	// Filter to wheels only, respecting size limit.
	var candidates []wheelURL
	for _, u := range raw.URLs {
		if u.PackageType != "bdist_wheel" {
			continue
		}
		if u.Size <= 0 || u.Size > maxWheelSize {
			continue
		}
		if u.URL == "" {
			continue
		}
		candidates = append(candidates, u)
	}
	if len(candidates) == 0 {
		return "", nil
	}

	// Pick the smallest.
	sort.Slice(candidates, func(i, j int) bool {
		return candidates[i].Size < candidates[j].Size
	})
	return candidates[0].URL, nil
}

// downloadWheel fetches the wheel file content, capped at maxWheelSize.
func (c *Client) downloadWheel(ctx context.Context, dlURL string) ([]byte, error) {
	parsed, err := url.Parse(dlURL)
	if err != nil || (parsed.Scheme != "https" && parsed.Scheme != "http") || parsed.Host == "" {
		return nil, fmt.Errorf("invalid wheel URL: %s", dlURL)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, dlURL, nil)
	if err != nil {
		return nil, fmt.Errorf("build request: %w", err)
	}
	req.Header.Set("User-Agent", pypiUserAgent)

	resp, err := c.http.Do(ctx, req)
	if err != nil {
		return nil, fmt.Errorf("http failed: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("http status %d", resp.StatusCode)
	}

	// Read with a safety cap to prevent memory exhaustion.
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxWheelSize+1))
	if err != nil {
		return nil, fmt.Errorf("read body: %w", err)
	}
	if int64(len(data)) > maxWheelSize {
		return nil, fmt.Errorf("wheel exceeds %d bytes", maxWheelSize)
	}
	return data, nil
}

// extractImportNamesFromWheel parses a wheel ZIP and extracts Python import
// module names. Resolution priority:
//  1. top_level.txt in .dist-info
//  2. RECORD in .dist-info
//  3. Directory listing (__init__.py at top level)
//
// Without names in top_level.txt, a directory that has no __init__.py is a namespace
// package other distributions may share, so the modules inside it are added as
// dotted names (e.g. "google.protobuf").
func extractImportNamesFromWheel(data []byte) []string {
	r, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		slog.Debug("pypi_wheel: invalid zip", "error", err)
		return nil
	}

	// 1. Try top_level.txt
	if names := parseTopLevelTxt(r); len(names) > 0 {
		return names
	}

	// 2. Try RECORD
	names := parseRECORD(r)
	if len(names) == 0 {
		// 3. Fallback: directories containing __init__.py at depth 1
		names = parseInitPyDirs(r)
	}
	return append(names, parseNamespaceModules(r)...)
}

// nonPackageDirs lists top-level directories that some wheels ship by accident.
// Without __init__.py they look like namespace packages, and their names are
// common in the projects diet analyzes.
var nonPackageDirs = map[string]bool{
	"benchmarks": true,
	"doc":        true,
	"docs":       true,
	"example":    true,
	"examples":   true,
	"scripts":    true,
	"test":       true,
	"tests":      true,
	"tools":      true,
}

// maxModuleDepth bounds the work per file name: a name in a hostile wheel can
// have tens of thousands of directories.
const maxModuleDepth = 32

// parseNamespaceModules returns the dotted names of the shallowest packages and
// modules inside the namespace packages of a wheel. Modules nested deeper than
// maxModuleDepth are ignored.
func parseNamespaceModules(r *zip.Reader) []string {
	packages := make(map[string]bool) // directories with an __init__ module
	for _, f := range r.File {
		if dir, base := path.Split(f.Name); pythonModuleName(base) == "__init__" {
			packages[strings.TrimSuffix(dir, "/")] = true
		}
	}

	modules := make(map[string]struct{})
	for _, f := range r.File {
		dir, base := path.Split(f.Name)
		module := pythonModuleName(base)
		parts := strings.Split(dir+module, "/")
		if module == "" || nonPackageDirs[parts[0]] {
			continue
		}
		for i := 1; i < min(len(parts), maxModuleDepth); i++ {
			if packages[strings.Join(parts[:i], "/")] {
				parts = parts[:i]
			}
		}
		if len(parts) < 2 || len(parts) > maxModuleDepth || slices.ContainsFunc(parts, func(p string) bool { return !isPyIdentifierSafe(p) }) {
			continue
		}
		modules[strings.Join(parts, ".")] = struct{}{}
	}
	return slices.Sorted(maps.Keys(modules))
}

// pythonModuleName returns the module name of a Python source or extension
// file ("_message" for "_message.abi3.so"), or "" for any other file. The name
// may not be importable ("tool.debug" for "tool.debug.py").
func pythonModuleName(base string) string {
	if name, ok := strings.CutSuffix(base, ".py"); ok {
		return name
	}
	if m := extensionModuleFile.FindStringSubmatch(base); m != nil {
		return m[1]
	}
	return ""
}

// extensionModuleFile matches the file names that CPython loads as extension
// modules. Any other .so file is a plain shared library.
var extensionModuleFile = regexp.MustCompile(`^([^.]+)\.(?:(?:cpython-[^.]+\.|abi3\.)?so|(?:cp[^.]+\.)?pyd)$`)

// parseTopLevelTxt looks for a top_level.txt file inside any .dist-info
// directory and extracts one module name per line.
func parseTopLevelTxt(r *zip.Reader) []string {
	for _, f := range r.File {
		dir, base := path.Split(f.Name)
		if base != "top_level.txt" {
			continue
		}
		if !strings.HasSuffix(dir, ".dist-info/") {
			continue
		}
		rc, err := f.Open()
		if err != nil {
			continue
		}
		data, err := io.ReadAll(io.LimitReader(rc, maxEntrySize+1))
		_ = rc.Close()
		if err != nil {
			continue
		}
		if int64(len(data)) > maxEntrySize {
			continue
		}
		var names []string
		seen := make(map[string]struct{})
		for _, line := range strings.Split(string(data), "\n") {
			name := strings.TrimSpace(line)
			if name == "" {
				continue
			}
			if !isPyIdentifierSafe(name) {
				continue
			}
			if _, ok := seen[name]; ok {
				continue
			}
			seen[name] = struct{}{}
			names = append(names, name)
		}
		return names
	}
	return nil
}

// parseRECORD extracts top-level package directories from a RECORD file
// inside .dist-info. Each line is "path,hash,size". We look for entries
// whose first path component contains __init__.py at depth 1 only.
func parseRECORD(r *zip.Reader) []string {
	for _, f := range r.File {
		dir, base := path.Split(f.Name)
		if base != "RECORD" {
			continue
		}
		if !strings.HasSuffix(dir, ".dist-info/") {
			continue
		}
		rc, err := f.Open()
		if err != nil {
			continue
		}
		data, err := io.ReadAll(io.LimitReader(rc, maxEntrySize+1))
		_ = rc.Close()
		if err != nil {
			continue
		}
		if int64(len(data)) > maxEntrySize {
			continue
		}

		pkgDirs := make(map[string]struct{})
		csvReader := csv.NewReader(bytes.NewReader(data))
		csvReader.FieldsPerRecord = -1 // variable field count
		for {
			record, csvErr := csvReader.Read()
			if csvErr != nil {
				break
			}
			if len(record) == 0 {
				continue
			}
			recPath := strings.TrimSpace(record[0])
			if recPath == "" {
				continue
			}

			parts := strings.SplitN(recPath, "/", 2)
			if len(parts) < 2 {
				// Root-level .py module (e.g., "six.py", "certifi.py").
				if strings.HasSuffix(recPath, ".py") {
					stem := strings.TrimSuffix(recPath, ".py")
					if isPyIdentifierSafe(stem) && !strings.HasPrefix(stem, "_") {
						pkgDirs[stem] = struct{}{}
					}
				}
				continue
			}
			topDir := parts[0]
			rest := parts[1]

			// Skip dist-info/data directories
			if strings.HasSuffix(topDir, ".dist-info") || strings.HasSuffix(topDir, ".data") {
				continue
			}
			// Top-level directories with __init__.py (depth 1).
			if rest == "__init__.py" {
				if isPyIdentifierSafe(topDir) {
					pkgDirs[topDir] = struct{}{}
				}
			}
		}

		if len(pkgDirs) == 0 {
			return nil
		}
		names := make([]string, 0, len(pkgDirs))
		for d := range pkgDirs {
			names = append(names, d)
		}
		sort.Strings(names) // deterministic output
		return names
	}
	return nil
}

// parseInitPyDirs scans the ZIP for directories at depth 1 that contain
// __init__.py (the classic Python package indicator).
func parseInitPyDirs(r *zip.Reader) []string {
	dirs := make(map[string]struct{})
	for _, f := range r.File {
		parts := strings.SplitN(f.Name, "/", 3)
		if len(parts) < 2 {
			continue
		}
		topDir := parts[0]
		rest := parts[1]

		// Skip metadata directories
		if strings.HasSuffix(topDir, ".dist-info") || strings.HasSuffix(topDir, ".data") {
			continue
		}
		if strings.HasPrefix(topDir, "_") {
			continue
		}
		if rest == "__init__.py" {
			if isPyIdentifierSafe(topDir) {
				dirs[topDir] = struct{}{}
			}
		}
	}
	if len(dirs) == 0 {
		return nil
	}
	names := make([]string, 0, len(dirs))
	for d := range dirs {
		names = append(names, d)
	}
	sort.Strings(names)
	return names
}

// isPyIdentifierSafe reports whether s is a valid Python identifier segment.
// Duplicated from application/diet/service.go to avoid cross-layer import.
func isPyIdentifierSafe(s string) bool {
	if s == "" {
		return false
	}
	for i, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || r == '_' {
			continue
		}
		if i > 0 && r >= '0' && r <= '9' {
			continue
		}
		return false
	}
	return true
}

// importCacheFields groups the fields added to Client for wheel import name
// caching.  The zero value is usable; caching is disabled until SetTTL is
// called on the embedded cache.
type importCacheFields struct {
	importCache ttlcache.Cache[[]string]
}
