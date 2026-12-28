package cyclonedx_test

import (
	"context"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/future-architect/uzomuzo-oss/internal/domain/depparser"
	"github.com/future-architect/uzomuzo-oss/internal/infrastructure/depparser/cyclonedx"
)

func readTestData(t *testing.T, name string) []byte {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatalf("failed to read testdata/%s: %v", name, err)
	}
	return data
}

func TestParser_Parse_Minimal(t *testing.T) {
	p := &cyclonedx.Parser{}
	deps, err := p.Parse(context.Background(), readTestData(t, "minimal.json"))
	if err != nil {
		t.Fatalf("Parse() error = %v", err)
	}
	if len(deps) != 3 {
		t.Fatalf("got %d deps, want 3", len(deps))
	}

	// Verify first dep
	if deps[0].PURL != "pkg:npm/express@4.18.2" {
		t.Errorf("deps[0].PURL = %q, want %q", deps[0].PURL, "pkg:npm/express@4.18.2")
	}
	if deps[0].Ecosystem != "npm" {
		t.Errorf("deps[0].Ecosystem = %q, want %q", deps[0].Ecosystem, "npm")
	}
	if deps[0].Name != "express" {
		t.Errorf("deps[0].Name = %q, want %q", deps[0].Name, "express")
	}

	// Verify Go dep has namespace in name
	if deps[1].Name != "github.com/gin-gonic/gin" {
		t.Errorf("deps[1].Name = %q, want %q", deps[1].Name, "github.com/gin-gonic/gin")
	}
	if deps[1].Ecosystem != "golang" {
		t.Errorf("deps[1].Ecosystem = %q, want %q", deps[1].Ecosystem, "golang")
	}
}

func TestParser_Parse_Nested(t *testing.T) {
	p := &cyclonedx.Parser{}
	deps, err := p.Parse(context.Background(), readTestData(t, "nested.json"))
	if err != nil {
		t.Fatalf("Parse() error = %v", err)
	}
	if len(deps) != 2 {
		t.Fatalf("got %d deps, want 2 (parent + nested child)", len(deps))
	}
	if deps[1].Name != "body-parser" {
		t.Errorf("nested dep name = %q, want %q", deps[1].Name, "body-parser")
	}
}

func TestParser_Parse_QualifiersStripped(t *testing.T) {
	p := &cyclonedx.Parser{}
	deps, err := p.Parse(context.Background(), readTestData(t, "with_qualifiers.json"))
	if err != nil {
		t.Fatalf("Parse() error = %v", err)
	}
	if len(deps) != 1 {
		t.Fatalf("got %d deps, want 1", len(deps))
	}
	// Qualifiers should be stripped
	want := "pkg:golang/github.com/gin-gonic/gin@v1.10.0"
	if deps[0].PURL != want {
		t.Errorf("PURL = %q, want %q (qualifiers should be stripped)", deps[0].PURL, want)
	}
}

func TestParser_Parse_Empty(t *testing.T) {
	p := &cyclonedx.Parser{}
	deps, err := p.Parse(context.Background(), readTestData(t, "empty.json"))
	if err != nil {
		t.Fatalf("Parse() error = %v", err)
	}
	if len(deps) != 0 {
		t.Errorf("got %d deps, want 0", len(deps))
	}
}

func TestParser_Parse_NoPURL(t *testing.T) {
	p := &cyclonedx.Parser{}
	deps, err := p.Parse(context.Background(), readTestData(t, "no_purl.json"))
	if err != nil {
		t.Fatalf("Parse() error = %v", err)
	}
	if len(deps) != 1 {
		t.Fatalf("got %d deps, want 1 (component without purl skipped)", len(deps))
	}
	if deps[0].Name != "express" {
		t.Errorf("dep name = %q, want %q", deps[0].Name, "express")
	}
}

func TestParser_Parse_Duplicates(t *testing.T) {
	p := &cyclonedx.Parser{}
	deps, err := p.Parse(context.Background(), readTestData(t, "duplicates.json"))
	if err != nil {
		t.Fatalf("Parse() error = %v", err)
	}
	if len(deps) != 1 {
		t.Errorf("got %d deps, want 1 (duplicates should be deduped)", len(deps))
	}
}

func TestParser_Parse_InvalidJSON(t *testing.T) {
	p := &cyclonedx.Parser{}
	_, err := p.Parse(context.Background(), []byte("not json"))
	if err == nil {
		t.Error("Parse() expected error for invalid JSON, got nil")
	}
}

func TestParser_Parse_MinimalRelationUnknown(t *testing.T) {
	p := &cyclonedx.Parser{}
	deps, err := p.Parse(context.Background(), readTestData(t, "minimal.json"))
	if err != nil {
		t.Fatalf("Parse() error = %v", err)
	}
	for i, d := range deps {
		if d.Relation != depparser.RelationUnknown {
			t.Errorf("deps[%d].Relation = %v, want RelationUnknown", i, d.Relation)
		}
	}
}

func TestParser_Parse_WithDependencies_BOMRef(t *testing.T) {
	p := &cyclonedx.Parser{}
	deps, err := p.Parse(context.Background(), readTestData(t, "with_dependencies.json"))
	if err != nil {
		t.Fatalf("Parse() error = %v", err)
	}
	if len(deps) != 3 {
		t.Fatalf("got %d deps, want 3", len(deps))
	}

	relations := make(map[string]depparser.DependencyRelation, len(deps))
	viaParents := make(map[string][]string, len(deps))
	for _, d := range deps {
		relations[d.PURL] = d.Relation
		viaParents[d.PURL] = d.ViaParents
	}

	if r := relations["pkg:npm/express@4.18.2"]; r != depparser.RelationDirect {
		t.Errorf("express relation = %v, want RelationDirect", r)
	}
	if r := relations["pkg:npm/lodash@4.17.21"]; r != depparser.RelationDirect {
		t.Errorf("lodash relation = %v, want RelationDirect", r)
	}
	if r := relations["pkg:npm/body-parser@1.20.0"]; r != depparser.RelationTransitive {
		t.Errorf("body-parser relation = %v, want RelationTransitive", r)
	}

	if len(viaParents["pkg:npm/express@4.18.2"]) != 0 {
		t.Errorf("express ViaParents = %v, want empty", viaParents["pkg:npm/express@4.18.2"])
	}
	bp := viaParents["pkg:npm/body-parser@1.20.0"]
	if len(bp) != 1 || bp[0] != "express" {
		t.Errorf("body-parser ViaParents = %v, want [express]", bp)
	}
}

func TestParser_Parse_WithDependencies_PURLRef(t *testing.T) {
	p := &cyclonedx.Parser{}
	deps, err := p.Parse(context.Background(), readTestData(t, "with_dependencies_purl_ref.json"))
	if err != nil {
		t.Fatalf("Parse() error = %v", err)
	}
	if len(deps) != 2 {
		t.Fatalf("got %d deps, want 2", len(deps))
	}

	relations := make(map[string]depparser.DependencyRelation, len(deps))
	for _, d := range deps {
		relations[d.PURL] = d.Relation
	}

	if r := relations["pkg:npm/express@4.18.2"]; r != depparser.RelationDirect {
		t.Errorf("express relation = %v, want RelationDirect", r)
	}
	if r := relations["pkg:npm/body-parser@1.20.0"]; r != depparser.RelationTransitive {
		t.Errorf("body-parser relation = %v, want RelationTransitive", r)
	}
}

func TestParser_Parse_WithDependencies_MultiVia(t *testing.T) {
	p := &cyclonedx.Parser{}
	deps, err := p.Parse(context.Background(), readTestData(t, "with_dependencies_multi_via.json"))
	if err != nil {
		t.Fatalf("Parse() error = %v", err)
	}
	if len(deps) != 3 {
		t.Fatalf("got %d deps, want 3", len(deps))
	}

	var debugDep *depparser.ParsedDependency
	for i := range deps {
		if deps[i].Name == "debug" {
			debugDep = &deps[i]
			break
		}
	}
	if debugDep == nil {
		t.Fatal("debug dep not found")
	}
	if debugDep.Relation != depparser.RelationTransitive {
		t.Errorf("debug relation = %v, want RelationTransitive", debugDep.Relation)
	}
	if len(debugDep.ViaParents) != 2 {
		t.Fatalf("debug ViaParents len = %d, want 2", len(debugDep.ViaParents))
	}
	if debugDep.ViaParents[0] != "axios" || debugDep.ViaParents[1] != "express" {
		t.Errorf("debug ViaParents = %v, want [axios express]", debugDep.ViaParents)
	}
}

func TestParser_Parse_WithDependencies_DeepChain(t *testing.T) {
	// express → body-parser → raw-body → bytes (3 levels of transitive)
	p := &cyclonedx.Parser{}
	deps, err := p.Parse(context.Background(), readTestData(t, "with_dependencies_deep_chain.json"))
	if err != nil {
		t.Fatalf("Parse() error = %v", err)
	}
	if len(deps) != 4 {
		t.Fatalf("got %d deps, want 4", len(deps))
	}

	relations := make(map[string]depparser.DependencyRelation, len(deps))
	viaParents := make(map[string][]string, len(deps))
	for _, d := range deps {
		relations[d.PURL] = d.Relation
		viaParents[d.PURL] = d.ViaParents
	}

	// Only express is direct.
	if r := relations["pkg:npm/express@4.18.2"]; r != depparser.RelationDirect {
		t.Errorf("express relation = %v, want RelationDirect", r)
	}
	// All others are transitive.
	for _, purl := range []string{
		"pkg:npm/body-parser@1.20.0",
		"pkg:npm/raw-body@2.5.1",
		"pkg:npm/bytes@3.1.2",
	} {
		if r := relations[purl]; r != depparser.RelationTransitive {
			t.Errorf("%s relation = %v, want RelationTransitive", purl, r)
		}
	}

	// All transitive deps trace back to express.
	for _, purl := range []string{
		"pkg:npm/body-parser@1.20.0",
		"pkg:npm/raw-body@2.5.1",
		"pkg:npm/bytes@3.1.2",
	} {
		via := viaParents[purl]
		if len(via) != 1 || via[0] != "express" {
			t.Errorf("%s ViaParents = %v, want [express]", purl, via)
		}
	}
}

func TestParser_Parse_WithDependencies_Cycle(t *testing.T) {
	// lib-a → lib-b → lib-c → lib-a (cycle). Must not hang or panic.
	p := &cyclonedx.Parser{}
	deps, err := p.Parse(context.Background(), readTestData(t, "with_dependencies_cycle.json"))
	if err != nil {
		t.Fatalf("Parse() error = %v", err)
	}
	if len(deps) != 3 {
		t.Fatalf("got %d deps, want 3", len(deps))
	}

	relations := make(map[string]depparser.DependencyRelation, len(deps))
	for _, d := range deps {
		relations[d.PURL] = d.Relation
	}

	// lib-a is the only direct dep.
	if r := relations["pkg:npm/lib-a@1.0.0"]; r != depparser.RelationDirect {
		t.Errorf("lib-a relation = %v, want RelationDirect", r)
	}
	if r := relations["pkg:npm/lib-b@2.0.0"]; r != depparser.RelationTransitive {
		t.Errorf("lib-b relation = %v, want RelationTransitive", r)
	}
	if r := relations["pkg:npm/lib-c@3.0.0"]; r != depparser.RelationTransitive {
		t.Errorf("lib-c relation = %v, want RelationTransitive", r)
	}
}

func TestParser_Parse_WithDependencies_BrokenRef(t *testing.T) {
	// dependsOn contains refs that don't exist in components.
	// Must not panic; unresolvable refs are silently skipped.
	p := &cyclonedx.Parser{}
	deps, err := p.Parse(context.Background(), readTestData(t, "with_dependencies_broken_ref.json"))
	if err != nil {
		t.Fatalf("Parse() error = %v", err)
	}
	if len(deps) != 2 {
		t.Fatalf("got %d deps, want 2", len(deps))
	}

	relations := make(map[string]depparser.DependencyRelation, len(deps))
	for _, d := range deps {
		relations[d.PURL] = d.Relation
	}

	// express is direct (ghost-ref in root's dependsOn is ignored).
	if r := relations["pkg:npm/express@4.18.2"]; r != depparser.RelationDirect {
		t.Errorf("express relation = %v, want RelationDirect", r)
	}
	// lodash is not in root's dependsOn, so transitive.
	if r := relations["pkg:npm/lodash@4.17.21"]; r != depparser.RelationTransitive {
		t.Errorf("lodash relation = %v, want RelationTransitive", r)
	}
}

func TestParser_Parse_WithDependencies_NoRootInDeps(t *testing.T) {
	// metadata.component exists but root ref is not in dependencies section.
	// Direct deps are inferred as refs not listed in any dependsOn array:
	//   express → not in any dependsOn → direct
	//   lodash  → in express's dependsOn → transitive
	p := &cyclonedx.Parser{}
	deps, err := p.Parse(context.Background(), readTestData(t, "with_dependencies_no_root.json"))
	if err != nil {
		t.Fatalf("Parse() error = %v", err)
	}
	if len(deps) != 2 {
		t.Fatalf("got %d deps, want 2", len(deps))
	}

	want := map[string]depparser.DependencyRelation{
		"pkg:npm/express@4.18.2": depparser.RelationDirect,
		"pkg:npm/lodash@4.17.21": depparser.RelationTransitive,
	}
	for _, d := range deps {
		if expected, ok := want[d.PURL]; ok {
			if d.Relation != expected {
				t.Errorf("%s relation = %v, want %v", d.PURL, d.Relation, expected)
			}
		}
	}
}

func TestParser_Parse_WithDependencies_AllDirect(t *testing.T) {
	// Root depends on all 3 components directly. No transitive deps.
	p := &cyclonedx.Parser{}
	deps, err := p.Parse(context.Background(), readTestData(t, "with_dependencies_all_direct.json"))
	if err != nil {
		t.Fatalf("Parse() error = %v", err)
	}
	if len(deps) != 3 {
		t.Fatalf("got %d deps, want 3", len(deps))
	}

	for _, d := range deps {
		if d.Relation != depparser.RelationDirect {
			t.Errorf("%s relation = %v, want RelationDirect", d.PURL, d.Relation)
		}
		if len(d.ViaParents) != 0 {
			t.Errorf("%s ViaParents = %v, want empty", d.PURL, d.ViaParents)
		}
	}
}

func TestParser_FormatName(t *testing.T) {
	p := &cyclonedx.Parser{}
	if p.FormatName() != "CycloneDX SBOM" {
		t.Errorf("FormatName() = %q, want %q", p.FormatName(), "CycloneDX SBOM")
	}
}

// Output of Trivy 0.77.0 for a package-lock.json with one direct dependency.
func TestParser_Parse_TrivySingleDirectDependency(t *testing.T) {
	deps, err := (&cyclonedx.Parser{}).Parse(context.Background(), readTestData(t, "trivy_npm_single_direct.json"))
	if err != nil {
		t.Fatalf("Parse() error: %v", err)
	}
	want := map[string]depparser.DependencyRelation{
		"pkg:npm/request@2.88.2": depparser.RelationDirect,
		"pkg:npm/aws4@1.13.2":    depparser.RelationTransitive,
	}
	if got := relationsOf(deps); !maps.Equal(got, want) {
		t.Errorf("relations = %v, want %v", got, want)
	}
}

// Under each lockfile, "top" is the only component and depends on "child".
// Trivy puts the project itself there for some lockfile types and a dependency
// for the others.
func TestParser_Parse_TrivyOnlyComponentUnderLockfile(t *testing.T) {
	const top, child = "pkg:generic/top@1", "pkg:generic/child@1"
	topIsProject := map[string]bool{
		"gomod": true, "gobinary": true, "pom": true, "uv": true, "cargo": true, "rustbinary": true, "yarn": true, "dotnet-core": true, "pylock": true,
		"npm": false, "pnpm": false, "bun": false, "poetry": false, "composer": false, "bundler": false, "nuget": false, "gradle": false,
		"": false, // another tool, no Trivy property
	}
	for typ, isProject := range topIsProject {
		t.Run("type "+typ, func(t *testing.T) {
			properties := ""
			if typ != "" {
				properties = `, "properties": [{"name": "aquasecurity:trivy:Class", "value": "lang-pkgs"}, {"name": "aquasecurity:trivy:Type", "value": "` + typ + `"}]`
			}
			data := []byte(`{
				"bomFormat": "CycloneDX",
				"metadata": {"component": {"bom-ref": "root", "type": "application", "name": "."}},
				"components": [
					{"bom-ref": "lockfile", "type": "application", "name": "lockfile"` + properties + `},
					{"bom-ref": "top", "type": "library", "name": "top", "purl": "` + top + `"},
					{"bom-ref": "child", "type": "library", "name": "child", "purl": "` + child + `"}
				],
				"dependencies": [
					{"ref": "root", "dependsOn": ["lockfile"]},
					{"ref": "lockfile", "dependsOn": ["top"]},
					{"ref": "top", "dependsOn": ["child"]}
				]
			}`)
			deps, err := (&cyclonedx.Parser{}).Parse(context.Background(), data)
			if err != nil {
				t.Fatalf("Parse() error: %v", err)
			}
			want := map[string]depparser.DependencyRelation{top: depparser.RelationDirect, child: depparser.RelationTransitive}
			if isProject {
				want = map[string]depparser.DependencyRelation{top: depparser.RelationTransitive, child: depparser.RelationDirect}
			}
			if got := relationsOf(deps); !maps.Equal(got, want) {
				t.Errorf("relations = %v, want %v", got, want)
			}
		})
	}
}

// Without a [package] section in the root Cargo.toml, Trivy adds a nameless
// root whose children are the workspace members. None of them is a dependency,
// whether it depends on another member or on nothing.
func TestParser_Parse_TrivyCargoVirtualWorkspace(t *testing.T) {
	data := []byte(`{
		"bomFormat": "CycloneDX",
		"metadata": {"component": {"bom-ref": "root", "type": "application", "name": "."}},
		"components": [
			{"bom-ref": "lockfile", "type": "application", "name": "Cargo.lock", "properties": [{"name": "aquasecurity:trivy:Type", "value": "cargo"}]},
			{"bom-ref": "workspace", "type": "library", "name": "", "properties": [{"name": "aquasecurity:trivy:PkgType", "value": "cargo"}]},
			{"bom-ref": "app", "type": "library", "name": "app", "purl": "pkg:cargo/app@0.1.0"},
			{"bom-ref": "core", "type": "library", "name": "core", "purl": "pkg:cargo/core@0.1.0"},
			{"bom-ref": "leaf", "type": "library", "name": "leaf", "purl": "pkg:cargo/leaf@0.1.0"},
			{"bom-ref": "log", "type": "library", "name": "log", "purl": "pkg:cargo/log@0.4.20"},
			{"bom-ref": "rand", "type": "library", "name": "rand", "purl": "pkg:cargo/rand@0.8.5"},
			{"bom-ref": "libc", "type": "library", "name": "libc", "purl": "pkg:cargo/libc@0.2.150"}
		],
		"dependencies": [
			{"ref": "root", "dependsOn": ["lockfile"]},
			{"ref": "lockfile", "dependsOn": ["workspace"]},
			{"ref": "workspace", "dependsOn": ["app", "core", "leaf"]},
			{"ref": "app", "dependsOn": ["core", "log"]},
			{"ref": "core", "dependsOn": ["rand"]},
			{"ref": "rand", "dependsOn": ["libc"]}
		]
	}`)
	deps, err := (&cyclonedx.Parser{}).Parse(context.Background(), data)
	if err != nil {
		t.Fatalf("Parse() error: %v", err)
	}
	want := map[string]depparser.DependencyRelation{
		"pkg:cargo/app@0.1.0":    depparser.RelationTransitive,
		"pkg:cargo/core@0.1.0":   depparser.RelationTransitive,
		"pkg:cargo/leaf@0.1.0":   depparser.RelationTransitive,
		"pkg:cargo/log@0.4.20":   depparser.RelationDirect,
		"pkg:cargo/rand@0.8.5":   depparser.RelationDirect,
		"pkg:cargo/libc@0.2.150": depparser.RelationTransitive,
	}
	if got := relationsOf(deps); !maps.Equal(got, want) {
		t.Errorf("relations = %v, want %v", got, want)
	}
}

func relationsOf(deps []depparser.ParsedDependency) map[string]depparser.DependencyRelation {
	got := make(map[string]depparser.DependencyRelation, len(deps))
	for _, d := range deps {
		got[d.PURL] = d.Relation
	}
	return got
}

// An unusable PURL on a component must not hide the components nested in it.
func TestParser_Parse_InvalidPURLKeepsNestedComponents(t *testing.T) {
	data := []byte(`{
		"bomFormat": "CycloneDX",
		"metadata": {"component": {"bom-ref": "root", "name": "app"}},
		"components": [
			{"type": "library", "bom-ref": "chalk", "name": "chalk", "purl": "pkg:npm/chalk@5.3.0"},
			{"type": "library", "bom-ref": "tough-cookie", "name": "tough-cookie", "purl": "pkg:npm/tough-cookie@2.5.0"},
			{"type": "application", "bom-ref": "parent", "name": "parent", "purl": "bad", "components": [
				{"type": "library", "bom-ref": "request", "name": "request", "purl": "pkg:npm/request@2.88.2", "components": [
					{"type": "library", "bom-ref": "qs", "name": "qs", "purl": "pkg:npm/qs@6.5.3"}
				]}
			]}
		],
		"dependencies": [
			{"ref": "root", "dependsOn": ["chalk", "request"]},
			{"ref": "request", "dependsOn": ["qs", "tough-cookie"]}
		]
	}`)
	deps, err := (&cyclonedx.Parser{}).Parse(context.Background(), data)
	if err != nil {
		t.Fatalf("Parse() error: %v", err)
	}
	got := map[string]depparser.DependencyRelation{}
	for _, d := range deps {
		got[d.PURL] = d.Relation
	}
	want := map[string]depparser.DependencyRelation{
		"pkg:npm/chalk@5.3.0":    depparser.RelationDirect,
		"pkg:npm/request@2.88.2": depparser.RelationDirect,
		"pkg:npm/qs@6.5.3":       depparser.RelationTransitive,
		// Direct because it is when request cannot be read: reading more of the
		// SBOM must not take a package out of the default scan.
		"pkg:npm/tough-cookie@2.5.0": depparser.RelationDirect,
	}
	if !maps.Equal(got, want) {
		t.Errorf("relations = %v, want %v", got, want)
	}
}

// metadata.component.components holds the project's own modules. They are not
// dependencies, and what they depend on stays direct. A module that is also
// listed under components is reported once.
func TestParser_Parse_ProjectModulesInMetadata(t *testing.T) {
	const module = `{"type": "library", "bom-ref": "billing", "name": "billing", "purl": "pkg:maven/com.example/billing@1.0.0"}`
	const guava = `{"type": "library", "bom-ref": "guava", "name": "guava", "purl": "pkg:maven/com.google.guava/guava@33.0.0-jre"}`
	tests := []struct {
		name       string
		components string
		want       []string
	}{
		{"only in metadata", guava, []string{"pkg:maven/com.google.guava/guava@33.0.0-jre direct"}},
		{"also under components", module + "," + guava, []string{
			"pkg:maven/com.example/billing@1.0.0 direct",
			"pkg:maven/com.google.guava/guava@33.0.0-jre transitive",
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			data := []byte(`{
				"bomFormat": "CycloneDX",
				"metadata": {"component": {"bom-ref": "root", "name": "shop", "components": [` + module + `]}},
				"components": [` + tt.components + `],
				"dependencies": [
					{"ref": "root", "dependsOn": ["billing"]},
					{"ref": "billing", "dependsOn": ["guava"]}
				]
			}`)
			deps, err := (&cyclonedx.Parser{}).Parse(context.Background(), data)
			if err != nil {
				t.Fatalf("Parse() error: %v", err)
			}
			var got []string
			for _, d := range deps {
				got = append(got, d.PURL+" "+d.Relation.String())
			}
			if !slices.Equal(got, tt.want) {
				t.Errorf("dependencies = %v, want %v", got, tt.want)
			}
		})
	}
}

// The only dependency of a module we cannot evaluate is still a dependency of
// the project, not the project's own module as under Trivy's go.mod node.
func TestParser_Parse_OnlyDependencyOfUnreadModuleIsDirect(t *testing.T) {
	const deps = `
		{"type": "library", "bom-ref": "guava", "name": "guava", "purl": "pkg:maven/com.google.guava/guava@33.0.0-jre"},
		{"type": "library", "bom-ref": "failureaccess", "name": "failureaccess", "purl": "pkg:maven/com.google.guava/failureaccess@1.0.2"}`
	tests := []struct {
		name       string
		inMetadata string
		components string
	}{
		{"module only in metadata", `{"type": "application", "bom-ref": "billing", "name": "billing", "purl": "pkg:maven/com.example/billing@1.0.0"}`, deps},
		{"module with an invalid PURL", "", `{"type": "application", "bom-ref": "billing", "name": "billing", "purl": "bad"},` + deps},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			data := []byte(`{
				"bomFormat": "CycloneDX",
				"metadata": {"component": {"bom-ref": "root", "name": "shop", "components": [` + tt.inMetadata + `]}},
				"components": [` + tt.components + `],
				"dependencies": [
					{"ref": "root", "dependsOn": ["billing"]},
					{"ref": "billing", "dependsOn": ["guava"]},
					{"ref": "guava", "dependsOn": ["failureaccess"]}
				]
			}`)
			parsed, err := (&cyclonedx.Parser{}).Parse(context.Background(), data)
			if err != nil {
				t.Fatalf("Parse() error: %v", err)
			}
			got := map[string]depparser.DependencyRelation{}
			for _, d := range parsed {
				got[d.PURL] = d.Relation
			}
			want := map[string]depparser.DependencyRelation{
				"pkg:maven/com.google.guava/guava@33.0.0-jre":    depparser.RelationDirect,
				"pkg:maven/com.google.guava/failureaccess@1.0.2": depparser.RelationTransitive,
			}
			if !maps.Equal(got, want) {
				t.Errorf("relations = %v, want %v", got, want)
			}
		})
	}
}
