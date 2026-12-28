package cyclonedx_test

import (
	"context"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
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

// Tools such as cyclonedx-cli merge or convert an SBOM from Trivy. The nodes
// then sit one level deeper, or lose their properties and keep only the name.
func TestParser_Parse_ConvertedTrivySBOM(t *testing.T) {
	const top, child = "pkg:generic/top@1", "pkg:generic/child@1"
	const gomod = `"properties": [{"name": "aquasecurity:trivy:Type", "value": "gomod"}]`
	const npm = `"properties": [{"name": "aquasecurity:trivy:Type", "value": "npm"}]`
	tests := []struct {
		name         string
		lockfile     string // fields of the lockfile node
		nested       bool
		topIsProject bool
	}{
		{"nested, with property", `"type": "application", "name": "lockfile", ` + gomod, true, true},
		{"nested, dependency on top", `"type": "application", "name": "package-lock.json", ` + npm, true, false},
		{"nested, name only", `"type": "application", "name": "go.mod"`, true, true},
		{"go.mod", `"type": "application", "name": "go.mod"`, false, true},
		{"go.mod in a folder", `"type": "application", "name": "services/api/go.mod"`, false, true},
		{"pom.xml", `"type": "application", "name": "pom.xml"`, false, true},
		{"Cargo.lock", `"type": "application", "name": "Cargo.lock"`, false, true},
		{"uv.lock", `"type": "application", "name": "uv.lock"`, false, true},
		{"yarn.lock", `"type": "application", "name": "yarn.lock"`, false, true},
		{"pylock.toml", `"type": "application", "name": "pylock.toml"`, false, true},
		{"named pylock", `"type": "application", "name": "pylock.dev.toml"`, false, true},
		{"deps.json", `"type": "application", "name": "bin/app.deps.json"`, false, true},
		{"package-lock.json", `"type": "application", "name": "package-lock.json"`, false, false},
		{"similar name", `"type": "application", "name": "my-go.mod"`, false, false},
		{"a file listed by another tool", `"type": "file", "name": "go.mod"`, false, false},
		{"property on a node with an invalid PURL", `"type": "application", "name": "bin/app", "purl": "bad", ` + gomod, false, true},
		{"property wins over the name", `"type": "application", "name": "go.mod", ` + npm, false, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			components := `{"bom-ref": "lockfile", ` + tt.lockfile + `},
				{"bom-ref": "top", "type": "library", "name": "top", "purl": "` + top + `"},
				{"bom-ref": "child", "type": "library", "name": "child", "purl": "` + child + `"}`
			rootDependsOn, inputEdge := "lockfile", ""
			if tt.nested {
				components = `{"bom-ref": "input", "type": "application", "name": "input", "components": [` + components + `]}`
				rootDependsOn, inputEdge = "input", `{"ref": "input", "dependsOn": ["lockfile"]},`
			}
			deps, err := (&cyclonedx.Parser{}).Parse(context.Background(), []byte(`{
				"bomFormat": "CycloneDX",
				"metadata": {"component": {"bom-ref": "root", "type": "application", "name": "x"}},
				"components": [`+components+`],
				"dependencies": [
					{"ref": "root", "dependsOn": ["`+rootDependsOn+`"]}, `+inputEdge+`
					{"ref": "lockfile", "dependsOn": ["top"]},
					{"ref": "top", "dependsOn": ["child"]}
				]
			}`))
			if err != nil {
				t.Fatalf("Parse() error: %v", err)
			}
			want := map[string]depparser.DependencyRelation{top: depparser.RelationDirect, child: depparser.RelationTransitive}
			if tt.topIsProject {
				want = map[string]depparser.DependencyRelation{top: depparser.RelationTransitive, child: depparser.RelationDirect}
			}
			if got := relationsOf(deps); !maps.Equal(got, want) {
				t.Errorf("relations = %v, want %v", got, want)
			}
		})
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

// The project of one input must not hide a dependency of another.
func TestParser_Parse_MergedTrivySBOMKeepsOtherDependencies(t *testing.T) {
	tests := []struct {
		name       string
		components string
		edges      string
		want       string
	}{
		{"workspace member is a dependency of another input", `
			{"bom-ref": "lockfile", "type": "application", "name": "Cargo.lock"},
			{"bom-ref": "workspace", "type": "library", "name": ""},
			{"bom-ref": "1:app", "type": "library", "name": "app", "purl": "pkg:cargo/app@0.1.0"},
			{"bom-ref": "rand", "type": "library", "name": "rand", "purl": "pkg:cargo/rand@0.8.5"},
			{"bom-ref": "2:app", "type": "library", "name": "app", "purl": "pkg:cargo/app@0.1.0"}`, `
			{"ref": "root", "dependsOn": ["lockfile", "2:app"]},
			{"ref": "lockfile", "dependsOn": ["workspace"]},
			{"ref": "workspace", "dependsOn": ["1:app"]},
			{"ref": "1:app", "dependsOn": ["rand"]}`,
			"pkg:cargo/app@0.1.0,pkg:cargo/rand@0.8.5"},
		{"both inputs use the same bom-ref for it", `
			{"bom-ref": "lockfile", "type": "application", "name": "Cargo.lock"},
			{"bom-ref": "workspace", "type": "library", "name": ""},
			{"bom-ref": "app", "type": "library", "name": "app", "purl": "pkg:cargo/app@0.1.0"},
			{"bom-ref": "rand", "type": "library", "name": "rand", "purl": "pkg:cargo/rand@0.8.5"}`, `
			{"ref": "root", "dependsOn": ["lockfile", "app"]},
			{"ref": "lockfile", "dependsOn": ["workspace"]},
			{"ref": "workspace", "dependsOn": ["app"]},
			{"ref": "app", "dependsOn": ["rand"]}`,
			"pkg:cargo/app@0.1.0,pkg:cargo/rand@0.8.5"},
		{"member of one workspace is a dependency in another", `
			{"bom-ref": "lockfile1", "type": "application", "name": "a/Cargo.lock"},
			{"bom-ref": "workspace1", "type": "library", "name": ""},
			{"bom-ref": "lockfile2", "type": "application", "name": "b/Cargo.lock"},
			{"bom-ref": "workspace2", "type": "library", "name": ""},
			{"bom-ref": "app", "type": "library", "name": "app", "purl": "pkg:cargo/app@0.1.0"},
			{"bom-ref": "core", "type": "library", "name": "core", "purl": "pkg:cargo/core@0.1.0"},
			{"bom-ref": "rand", "type": "library", "name": "rand", "purl": "pkg:cargo/rand@0.8.5"}`, `
			{"ref": "root", "dependsOn": ["lockfile1", "lockfile2"]},
			{"ref": "lockfile1", "dependsOn": ["workspace1"]},
			{"ref": "workspace1", "dependsOn": ["app"]},
			{"ref": "app", "dependsOn": ["core"]},
			{"ref": "lockfile2", "dependsOn": ["workspace2"]},
			{"ref": "workspace2", "dependsOn": ["core"]},
			{"ref": "core", "dependsOn": ["rand"]}`,
			"pkg:cargo/core@0.1.0,pkg:cargo/rand@0.8.5"},
		{"workspace node without its lockfile", `
			{"bom-ref": "workspace", "type": "library", "name": "", "properties": [{"name": "aquasecurity:trivy:PkgType", "value": "cargo"}]},
			{"bom-ref": "app", "type": "library", "name": "app", "purl": "pkg:cargo/app@0.1.0"},
			{"bom-ref": "rand", "type": "library", "name": "rand", "purl": "pkg:cargo/rand@0.8.5"}`, `
			{"ref": "root", "dependsOn": ["workspace"]},
			{"ref": "workspace", "dependsOn": ["app"]},
			{"ref": "app", "dependsOn": ["rand"]}`,
			"pkg:cargo/rand@0.8.5"},
		{"lockfile below a component with an invalid PURL", `
			{"bom-ref": "bad", "type": "application", "name": "input", "purl": "bad", "components": [
				{"bom-ref": "lockfile", "type": "application", "name": "Cargo.lock"}]},
			{"bom-ref": "app", "type": "library", "name": "app", "purl": "pkg:cargo/app@0.1.0"},
			{"bom-ref": "rand", "type": "library", "name": "rand", "purl": "pkg:cargo/rand@0.8.5"}`, `
			{"ref": "root", "dependsOn": ["lockfile"]},
			{"ref": "lockfile", "dependsOn": ["app"]},
			{"ref": "app", "dependsOn": ["rand"]}`,
			"pkg:cargo/app@0.1.0,pkg:cargo/rand@0.8.5"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			deps, err := (&cyclonedx.Parser{}).Parse(context.Background(), []byte(`{
				"bomFormat": "CycloneDX",
				"metadata": {"component": {"bom-ref": "root", "type": "application", "name": "x"}},
				"components": [`+tt.components+`],
				"dependencies": [`+tt.edges+`]
			}`))
			if err != nil {
				t.Fatalf("Parse() error: %v", err)
			}
			if got := directOf(deps); got != tt.want {
				t.Errorf("direct = %s, want %s", got, tt.want)
			}
		})
	}
}

func directOf(deps []depparser.ParsedDependency) string {
	var direct []string
	for _, d := range deps {
		if d.Relation == depparser.RelationDirect {
			direct = append(direct, d.PURL)
		}
	}
	return strings.Join(direct, ",")
}

// The node of a Go binary has the binary's own name, so without properties only
// the Go standard library below the main module tells what it is.
func TestParser_Parse_TrivyGoBinaryWithoutProperties(t *testing.T) {
	tests := []struct {
		name, app, stdlib, want string
	}{
		{"main module", "pkg:golang/example.com/app@v1.0.0", "pkg:golang/stdlib@v1.25.9",
			"pkg:golang/github.com/pkg/errors@v0.9.1,pkg:golang/stdlib@v1.25.9"},
		{"no standard library", "pkg:golang/example.com/app@v1.0.0", "pkg:golang/example.com/stdlib@v1", "pkg:golang/example.com/app@v1.0.0"},
		{"npm package with a Go binary", "pkg:npm/esbuild@0.24.0", "pkg:golang/stdlib@v1.25.9", "pkg:npm/esbuild@0.24.0"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			deps, err := (&cyclonedx.Parser{}).Parse(context.Background(), []byte(`{
				"bomFormat": "CycloneDX",
				"metadata": {"component": {"bom-ref": "root", "type": "container", "name": "image"}},
				"components": [
					{"bom-ref": "binary", "type": "application", "name": "usr/bin/app"},
					{"bom-ref": "app", "type": "library", "name": "app", "purl": "`+tt.app+`"},
					{"bom-ref": "errors", "type": "library", "name": "errors", "purl": "pkg:golang/github.com/pkg/errors@v0.9.1"},
					{"bom-ref": "stdlib", "type": "library", "name": "stdlib", "purl": "`+tt.stdlib+`"}
				],
				"dependencies": [
					{"ref": "root", "dependsOn": ["binary"]},
					{"ref": "binary", "dependsOn": ["app"]},
					{"ref": "app", "dependsOn": ["errors", "stdlib"]}
				]
			}`))
			if err != nil {
				t.Fatalf("Parse() error: %v", err)
			}
			if got := directOf(deps); got != tt.want {
				t.Errorf("direct = %s, want %s", got, tt.want)
			}
		})
	}
}

// Without a [package] section in the root Cargo.toml, Trivy adds a nameless
// root whose children are the workspace members. None of them is a dependency,
// whether it depends on another member or on nothing.
func TestParser_Parse_TrivyCargoVirtualWorkspace(t *testing.T) {
	for _, withProperties := range []bool{true, false} { // a conversion to CycloneDX 1.2 drops them
		t.Run(fmt.Sprintf("properties %v", withProperties), func(t *testing.T) {
			properties := func(name string) string {
				if !withProperties {
					return ""
				}
				return `, "properties": [{"name": "aquasecurity:trivy:` + name + `", "value": "cargo"}]`
			}
			data := []byte(`{
				"bomFormat": "CycloneDX",
				"metadata": {"component": {"bom-ref": "root", "type": "application", "name": "."}},
				"components": [
					{"bom-ref": "lockfile", "type": "application", "name": "Cargo.lock"` + properties("Type") + `},
					{"bom-ref": "workspace", "type": "library", "name": ""` + properties("PkgType") + `},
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
		})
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
