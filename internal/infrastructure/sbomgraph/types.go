// Package sbomgraph provides shared CycloneDX SBOM types and utility functions
// used by both the dependency parser and the dependency graph analyzer.
package sbomgraph

import (
	"fmt"
	"log/slog"
	"maps"
	"path"
	"slices"
	"sort"
	"strings"

	"github.com/package-url/packageurl-go"
)

// MaxNestingDepth limits recursive component traversal to prevent stack overflow
// from maliciously crafted SBOMs.
const MaxNestingDepth = 100

// BOMEnvelope is the minimal CycloneDX structure needed for PURL extraction
// and dependency relation resolution.
type BOMEnvelope struct {
	Metadata     *BOMMetadata `json:"metadata"`
	Components   []Component  `json:"components"`
	Dependencies []Dependency `json:"dependencies"`
}

// BOMMetadata holds the root component identity for dependency relation resolution.
type BOMMetadata struct {
	Component *Component `json:"component"`
}

// Component represents a CycloneDX component with optional nested sub-components.
type Component struct {
	Type       string      `json:"type"`
	BOMRef     string      `json:"bom-ref"`
	Name       string      `json:"name"`
	PURL       string      `json:"purl"`
	Components []Component `json:"components"`
	Properties []Property  `json:"properties"`
}

// property returns the value of the named property, or "" when c has none.
func (c Component) property(name string) string {
	for _, p := range c.Properties {
		if p.Name == name {
			return p.Value
		}
	}
	return ""
}

// Property is a name-value pair that a generator adds to a component.
type Property struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

// Dependency represents a single entry in the CycloneDX dependencies array.
// Each entry maps a component ref to its direct dependsOn refs.
type Dependency struct {
	Ref       string   `json:"ref"`
	DependsOn []string `json:"dependsOn"`
}

// BuildRefMap walks all components recursively and builds a mapping from
// bom-ref and raw PURL to normalized PURL. This allows resolving dependency
// references regardless of whether the tool uses bom-ref or PURL as the ref key.
//
// It warns about the packages it leaves out, in one line per reason. The
// warning is here because every reader of an SBOM calls BuildRefMap once.
func BuildRefMap(bom *BOMEnvelope) map[string]string {
	c := collectRefs(bom.Components)
	if c.truncated {
		slog.Warn("max CycloneDX SBOM component nesting depth exceeded; ref map construction truncated", "maxDepth", MaxNestingDepth)
	}
	if len(c.invalidPURL) > 0 {
		slog.Warn("SBOM: components with an invalid PURL are not evaluated", "count", len(c.invalidPURL), "components", c.invalidPURL)
	}
	if len(c.noPURL) > 0 {
		slog.Warn("SBOM: library and framework components without a PURL are not evaluated", "count", len(c.noPURL), "components", c.noPURL)
	}
	if bom.Metadata != nil && bom.Metadata.Component != nil {
		reportProjectParts(bom.Metadata.Component.Components, ComponentPURLs(bom.Components))
	}
	m := c.belowInvalid
	maps.Copy(m, c.refs)
	return m
}

// maxListedParts bounds the names in the notice below: generators can list
// every package of the project's own source tree.
const maxListedParts = 10

// reportProjectParts tells the user about components nested in
// metadata.component. Generators put the project's own modules there (cdxgen)
// or its own packages (cyclonedx-gomod), often with a PURL built from a folder
// name, which can match an unrelated registry package. They are therefore not
// evaluated, unless the SBOM also lists them under components.
func reportProjectParts(parts []Component, listed map[string]struct{}) {
	var names []string
	count := 0
	var walk func(cs []Component, depth int)
	walk = func(cs []Component, depth int) {
		if depth > MaxNestingDepth {
			slog.Warn("max CycloneDX SBOM component nesting depth exceeded; metadata.component truncated", "maxDepth", MaxNestingDepth)
			return
		}
		for _, c := range cs {
			_, evaluated := listed[NormalizePURL(c.PURL)]
			if (c.PURL != "" || isNamedPackage(c)) && !evaluated {
				count++
				if len(names) < maxListedParts {
					names = append(names, c.Name)
				}
			}
			if len(c.Components) > 0 {
				walk(c.Components, depth+1)
			}
		}
	}
	walk(parts, 0)
	if count > 0 {
		slog.Info("SBOM: components inside metadata.component are taken as the project's own parts and are not evaluated", "count", count, "components", names)
	}
}

// isNamedPackage reports whether a component without a PURL is still a package.
// The other types are files, lockfiles or the project's own parts. Trivy gives
// the project a library node without a name when its manifest has none.
func isNamedPackage(c Component) bool {
	return c.Name != "" && (c.Type == "library" || c.Type == "framework")
}

// refCollector gathers the keys of the ref map while it walks the components.
type refCollector struct {
	refs map[string]string
	// belowInvalid has the keys of components below one with an invalid PURL.
	belowInvalid map[string]string
	truncated    bool

	// The names of the packages that cannot be looked up.
	invalidPURL []string
	noPURL      []string
}

func collectRefs(components []Component) *refCollector {
	r := &refCollector{refs: make(map[string]string), belowInvalid: make(map[string]string)}
	r.walk(components, r.refs, 0)
	return r
}

func (r *refCollector) walk(components []Component, into map[string]string, depth int) {
	if depth > MaxNestingDepth {
		r.truncated = true
		return
	}
	for _, c := range components {
		children := into
		switch {
		case c.PURL != "":
			if normalized := NormalizePURL(c.PURL); normalized != "" {
				if c.BOMRef != "" {
					into[c.BOMRef] = normalized
				}
				into[c.PURL] = normalized
			} else {
				r.invalidPURL = append(r.invalidPURL, fmt.Sprintf("%s (%s)", c.Name, c.PURL))
				children = r.belowInvalid
			}
		case isNamedPackage(c):
			r.noPURL = append(r.noPURL, c.Name)
		}
		if len(c.Components) > 0 {
			r.walk(c.Components, children, depth+1)
		}
	}
}

// ComponentPURLs returns the normalized PURL of every component, nested ones
// included. The ref map can lack one whose PURL is another component's bom-ref.
func ComponentPURLs(components []Component) map[string]struct{} {
	purls := make(map[string]struct{})
	var walk func(cs []Component, depth int)
	walk = func(cs []Component, depth int) {
		if depth > MaxNestingDepth {
			return // BuildRefMap warns about this
		}
		for _, c := range cs {
			if c.PURL != "" {
				if p := NormalizePURL(c.PURL); p != "" {
					purls[p] = struct{}{}
				}
			}
			walk(c.Components, depth+1)
		}
	}
	walk(components, 0)
	return purls
}

// ResolveDirectPURLs identifies which normalized PURLs are direct dependencies
// of the root component by inspecting the CycloneDX dependencies section.
// Returns nil when the SBOM lacks metadata.component, the dependencies section,
// or a resolvable root ref — callers treat nil as "no graph info available"
// and classify all dependencies as RelationUnknown.
// Returns a non-nil (possibly empty) map when the graph is present but the root
// has zero direct dependencies.
//
// When the root component has an entry in the dependencies array, its dependsOn
// list is used directly. Otherwise (common with syft directory scans where the
// root is a "file" type without a PURL), direct deps are inferred as components
// that appear as dependency refs but are never listed in any dependsOn array.
func ResolveDirectPURLs(bom *BOMEnvelope, refMap map[string]string) map[string]struct{} {
	direct, _ := ResolveDirectAndProjectPURLs(bom, refMap)
	return direct
}

// ResolveDirectAndProjectPURLs also returns the project's own packages, such as
// the root component, a module under a lockfile or a workspace member. A PURL
// can be in both sets when one lockfile's project is a dependency in another.
//
// What lies below a component with an invalid PURL is unreliable, so it only adds
// direct dependencies. A package that is direct without it stays direct, and one
// that is not the project's own without it does not become so.
func ResolveDirectAndProjectPURLs(bom *BOMEnvelope, refMap map[string]string) (direct, project map[string]struct{}) {
	direct, project = resolveRelations(bom, refMap, true)
	c := collectRefs(bom.Components)
	if len(c.invalidPURL) == 0 {
		return direct, project
	}
	reliableDirect, reliableProject := resolveRelations(bom, c.refs, false)
	maps.Copy(direct, reliableDirect)
	for _, p := range c.refs {
		if _, ok := reliableProject[p]; !ok {
			delete(project, p)
		}
	}
	return direct, project
}

// resolveRelations finds the direct dependencies and the project's own packages.
// belowInvalid also looks for the project's nodes below an invalid PURL.
func resolveRelations(bom *BOMEnvelope, refMap map[string]string, belowInvalid bool) (direct, project map[string]struct{}) {
	if bom.Metadata == nil || bom.Metadata.Component == nil || len(bom.Dependencies) == 0 {
		return nil, nil
	}

	rootRef := bom.Metadata.Component.BOMRef
	if rootRef == "" {
		rootRef = bom.Metadata.Component.PURL
	}
	if rootRef == "" {
		slog.Debug("CycloneDX metadata.component has no bom-ref or PURL; skipping relation resolution")
		return nil, nil
	}

	// Build a dependency lookup for traversal.
	depIndex := make(map[string][]string, len(bom.Dependencies))
	for _, d := range bom.Dependencies {
		depIndex[d.Ref] = d.DependsOn
	}

	// Identify PURLs that represent the project itself (not external deps).
	selfPURLs := make(map[string]struct{})
	if bom.Metadata.Component.PURL != "" {
		if p := NormalizePURL(bom.Metadata.Component.PURL); p != "" {
			selfPURLs[p] = struct{}{}
		}
	}

	nodes := findProjectNodes(bom.Components, refMap, depIndex, belowInvalid)
	project = maps.Clone(selfPURLs)
	for workspace := range nodes.cargoWorkspaces {
		for _, member := range depIndex[workspace] {
			if p, ok := refMap[member]; ok {
				project[p] = struct{}{}
			}
		}
	}

	// Extract root namespace and type for aggregator detection.
	rootNamespace := ""
	rootType := ""
	if bom.Metadata.Component.PURL != "" {
		if p, err := packageurl.FromString(bom.Metadata.Component.PURL); err == nil {
			rootNamespace = strings.ToLower(p.Namespace)
			rootType = p.Type
		}
	}

	// Try explicit root entry first.
	if rootDeps, ok := depIndex[rootRef]; ok {
		found, modules := resolveDirectRefs(rootDeps, refMap, depIndex, selfPURLs, nodes)
		maps.Copy(project, modules)
		direct := flattenAggregatorModules(found, rootNamespace, rootType, refMap, depIndex, selfPURLs)
		for p := range found {
			if _, ok := direct[p]; !ok {
				project[p] = struct{}{} // a flattened sub-module
			}
		}
		// Keep the original root's Maven flattening and direct image dependencies intact.
		if extra := mergedTrivyDeps(bom, rootRef, depIndex); len(extra) > 0 {
			additional, modules := resolveDirectRefs(extra, refMap, depIndex, selfPURLs, nodes)
			maps.Copy(direct, additional)
			maps.Copy(project, modules)
		}
		return direct, project
	}

	// Root not in dependencies array — infer direct deps as refs that are never
	// listed in any dependsOn (i.e., no other component depends on them).
	// Aggregator flattening is not applied here because this fallback targets
	// SBOM tools (syft, Trivy) that do not produce Maven aggregator patterns.
	slog.Debug("root component not in dependencies array, inferring direct deps", "ref", rootRef)
	dependedOn := make(map[string]struct{})
	for _, d := range bom.Dependencies {
		for _, ref := range d.DependsOn {
			dependedOn[ref] = struct{}{}
		}
	}
	directPURLs := make(map[string]struct{})
	for _, d := range bom.Dependencies {
		if _, isDep := dependedOn[d.Ref]; !isDep {
			if purl, ok := refMap[d.Ref]; ok {
				directPURLs[purl] = struct{}{}
			}
		}
	}
	return directPURLs, project
}

// mergedTrivyDeps returns the dependency edges of other Trivy scan roots.
func mergedTrivyDeps(bom *BOMEnvelope, rootRef string, depIndex map[string][]string) []string {
	const schema = "aquasecurity:trivy:SchemaVersion"
	roots := make(map[string]struct{})
	images := make(map[string]struct{})
	trivyRoot := bom.Metadata.Component.property(schema) != ""
	for _, c := range bom.Components {
		if c.BOMRef == "" || c.BOMRef == rootRef || c.property(schema) == "" {
			continue
		}
		// A hierarchical merge nests the scanned components under the image.
		if c.Type == "container" && strings.HasPrefix(c.PURL, "pkg:oci/") && len(c.Components) > 0 {
			images[c.BOMRef] = struct{}{}
		}
		if trivyRoot && (c.Type == "application" || c.Type == "container") {
			roots[c.BOMRef] = struct{}{}
		}
	}
	// A flat merge retains the first scan as metadata. Only independent
	// scan roots can supply additional direct dependencies.
	if len(roots) > 0 {
		for _, d := range bom.Dependencies {
			for _, ref := range d.DependsOn {
				delete(roots, ref)
			}
		}
	}
	for _, ref := range depIndex[rootRef] {
		if _, ok := images[ref]; ok {
			roots[ref] = struct{}{}
		}
	}
	var extra []string
	for ref := range roots {
		extra = append(extra, depIndex[ref]...)
	}
	return extra
}

// trivyTypeProperty holds the lockfile type on Trivy's node for a lockfile.
const trivyTypeProperty = "aquasecurity:trivy:Type"

// trivyProjectTypes are the lockfile types for which Trivy puts the project
// itself between the lockfile and its direct dependencies (the packages its
// parsers mark as root). For every other type the direct dependencies follow
// the lockfile, so a single one must not be taken for the project.
//
// yarn and pylock can go either way: without a package.json, or without an
// entry for the project, a single direct dependency looks the same as the
// project. They are read as the usual case, the project.
var trivyProjectTypes = map[string]struct{}{
	"cargo":       {},
	"dotnet-core": {},
	"gobinary":    {},
	"gomod":       {},
	"pom":         {},
	"pylock":      {},
	"rustbinary":  {},
	"uv":          {},
	"yarn":        {},
}

// trivyPkgTypeProperty holds the lockfile type on Trivy's node for a package.
const trivyPkgTypeProperty = "aquasecurity:trivy:PkgType"

// trivyLockfileType returns the lockfile type of a Trivy node, or "" for any
// other component. Converting an SBOM can drop the properties, so the file name
// stands in for a missing one.
func trivyLockfileType(c Component) string {
	if t := c.property(trivyTypeProperty); t != "" {
		return t
	}
	if c.PURL != "" || c.Type != "application" {
		return ""
	}
	name := path.Base(c.Name)
	switch name {
	case "Cargo.lock":
		return "cargo"
	case "go.mod":
		return "gomod"
	case "pom.xml":
		return "pom"
	case "uv.lock":
		return "uv"
	case "yarn.lock":
		return "yarn"
	}
	switch {
	case strings.HasSuffix(name, ".deps.json"):
		return "dotnet-core"
	case strings.HasPrefix(name, "pylock.") && strings.HasSuffix(name, ".toml"):
		return "pylock"
	}
	return ""
}

// isGoBinaryNode recognizes Trivy's node for a Go binary when the properties are
// gone. Its name is the path of the binary, but only a main module depends on
// the package that Trivy adds for the Go standard library.
func isGoBinaryNode(c Component, refMap map[string]string, depIndex map[string][]string) bool {
	children := depIndex[c.BOMRef]
	if c.PURL != "" || c.Type != "application" || len(children) != 1 || !strings.HasPrefix(refMap[children[0]], "pkg:golang/") {
		return false
	}
	return slices.ContainsFunc(depIndex[children[0]], func(ref string) bool {
		return strings.HasPrefix(refMap[ref], "pkg:golang/stdlib@")
	})
}

// projectNodes holds the refs that lead to the project's own packages.
type projectNodes struct {
	// lockfiles have the project as their child when it is the only one.
	lockfiles map[string]struct{}
	// cargoWorkspaces stand for a root Cargo.toml without a [package] section.
	// Trivy puts a package without a name or a PURL under Cargo.lock for it, and
	// only the workspace members are its children.
	cargoWorkspaces map[string]struct{}
}

// findProjectNodes looks at every nesting level, because merging SBOMs can put
// the components of each input below a new one.
func findProjectNodes(components []Component, refMap map[string]string, depIndex map[string][]string, belowInvalid bool) projectNodes {
	nodes := projectNodes{lockfiles: make(map[string]struct{}), cargoWorkspaces: make(map[string]struct{})}
	nameless := make(map[string]struct{})
	var cargoLocks []string
	var walk func(cs []Component, depth int)
	walk = func(cs []Component, depth int) {
		if depth > MaxNestingDepth {
			return // BuildRefMap warns about this
		}
		for _, c := range cs {
			if c.PURL == "" && c.Name == "" {
				nameless[c.BOMRef] = struct{}{}
			}
			if c.PURL == "" && c.property(trivyPkgTypeProperty) == "cargo" {
				nodes.cargoWorkspaces[c.BOMRef] = struct{}{}
			}
			lockfileType := trivyLockfileType(c)
			if lockfileType == "" && isGoBinaryNode(c, refMap, depIndex) {
				lockfileType = "gobinary"
			}
			if _, ok := trivyProjectTypes[lockfileType]; ok {
				nodes.lockfiles[c.BOMRef] = struct{}{}
			}
			if lockfileType == "cargo" {
				cargoLocks = append(cargoLocks, c.BOMRef)
			}
			if belowInvalid || c.PURL == "" || NormalizePURL(c.PURL) != "" {
				walk(c.Components, depth+1)
			}
		}
	}
	walk(components, 0)
	for _, lock := range cargoLocks {
		for _, child := range depIndex[lock] {
			if _, ok := nameless[child]; ok {
				nodes.cargoWorkspaces[child] = struct{}{}
			}
		}
	}
	return nodes
}

// resolveDirectRefs resolves a list of dependency refs to normalized PURLs. It
// also returns the packages it took for the project itself. It works by
// walking through "transparent" refs that represent intermediate nodes rather
// than actual dependencies. A ref is transparent if:
//   - It has no PURL (e.g., Trivy's go.mod file nodes with UUID bom-refs)
//   - Its PURL matches the project's own module (selfPURLs)
//   - It is a member of the Cargo workspace it is reached from. Elsewhere, such
//     as in another input of a merged SBOM, it is a dependency
//   - It is the sole child of one of nodes.lockfiles AND has its own children
//     (Trivy's module-self pattern where root has no PURL)
//
// This handles Trivy's SBOM structure for Go and other trivyProjectTypes:
//
//	root (UUID) → go.mod (no PURL) → module-self (own PURL, has children) → actual deps
func resolveDirectRefs(refs []string, refMap map[string]string, depIndex map[string][]string, selfPURLs map[string]struct{}, nodes projectNodes) (direct, project map[string]struct{}) {
	direct = make(map[string]struct{})
	project = make(map[string]struct{})
	// Track refs walked as transparent to prevent infinite loops on cycles,
	// but don't block refs that appear directly in the input list.
	type visit struct{ ref, workspace string }
	walkedAsTransparent := make(map[visit]struct{})

	// workspace is the ref of the Cargo workspace the walk is in, or "".
	var walk func(ref string, soleChildOfLockfile bool, workspace string)
	walk = func(ref string, soleChildOfLockfile bool, workspace string) {
		purl, hasPURL := refMap[ref]
		children := depIndex[ref]

		if hasPURL {
			_, isSelf := selfPURLs[purl]
			isMember := workspace != "" && slices.Contains(depIndex[workspace], ref)
			if isSelf || isMember {
				if _, seen := walkedAsTransparent[visit{ref, workspace}]; seen {
					return
				}
				walkedAsTransparent[visit{ref, workspace}] = struct{}{}
				for _, child := range children {
					walk(child, false, workspace)
				}
				return
			}
			// Trivy's module-self pattern:
			// go.mod (no PURL, 1 child) → module (PURL, has children) → actual deps
			if soleChildOfLockfile && len(children) > 0 {
				if _, seen := walkedAsTransparent[visit{ref, workspace}]; seen {
					return
				}
				walkedAsTransparent[visit{ref, workspace}] = struct{}{}
				project[purl] = struct{}{}
				slog.Debug("treating as module-self (sole child of a lockfile with own children)", "purl", purl)
				for _, child := range children {
					walk(child, false, workspace)
				}
				return
			}
			// Real dependency — collect it.
			direct[purl] = struct{}{}
			return
		}
		// No PURL — transparent node, walk children.
		if _, seen := walkedAsTransparent[visit{ref, workspace}]; seen {
			return
		}
		walkedAsTransparent[visit{ref, workspace}] = struct{}{}
		_, isLockfile := nodes.lockfiles[ref]
		isSole := isLockfile && len(children) == 1
		if _, ok := nodes.cargoWorkspaces[ref]; ok {
			workspace = ref
		}
		for _, child := range children {
			walk(child, isSole, workspace)
		}
	}
	for _, ref := range refs {
		walk(ref, false, "")
	}
	return direct, project
}

// flattenAggregatorModules detects Maven aggregator POM patterns where all
// "direct" dependencies share the root component's namespace (groupId) and
// each has its own dependsOn entries. In that case, these are internal
// sub-modules, not external dependencies. Their children are promoted to
// direct dependencies instead (#247).
//
// The heuristic fires only when:
//  1. rootNamespace is non-empty
//  2. ALL resolved direct PURLs share the same namespace as the root
//  3. EVERY sub-module candidate has children in depIndex (i.e., it depends
//     on something, confirming it is a module, not a leaf library)
//
// If the heuristic does not match, the original set is returned unchanged.
func flattenAggregatorModules(
	directPURLs map[string]struct{},
	rootNamespace string,
	rootType string,
	refMap map[string]string,
	depIndex map[string][]string,
	selfPURLs map[string]struct{},
) map[string]struct{} {
	if rootNamespace == "" || len(directPURLs) == 0 {
		return directPURLs
	}
	// Guard: aggregator-module flattening is a Maven-specific pattern.
	// Other ecosystems (npm scopes, PyPI namespaces) can have shared
	// namespaces without being aggregator modules.
	if rootType != "maven" {
		return directPURLs
	}

	// Check if all direct PURLs share the root's namespace and have children.
	// Build a reverse map: PURL → []ref for child lookup.
	type subModule struct {
		purl string
		refs []string // dependency refs that carry this PURL
	}
	var candidates []subModule

	purlToRefs := make(map[string][]string)
	for ref, purl := range refMap {
		purlToRefs[purl] = append(purlToRefs[purl], ref)
	}

	for dp := range directPURLs {
		parsed, err := packageurl.FromString(dp)
		if err != nil || !strings.EqualFold(parsed.Namespace, rootNamespace) {
			return directPURLs // mixed namespaces → not an aggregator
		}
		refs := purlToRefs[dp]
		hasChildren := false
		for _, ref := range refs {
			if len(depIndex[ref]) > 0 {
				hasChildren = true
				break
			}
		}
		if !hasChildren {
			return directPURLs // leaf dep with same namespace → not a sub-module
		}
		candidates = append(candidates, subModule{purl: dp, refs: refs})
	}

	// All direct deps are sub-modules. Flatten one level: collect their children.
	// Intentionally non-recursive — deeply nested aggregators are rare in practice,
	// and recursive flattening risks promoting transitive external deps to direct.
	slog.Debug("detected Maven aggregator POM, flattening sub-modules",
		"sub_module_count", len(candidates), "root_namespace", rootNamespace)

	// Build a local set of sub-module PURLs to filter out inter-module deps
	// without mutating the caller's selfPURLs map.
	subModulePURLs := make(map[string]struct{}, len(candidates))
	for _, sm := range candidates {
		subModulePURLs[sm.purl] = struct{}{}
	}

	flattened := make(map[string]struct{})
	for _, sm := range candidates {
		for _, ref := range sm.refs {
			for _, childRef := range depIndex[ref] {
				if childPURL, ok := refMap[childRef]; ok {
					if _, isSelf := selfPURLs[childPURL]; isSelf {
						continue
					}
					if _, isSub := subModulePURLs[childPURL]; isSub {
						continue
					}
					flattened[childPURL] = struct{}{}
				}
			}
		}
	}
	if len(flattened) == 0 {
		return directPURLs // safety: don't return empty if flattening found nothing
	}
	return flattened
}

// NormalizePURL parses and rebuilds a PURL, stripping qualifiers and subpath.
// Qualifiers (e.g., syft's ?package-id=, ?vcs_url=) and subpaths are removed
// so that identity comparison uses only type/namespace/name/version.
// Returns an empty string on parse error.
func NormalizePURL(raw string) string {
	parsed, err := packageurl.FromString(raw)
	if err != nil {
		slog.Debug("invalid PURL", "purl", raw, "error", err)
		return ""
	}
	return packageurl.NewPackageURL(
		parsed.Type, parsed.Namespace, parsed.Name, parsed.Version, nil, "",
	).ToString()
}

// BuildAdjacencyList builds a normalizedPURL → []normalizedPURL adjacency list
// from CycloneDX dependency entries and a ref-to-PURL map.
func BuildAdjacencyList(deps []Dependency, refMap map[string]string) map[string][]string {
	adj := make(map[string][]string)
	for _, d := range deps {
		fromPURL, ok := refMap[d.Ref]
		if !ok {
			continue
		}
		for _, toRef := range d.DependsOn {
			toPURL, ok := refMap[toRef]
			if !ok {
				continue
			}
			adj[fromPURL] = append(adj[fromPURL], toPURL)
		}
	}
	return adj
}

// ResolveViaParents maps each node reachable from a direct dependency to the
// sorted names of the direct dependencies that pull it in. A node is a PURL, or
// any other key that adj and directNames share. directNames maps every direct
// dependency to the name to report; direct dependencies have no entry in the
// result.
func ResolveViaParents(adj map[string][]string, directNames map[string]string) map[string][]string {
	via := make(map[string][]string)
	for direct, name := range directNames {
		visited := map[string]bool{direct: true}
		queue := []string{direct}
		for len(queue) > 0 {
			curr := queue[0]
			queue = queue[1:]
			for _, next := range adj[curr] {
				if visited[next] {
					continue
				}
				visited[next] = true
				if _, isDirect := directNames[next]; !isDirect {
					via[next] = append(via[next], name)
				}
				queue = append(queue, next)
			}
		}
	}
	for node := range via {
		sort.Strings(via[node])
	}
	return via
}
