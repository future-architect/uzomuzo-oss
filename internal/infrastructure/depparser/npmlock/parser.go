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
	"net/url"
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
	unregistered  bool // from git, a local file or a plain URL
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
func (p *Parser) Parse(_ context.Context, data []byte) ([]depparser.ParsedDependency, error) {
	lock, err := decode(data)
	if err != nil {
		return nil, err
	}
	paths := slices.Sorted(maps.Keys(lock.Packages))
	pkgs, folders := collectInstalled(lock, paths)
	directNames, adj := resolveRelations(lock, paths, pkgs)
	directPURLs, viaParents := relationsByPURL(pkgs, directNames, sbomgraph.ResolveViaParents(adj, directNames))

	var deps []depparser.ParsedDependency
	kept := make(map[string]struct{})
	dev := make(map[string]struct{})
	unregistered := make(map[string]struct{})
	for _, path := range paths {
		pkg, ok := pkgs[path]
		if !ok || pkg.purl == "" {
			continue
		}
		if pkg.unregistered {
			unregistered[pkg.id()] = struct{}{}
			continue
		}
		if pkg.dev {
			dev[pkg.id()] = struct{}{}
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
	var unreadable, broken, circular []string
	linked := make(map[string]struct{}) // folders that links lead to
	for _, path := range paths {
		target, ok := path, true
		for range paths { // a longer chain has a loop
			if !ok || !lock.Packages[target].Link {
				break
			}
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
			linked[target] = struct{}{}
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
			name:         name,
			version:      e.Version,
			purl:         packagePURL(name, e.Version),
			dev:          e.Dev,
			unregistered: !fromRegistry(e.Resolved),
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
	return pkgs, folders
}

// resolveRelations follows the dependencies each entry declares. It returns the
// names of the direct dependencies and the dependency graph, both by install
// path. It also marks packages installed from the URL a dependent asked for.
func resolveRelations(lock *lockfile, paths []string, pkgs map[string]*installed) (map[string]string, map[string][]string) {
	directNames := make(map[string]string)
	adj := make(map[string][]string)
	missing := make(map[string]struct{})
	for _, path := range paths {
		e := lock.Packages[path]
		if e.Link {
			continue
		}
		_, isPackage := pkgs[path]
		// When a name is declared more than once, npm uses the last of these.
		declared := make(map[string]string)
		for _, section := range []map[string]string{e.PeerDependencies, e.Dependencies, e.OptionalDependencies, e.DevDependencies} {
			maps.Copy(declared, section)
		}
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
			if !ok { // a local folder
				continue
			}
			if installedFromSpec(spec, lock.Packages[target].Resolved) {
				to.unregistered = true
			}
			if !isPackage {
				directNames[target] = to.name
			} else if !e.Dev {
				adj[path] = append(adj[path], target)
			}
		}
	}
	if len(missing) > 0 {
		slog.Warn("package-lock.json: required packages have no entry and are not evaluated; the lockfile may be out of date",
			"packages", slices.Sorted(maps.Keys(missing)))
	}
	return directNames, adj
}

// relationsByPURL merges the install paths of each PURL. A copy that is not from
// a registry says nothing about a registry package with the same PURL.
func relationsByPURL(pkgs map[string]*installed, directNames map[string]string, viaByPath map[string][]string) (map[string]struct{}, map[string]map[string]struct{}) {
	direct := make(map[string]struct{})
	via := make(map[string]map[string]struct{})
	for path, pkg := range pkgs {
		if pkg.unregistered {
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

// fromRegistry reports whether a "resolved" value can be a registry tarball.
// npm omits it for bundled packages and with omit-lockfile-registry-resolved.
func fromRegistry(resolved string) bool {
	return resolved == "" || strings.HasPrefix(resolved, "https://") || strings.HasPrefix(resolved, "http://")
}

// installedFromSpec reports whether a package was installed from the URL, git
// repository or file that spec names. npm may have used another dependent's spec
// or an override instead, so "resolved" decides when it is present.
func installedFromSpec(spec, resolved string) bool {
	if registrySpec(spec) {
		return false
	}
	if resolved == "" {
		return true
	}
	// Git and file specs never resolve to a tarball URL, see fromRegistry.
	want, err := url.Parse(spec)
	if err != nil || want.Scheme != "https" && want.Scheme != "http" {
		return false
	}
	// With replace-registry-host npm changes the host and drops the query.
	got, err := url.Parse(resolved)
	return err != nil || want.Path == got.Path
}

// registrySpec reports whether a declared dependency names a registry package:
// a version range, a dist-tag or an npm alias. Git, file and URL forms all
// contain a slash or a colon.
func registrySpec(spec string) bool {
	return strings.HasPrefix(spec, "npm:") || !strings.ContainsAny(spec, "/:")
}
