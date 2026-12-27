// Package npmlock implements a package-lock.json parser for dependency extraction.
//
// DDD Layer: Infrastructure (external format parsing)
package npmlock

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"strings"

	"github.com/future-architect/uzomuzo-oss/internal/domain/depparser"
	"github.com/future-architect/uzomuzo-oss/internal/infrastructure/sbomgraph"
	"github.com/git-pkgs/manifests"
)

// FileName is the only file name npm uses for this lockfile.
const FileName = "package-lock.json"

// Parser implements depparser.DependencyParser for npm package-lock.json files
// with lockfileVersion 2 or 3. See ADR-0044.
type Parser struct{}

// FormatName returns the parser's display name.
func (p *Parser) FormatName() string { return FileName }

// Parse returns the registry packages in a package-lock.json as PURLs.
// Dependencies the root project declares get RelationDirect, all others
// RelationTransitive with no ViaParents. The same PURL can appear more than
// once when npm installed it at several paths. Development dependencies, local
// folders, and packages from git or a local file are left out and logged.
func (p *Parser) Parse(_ context.Context, data []byte) ([]depparser.ParsedDependency, error) {
	if err := checkFormat(data); err != nil {
		return nil, err
	}
	lock, err := manifests.Parse(FileName, data)
	if err != nil {
		return nil, fmt.Errorf("read lockfile: %w", err)
	}

	// npm can install one version twice: at the top for a devDependency the
	// project declares, and nested for a production package. Only the first copy
	// is marked direct, so collect that before dropping development copies.
	direct := make(map[string]bool)
	for _, d := range lock.Dependencies {
		if d.Direct {
			direct[d.Name+"@"+d.Version] = true
		}
	}

	var deps []depparser.ParsedDependency
	kept := make(map[string]struct{})
	dev := make(map[string]struct{})
	folders := make(map[string]struct{})
	unregistered := make(map[string]struct{})
	for _, d := range lock.Dependencies {
		id := d.Name + "@" + d.Version
		switch {
		case d.Version == "": // a link to a workspace or another local folder
			folders[d.Name] = struct{}{}
			continue
		case d.Scope == manifests.Development:
			dev[id] = struct{}{}
			continue
		case !fromRegistry(d.RegistryURL):
			unregistered[id] = struct{}{}
			continue
		}

		// Same normalization as SBOM input, so both print the same PURL.
		purl := sbomgraph.NormalizePURL(d.PURL)
		if purl == "" {
			slog.Warn("package-lock.json: skipping a package with an invalid name", "name", d.Name, "version", d.Version)
			continue
		}
		relation := depparser.RelationTransitive
		if direct[id] {
			relation = depparser.RelationDirect
		}
		kept[id] = struct{}{}
		deps = append(deps, depparser.ParsedDependency{
			PURL:      purl,
			Ecosystem: "npm",
			Name:      d.Name,
			Version:   d.Version,
			Relation:  relation,
		})
	}

	// A package that is also installed for production is evaluated, not skipped.
	for id := range kept {
		delete(dev, id)
		delete(unregistered, id)
	}
	if len(dev) > 0 {
		slog.Info("package-lock.json: development dependencies are not evaluated", "count", len(dev))
	}
	if len(folders) > 0 {
		slog.Info("package-lock.json: workspaces and linked folders are not evaluated", "count", len(folders))
	}
	if len(unregistered) > 0 {
		slog.Warn("package-lock.json: packages from git or a local file are not evaluated, because registry data may describe a different package",
			"packages", slices.Sorted(maps.Keys(unregistered)))
	}
	return deps, nil
}

// checkFormat rejects input the library would accept but read incompletely:
// truncated JSON and lockfileVersion 1, which does not mark direct dependencies.
func checkFormat(data []byte) error {
	var header struct {
		LockfileVersion int                 `json:"lockfileVersion"`
		Packages        map[string]struct{} `json:"packages"`
	}
	if err := json.Unmarshal(data, &header); err != nil {
		return fmt.Errorf("invalid lockfile JSON: %w", err)
	}
	switch header.LockfileVersion {
	case 2, 3:
	case 1:
		return errors.New("lockfileVersion 1 is not supported because it does not record which dependencies are direct; " +
			"regenerate the file with npm 7 or later: npm install --package-lock-only")
	default:
		return fmt.Errorf("lockfileVersion %d is not supported; expected 2 or 3", header.LockfileVersion)
	}
	if header.Packages == nil {
		return errors.New("the lockfile has no \"packages\" section")
	}
	return nil
}

// fromRegistry reports whether a "resolved" value can be a registry tarball.
// npm omits it for bundled packages and with omit-lockfile-registry-resolved.
// A tarball URL outside a registry looks the same as a private registry, so
// every http(s) URL counts.
func fromRegistry(resolved string) bool {
	return resolved == "" || strings.HasPrefix(resolved, "https://") || strings.HasPrefix(resolved, "http://")
}
