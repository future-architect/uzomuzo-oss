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
	"github.com/package-url/packageurl-go"
)

// FileName is the only file name this parser is used for.
const FileName = "package-lock.json"

// nodeModules is the folder npm installs packages into.
const nodeModules = "node_modules/"

// lockfile is the part of a version 2 or 3 package-lock.json this parser reads.
type lockfile struct {
	LockfileVersion int `json:"lockfileVersion"`
	// Packages is keyed by install path. "" is the root project, a path without
	// a node_modules folder is a workspace or another local folder.
	Packages map[string]entry `json:"packages"`
}

// entry is one value of "packages".
type entry struct {
	Name                 string            `json:"name"` // set when it differs from the install path
	Version              string            `json:"version"`
	Resolved             string            `json:"resolved"`
	Link                 bool              `json:"link"`
	Dev                  bool              `json:"dev"`
	Optional             bool              `json:"optional"`
	Dependencies         map[string]string `json:"dependencies"`
	DevDependencies      map[string]string `json:"devDependencies"`
	OptionalDependencies map[string]string `json:"optionalDependencies"`
	PeerDependencies     map[string]string `json:"peerDependencies"`
}

// installed is a package npm installs below a node_modules folder.
type installed struct {
	name, version, purl string
	dev                 bool
	unregistered        bool // from git, a local file or a plain URL
}

func (p *installed) id() string { return p.name + "@" + p.version }

// Parser implements depparser.DependencyParser for npm package-lock.json files
// with lockfileVersion 2 or 3. See ADR-0044.
type Parser struct{}

// FormatName returns the parser's display name.
func (p *Parser) FormatName() string { return FileName }

// Parse returns the registry packages in a package-lock.json as PURLs, one per
// name and version. Dependencies that the root project, a workspace or a linked
// folder declares get RelationDirect, all others RelationTransitive.
// Development dependencies, local folders, and packages that do not come from a
// registry are left out and logged.
func (p *Parser) Parse(ctx context.Context, data []byte) ([]depparser.ParsedDependency, error) {
	lock, err := decode(data)
	if err != nil {
		return nil, err
	}
	paths := slices.Sorted(maps.Keys(lock.Packages))
	pkgs, folders := collectInstalled(lock, paths)
	directNames, adj := resolveRelations(lock, paths, pkgs)
	viaParents := sbomgraph.ResolveViaParents(adj, directNames)

	var deps []depparser.ParsedDependency
	kept := make(map[string]struct{})
	dev := make(map[string]struct{})
	unregistered := make(map[string]struct{})
	for _, path := range paths {
		pkg, ok := pkgs[path]
		if !ok {
			continue
		}
		if pkg.dev {
			dev[pkg.id()] = struct{}{}
			continue
		}
		if pkg.unregistered {
			unregistered[pkg.id()] = struct{}{}
			continue
		}
		if _, seen := kept[pkg.id()]; seen {
			continue
		}
		kept[pkg.id()] = struct{}{}
		dep := depparser.ParsedDependency{
			PURL:      pkg.purl,
			Ecosystem: "npm",
			Name:      pkg.name,
			Version:   pkg.version,
			Relation:  depparser.RelationTransitive,
		}
		if _, ok := directNames[pkg.purl]; ok {
			dep.Relation = depparser.RelationDirect
		} else {
			dep.ViaParents = viaParents[pkg.purl]
		}
		deps = append(deps, dep)
	}

	// A version that is also installed for production is evaluated, not left out.
	for id := range kept {
		delete(dev, id)
	}
	if len(dev) > 0 {
		level := slog.LevelInfo
		if len(kept) == 0 { // an empty result must not look like a clean one
			level = slog.LevelWarn
		}
		slog.Log(ctx, level, "package-lock.json: development dependencies are not evaluated", "count", len(dev), "evaluated", len(kept))
	}
	if folders > 0 {
		slog.Info("package-lock.json: workspaces and linked folders are not evaluated themselves, only their dependencies", "count", folders)
	}
	if len(unregistered) > 0 {
		slog.Warn("package-lock.json: packages from git, a local file or a URL are not evaluated, because registry data may describe a different package",
			"packages", slices.Sorted(maps.Keys(unregistered)))
	}
	return deps, nil
}

// decode rejects every lockfile whose packages cannot be listed completely.
func decode(data []byte) (*lockfile, error) {
	// The version decides how to read the rest, so check it first.
	var header struct {
		LockfileVersion int `json:"lockfileVersion"`
	}
	if err := json.Unmarshal(data, &header); err != nil {
		return nil, fmt.Errorf("invalid lockfile JSON: %w", err)
	}
	switch header.LockfileVersion {
	case 2, 3:
	case 1:
		return nil, errors.New("lockfileVersion 1 is not supported because it does not record which dependencies are direct; " +
			"regenerate the file with npm 7 or later: npm install --package-lock-only")
	default:
		return nil, fmt.Errorf("lockfileVersion %d is not supported; expected 2 or 3", header.LockfileVersion)
	}
	var lock lockfile
	if err := json.Unmarshal(data, &lock); err != nil {
		return nil, fmt.Errorf("invalid lockfile JSON: %w", err)
	}
	if lock.Packages == nil {
		return nil, errors.New("the lockfile has no \"packages\" section")
	}
	return &lock, nil
}

// collectInstalled returns the installed packages by install path, and the
// number of local folders other than the root project.
func collectInstalled(lock *lockfile, paths []string) (map[string]*installed, int) {
	pkgs := make(map[string]*installed, len(paths))
	folders := 0
	var unreadable []string
	for _, path := range paths {
		e := lock.Packages[path]
		if !isInstallPath(path) {
			if path != "" {
				folders++
			}
			continue
		}
		if e.Link { // the folder it points to has its own entry
			continue
		}
		name := e.Name
		if name == "" {
			name = path[strings.LastIndex(path, nodeModules)+len(nodeModules):]
		}
		purl := packagePURL(name, e.Version)
		if purl == "" {
			unreadable = append(unreadable, path)
			continue
		}
		pkgs[path] = &installed{
			name:         name,
			version:      e.Version,
			purl:         purl,
			dev:          e.Dev,
			unregistered: !fromRegistry(e.Resolved),
		}
	}
	if len(unreadable) > 0 {
		slog.Warn("package-lock.json: entries without a valid name and version are not evaluated", "paths", unreadable)
	}
	return pkgs, folders
}

// resolveRelations follows the dependencies each entry declares. It returns the
// names of the direct dependencies by PURL and the PURL → []PURL graph. It also
// marks packages requested by URL, whose "resolved" value can look like a
// registry tarball.
func resolveRelations(lock *lockfile, paths []string, pkgs map[string]*installed) (map[string]string, map[string][]string) {
	directNames := make(map[string]string)
	adj := make(map[string][]string)
	missing := make(map[string]struct{})
	for _, path := range paths {
		e := lock.Packages[path]
		from, isPackage := pkgs[path]
		if !isPackage && isInstallPath(path) {
			continue // a link or an unreadable entry
		}
		for _, declared := range []map[string]string{e.Dependencies, e.DevDependencies, e.OptionalDependencies, e.PeerDependencies} {
			for name, spec := range declared {
				target, found := resolve(lock, path, name)
				if !found {
					// npm may leave out optional and peer dependencies, and what
					// they require.
					_, required := e.Dependencies[name]
					_, optional := e.OptionalDependencies[name]
					if required && !optional && !e.Dev && !e.Optional {
						missing[name+"@"+spec] = struct{}{}
					}
					continue
				}
				to, ok := pkgs[target]
				if !ok {
					continue
				}
				if !registrySpec(spec) {
					to.unregistered = true
				}
				if isPackage {
					if !from.dev {
						adj[from.purl] = append(adj[from.purl], to.purl)
					}
				} else {
					directNames[to.purl] = to.name
				}
			}
		}
	}
	if len(missing) > 0 {
		slog.Warn("package-lock.json: required packages have no entry and are not evaluated; the lockfile may be out of date",
			"packages", slices.Sorted(maps.Keys(missing)))
	}
	return directNames, adj
}

// resolve finds the install path of a dependency the way Node.js does: in the
// node_modules folder of the dependent, then in those of its parent folders.
func resolve(lock *lockfile, from, name string) (string, bool) {
	for dir := from; ; {
		candidate := nodeModules + name
		if dir != "" {
			candidate = dir + "/" + candidate
		}
		if _, ok := lock.Packages[candidate]; ok {
			return candidate, true
		}
		if dir == "" || dir == ".." || strings.HasSuffix(dir, "/..") {
			return "", false
		}
		dir = dir[:max(strings.LastIndex(dir, "/"), 0)]
	}
}

// isInstallPath reports whether path is below a node_modules folder.
func isInstallPath(path string) bool {
	return strings.HasPrefix(path, nodeModules) || strings.Contains(path, "/"+nodeModules)
}

// packagePURL returns the PURL in the form SBOM input uses, or "" when the name
// or the version is missing.
func packagePURL(name, version string) string {
	namespace, base := "", name
	if strings.HasPrefix(name, "@") {
		var ok bool
		if namespace, base, ok = strings.Cut(name, "/"); !ok || namespace == "@" {
			return ""
		}
	}
	if base == "" || strings.Contains(base, "/") || version == "" {
		return ""
	}
	return sbomgraph.NormalizePURL(packageurl.NewPackageURL("npm", namespace, base, version, nil, "").ToString())
}

// fromRegistry reports whether a "resolved" value can be a registry tarball.
// npm omits it for bundled packages and with omit-lockfile-registry-resolved.
func fromRegistry(resolved string) bool {
	return resolved == "" || strings.HasPrefix(resolved, "https://") || strings.HasPrefix(resolved, "http://")
}

// registrySpec reports whether a declared dependency names a registry package:
// a version range, a dist-tag or an npm alias. Git, file and URL forms all
// contain a slash or a colon.
func registrySpec(spec string) bool {
	return strings.HasPrefix(spec, "npm:") || !strings.ContainsAny(spec, "/:")
}
