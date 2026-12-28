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
const nodeModules = "node_modules"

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
	Integrity            string            `json:"integrity"`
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
	name, version string
	purl          string // "" when the entry has no valid name or version
	dev           bool
	gitOrFile     bool // by "resolved"; such a package is not evaluated
	askedByURL    bool // a dependent names a URL, git or a file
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
// Development dependencies, local folders, and packages from git or a local file
// are left out and logged.
func (p *Parser) Parse(_ context.Context, data []byte) ([]depparser.ParsedDependency, error) {
	lock, err := decode(data)
	if err != nil {
		return nil, err
	}
	paths := slices.Sorted(maps.Keys(lock.Packages))
	pkgs, links, folders := collectInstalled(lock, paths)
	directNames, adj := resolveRelations(lock, paths, pkgs, links)
	directPURLs, viaParents := relationsByPURL(pkgs, directNames, sbomgraph.ResolveViaParents(adj, directNames))

	var deps []depparser.ParsedDependency
	kept := make(map[string]struct{})
	dev := make(map[string]struct{})
	gitOrFile := make(map[string]struct{})
	askedByURL := make(map[string]struct{})
	for _, path := range paths {
		pkg, ok := pkgs[path]
		if !ok || pkg.purl == "" {
			continue
		}
		if pkg.gitOrFile {
			gitOrFile[pkg.id()] = struct{}{}
			continue
		}
		if pkg.dev {
			dev[pkg.id()] = struct{}{}
			continue
		}
		if pkg.askedByURL {
			askedByURL[pkg.id()] = struct{}{}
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
		if _, ok := directPURLs[pkg.purl]; ok {
			dep.Relation = depparser.RelationDirect
		} else {
			dep.ViaParents = slices.Sorted(maps.Keys(viaParents[pkg.purl]))
		}
		deps = append(deps, dep)
	}

	// A version that is also installed for production is evaluated, not left out.
	for id := range kept {
		delete(dev, id)
	}
	if len(dev) > 0 {
		slog.Info("package-lock.json: development dependencies are not evaluated", "count", len(dev))
	}
	if folders > 0 {
		slog.Info("package-lock.json: workspaces and linked folders are not evaluated themselves, only their dependencies", "count", folders)
	}
	if len(gitOrFile) > 0 {
		slog.Warn("package-lock.json: packages from git or a local file are not evaluated, because registry data may describe a different package",
			"packages", slices.Sorted(maps.Keys(gitOrFile)))
	}
	if len(askedByURL) > 0 {
		slog.Warn("package-lock.json: packages requested from a URL, git or a file are looked up by name and version in the registry; the installed code may differ",
			"packages", slices.Sorted(maps.Keys(askedByURL)))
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
	if _, ok := lock.Packages[""]; !ok && len(lock.Packages) > 0 {
		return nil, errors.New("the lockfile has no entry for the root project (\"\" in \"packages\"), so direct dependencies are unknown; " +
			"regenerate the file: npm install --package-lock-only")
	}
	return &lock, nil
}

// collectInstalled returns the installed packages by install path, the path each
// link finally leads to, and the number of local folders other than the root
// project.
func collectInstalled(lock *lockfile, paths []string) (map[string]*installed, map[string]string, int) {
	pkgs := make(map[string]*installed, len(paths))
	links := make(map[string]string)
	folders := 0
	var unreadable, broken, circular []string
	linked := make(map[string]struct{}) // local folders whose path can look like an installed package
	for _, path := range paths {
		target, ok := path, true
		seen := make(map[string]struct{})
		for ok && lock.Packages[target].Link {
			if _, loop := seen[target]; loop {
				break
			}
			seen[target] = struct{}{}
			target = lock.Packages[target].Resolved
			_, ok = lock.Packages[target]
			ok = ok && target != ""
		}
		switch {
		case !ok:
			broken = append(broken, path)
		case lock.Packages[target].Link:
			circular = append(circular, path)
		case target != path:
			links[path] = target
			// npm records no source and no hash for a local folder. It can also omit
			// both for a package in the project's own node_modules, so evaluate those.
			if e := lock.Packages[target]; e.Resolved == "" && e.Integrity == "" && !strings.HasPrefix(target, nodeModules+"/") {
				linked[target] = struct{}{}
			}
		}
	}
	for _, path := range paths {
		e := lock.Packages[path]
		if e.Link { // the folder it points to has its own entry
			continue
		}
		name, isInstalled := installName(path)
		if _, isLinked := linked[path]; isLinked || !isInstalled {
			if path != "" {
				folders++
			}
			continue
		}
		if e.Name != "" {
			name = e.Name
		}
		pkg := &installed{
			name:      name,
			version:   e.Version,
			purl:      packagePURL(name, e.Version),
			dev:       e.Dev,
			gitOrFile: fromGitOrFile(e.Resolved),
		}
		if pkg.purl == "" {
			unreadable = append(unreadable, path)
		}
		pkgs[path] = pkg
	}
	if len(unreadable) > 0 {
		slog.Warn("package-lock.json: entries without a valid name and version are not evaluated", "paths", unreadable)
	}
	if len(broken) > 0 {
		slog.Warn("package-lock.json: linked folders have no entry, so their dependencies are not evaluated; the lockfile may be out of date", "paths", broken)
	}
	if len(circular) > 0 {
		slog.Warn("package-lock.json: links that only point to each other are ignored", "paths", circular)
	}
	return pkgs, links, folders
}

// resolveRelations follows the dependencies each entry declares. It returns the
// names of the direct dependencies and the dependency graph, both by install
// path. It also marks packages that a dependent asks for by URL, git or file.
func resolveRelations(lock *lockfile, paths []string, pkgs map[string]*installed, links map[string]string) (map[string]string, map[string][]string) {
	directNames := make(map[string]string)
	adj := make(map[string][]string)
	missing := make(map[string]struct{})
	for _, path := range paths {
		e := lock.Packages[path]
		if e.Link {
			continue
		}
		_, isPackage := pkgs[path]
		for _, declared := range []map[string]string{e.Dependencies, e.DevDependencies, e.OptionalDependencies, e.PeerDependencies} {
			for name, spec := range declared {
				target, found := resolve(lock, path, name)
				if !found {
					// npm may leave out optional and peer dependencies, and what
					// they require.
					_, required := e.Dependencies[name]
					_, optional := e.OptionalDependencies[name]
					if required && !optional && !e.Dev && !e.Optional {
						missing[name+"@"+e.Dependencies[name]] = struct{}{}
					}
					continue
				}
				if final, ok := links[target]; ok {
					target = final
				}
				to, ok := pkgs[target]
				if !ok { // a local folder
					continue
				}
				if !registrySpec(spec) {
					to.askedByURL = true
				}
				if !isPackage {
					directNames[target] = to.name
				} else if !e.Dev {
					adj[path] = append(adj[path], target)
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

// relationsByPURL merges the install paths of each PURL. A copy from git or
// a file says nothing about a registry package with the same PURL.
func relationsByPURL(pkgs map[string]*installed, directNames map[string]string, viaByPath map[string][]string) (map[string]struct{}, map[string]map[string]struct{}) {
	direct := make(map[string]struct{})
	via := make(map[string]map[string]struct{})
	for path, pkg := range pkgs {
		if pkg.gitOrFile {
			continue
		}
		if _, ok := directNames[path]; ok {
			direct[pkg.purl] = struct{}{}
		}
		for _, parent := range viaByPath[path] {
			if via[pkg.purl] == nil {
				via[pkg.purl] = make(map[string]struct{})
			}
			via[pkg.purl][parent] = struct{}{}
		}
	}
	return direct, via
}

// resolve finds the install path of a dependency the way Node.js does: in the
// node_modules folder of the dependent, then in those of its parent folders.
func resolve(lock *lockfile, from, name string) (string, bool) {
	for dir := from; ; {
		candidate := nodeModules + "/" + name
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

// installName returns the name a package is installed under, and false when path
// is not below a node_modules folder.
func installName(path string) (string, bool) {
	parts := strings.Split(path, "/")
	for i := len(parts) - 2; i >= 0; i-- { // the last part is always a name
		if parts[i] == nodeModules {
			return strings.Join(parts[i+1:], "/"), true
		}
	}
	return "", false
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

// fromGitOrFile reports whether "resolved" says that npm took a package from a
// git repository or a local file.
func fromGitOrFile(resolved string) bool {
	return strings.HasPrefix(resolved, "git") || strings.HasPrefix(resolved, "file:")
}

// registrySpec reports whether a declared dependency names a registry package:
// a version range, a dist-tag or an npm alias. Git, URL and file forms contain a
// slash or a colon, start with a dot, or end like a tarball.
func registrySpec(spec string) bool {
	if strings.HasPrefix(spec, "npm:") {
		return true
	}
	if strings.ContainsAny(spec, "/:") || strings.HasPrefix(spec, ".") {
		return false
	}
	spec = strings.ToLower(spec)
	return !strings.HasSuffix(spec, ".tgz") && !strings.HasSuffix(spec, ".tar.gz") && !strings.HasSuffix(spec, ".tar")
}
