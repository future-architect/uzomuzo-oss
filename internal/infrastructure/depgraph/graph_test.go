package depgraph

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/future-architect/uzomuzo-oss/internal/infrastructure/sbomgraph"
)

func TestAnalyzeGraph_Simple(t *testing.T) {
	// Root -> A -> C
	// Root -> B -> D
	// A and B are direct deps, C is exclusive to A, D is exclusive to B
	bom := sbomgraph.BOMEnvelope{
		Metadata: &sbomgraph.BOMMetadata{
			Component: &sbomgraph.Component{BOMRef: "root", PURL: "pkg:golang/myapp@v1.0.0"},
		},
		Components: []sbomgraph.Component{
			{BOMRef: "a", PURL: "pkg:golang/a@v1.0.0"},
			{BOMRef: "b", PURL: "pkg:golang/b@v1.0.0"},
			{BOMRef: "c", PURL: "pkg:golang/c@v1.0.0"},
			{BOMRef: "d", PURL: "pkg:golang/d@v1.0.0"},
		},
		Dependencies: []sbomgraph.Dependency{
			{Ref: "root", DependsOn: []string{"a", "b"}},
			{Ref: "a", DependsOn: []string{"c"}},
			{Ref: "b", DependsOn: []string{"d"}},
		},
	}

	data, err := json.Marshal(bom)
	if err != nil {
		t.Fatalf("failed to marshal BOM: %v", err)
	}
	analyzer := NewAnalyzer()
	result, err := analyzer.AnalyzeGraph(context.Background(), data)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if len(result.DirectDeps) != 2 {
		t.Errorf("expected 2 direct deps, got %d", len(result.DirectDeps))
	}

	aPURL := "pkg:golang/a@v1.0.0"
	bPURL := "pkg:golang/b@v1.0.0"

	if m, ok := result.Metrics[aPURL]; !ok {
		t.Errorf("missing metrics for %s", aPURL)
	} else if m.ExclusiveTransitiveCount != 1 {
		t.Errorf("expected 1 exclusive transitive for A, got %d", m.ExclusiveTransitiveCount)
	}

	if m, ok := result.Metrics[bPURL]; !ok {
		t.Errorf("missing metrics for %s", bPURL)
	} else if m.ExclusiveTransitiveCount != 1 {
		t.Errorf("expected 1 exclusive transitive for B, got %d", m.ExclusiveTransitiveCount)
	}

	// Neither A nor B appears in the other's transitive tree
	if result.Metrics[aPURL].StaysAsIndirect() {
		t.Error("A should not stay as indirect (B doesn't depend on A)")
	}
	if result.Metrics[bPURL].StaysAsIndirect() {
		t.Error("B should not stay as indirect (A doesn't depend on B)")
	}
}

func TestAnalyzeGraph_SharedTransitive(t *testing.T) {
	// Root -> A -> C
	// Root -> B -> C
	// C is shared between A and B
	bom := sbomgraph.BOMEnvelope{
		Metadata: &sbomgraph.BOMMetadata{
			Component: &sbomgraph.Component{BOMRef: "root", PURL: "pkg:golang/myapp@v1.0.0"},
		},
		Components: []sbomgraph.Component{
			{BOMRef: "a", PURL: "pkg:golang/a@v1.0.0"},
			{BOMRef: "b", PURL: "pkg:golang/b@v1.0.0"},
			{BOMRef: "c", PURL: "pkg:golang/c@v1.0.0"},
		},
		Dependencies: []sbomgraph.Dependency{
			{Ref: "root", DependsOn: []string{"a", "b"}},
			{Ref: "a", DependsOn: []string{"c"}},
			{Ref: "b", DependsOn: []string{"c"}},
		},
	}

	data, err := json.Marshal(bom)
	if err != nil {
		t.Fatalf("failed to marshal BOM: %v", err)
	}
	analyzer := NewAnalyzer()
	result, err := analyzer.AnalyzeGraph(context.Background(), data)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	aPURL := "pkg:golang/a@v1.0.0"
	if m := result.Metrics[aPURL]; m.ExclusiveTransitiveCount != 0 {
		t.Errorf("expected 0 exclusive (C is shared), got %d", m.ExclusiveTransitiveCount)
	}
	if m := result.Metrics[aPURL]; m.SharedTransitiveCount != 1 {
		t.Errorf("expected 1 shared, got %d", m.SharedTransitiveCount)
	}
}

func TestAnalyzeGraph_DeepChain(t *testing.T) {
	// Root -> A -> B -> C -> D
	// All exclusive to A
	bom := sbomgraph.BOMEnvelope{
		Metadata: &sbomgraph.BOMMetadata{
			Component: &sbomgraph.Component{BOMRef: "root", PURL: "pkg:golang/myapp@v1.0.0"},
		},
		Components: []sbomgraph.Component{
			{BOMRef: "a", PURL: "pkg:golang/a@v1.0.0"},
			{BOMRef: "b", PURL: "pkg:golang/b@v1.0.0"},
			{BOMRef: "c", PURL: "pkg:golang/c@v1.0.0"},
			{BOMRef: "d", PURL: "pkg:golang/d@v1.0.0"},
		},
		Dependencies: []sbomgraph.Dependency{
			{Ref: "root", DependsOn: []string{"a"}},
			{Ref: "a", DependsOn: []string{"b"}},
			{Ref: "b", DependsOn: []string{"c"}},
			{Ref: "c", DependsOn: []string{"d"}},
		},
	}

	data, err := json.Marshal(bom)
	if err != nil {
		t.Fatalf("failed to marshal BOM: %v", err)
	}
	analyzer := NewAnalyzer()
	result, err := analyzer.AnalyzeGraph(context.Background(), data)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	aPURL := "pkg:golang/a@v1.0.0"
	if m := result.Metrics[aPURL]; m.ExclusiveTransitiveCount != 3 {
		t.Errorf("expected 3 exclusive transitive (B,C,D), got %d", m.ExclusiveTransitiveCount)
	}
	if result.TotalTransitive != 3 {
		t.Errorf("expected 3 total transitive, got %d", result.TotalTransitive)
	}
}

func TestAnalyzeGraph_StaysAsIndirect(t *testing.T) {
	// Root -> A -> B
	// Root -> C -> A
	// A is direct AND reachable via C, so A.StaysAsIndirect() = true
	// C is direct but NOT reachable via A, so C.StaysAsIndirect() = false
	bom := sbomgraph.BOMEnvelope{
		Metadata: &sbomgraph.BOMMetadata{
			Component: &sbomgraph.Component{BOMRef: "root", PURL: "pkg:golang/myapp@v1.0.0"},
		},
		Components: []sbomgraph.Component{
			{BOMRef: "a", PURL: "pkg:golang/a@v1.0.0"},
			{BOMRef: "b", PURL: "pkg:golang/b@v1.0.0"},
			{BOMRef: "c", PURL: "pkg:golang/c@v1.0.0"},
		},
		Dependencies: []sbomgraph.Dependency{
			{Ref: "root", DependsOn: []string{"a", "c"}},
			{Ref: "a", DependsOn: []string{"b"}},
			{Ref: "c", DependsOn: []string{"a"}},
		},
	}

	data, err := json.Marshal(bom)
	if err != nil {
		t.Fatalf("failed to marshal BOM: %v", err)
	}
	analyzer := NewAnalyzer()
	result, err := analyzer.AnalyzeGraph(context.Background(), data)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	aPURL := "pkg:golang/a@v1.0.0"
	cPURL := "pkg:golang/c@v1.0.0"

	mA := result.Metrics[aPURL]
	if !mA.StaysAsIndirect() {
		t.Error("A should stay as indirect (C depends on A)")
	}
	if len(mA.IndirectVia) != 1 || mA.IndirectVia[0] != cPURL {
		t.Errorf("A.IndirectVia = %v, want [%s]", mA.IndirectVia, cPURL)
	}

	mC := result.Metrics[cPURL]
	if mC.StaysAsIndirect() {
		t.Error("C should NOT stay as indirect (A doesn't depend on C)")
	}
}

func TestAnalyzeGraph_NoDependencies(t *testing.T) {
	bom := sbomgraph.BOMEnvelope{
		Components: []sbomgraph.Component{
			{BOMRef: "a", PURL: "pkg:golang/a@v1.0.0"},
		},
	}
	data, err := json.Marshal(bom)
	if err != nil {
		t.Fatalf("failed to marshal BOM: %v", err)
	}
	analyzer := NewAnalyzer()
	_, err = analyzer.AnalyzeGraph(context.Background(), data)
	if err == nil {
		t.Error("expected error for SBOM without dependency graph")
	}
}

// The project's own packages are not dependencies, so they are in neither the
// direct nor the transitive count.
func TestAnalyzeGraph_ProjectPackagesAreNotCounted(t *testing.T) {
	const lockfile = `{"bom-ref": "lockfile", "type": "application", "name": "lockfile", "properties": [{"name": "aquasecurity:trivy:Type", "value": "cargo"}]}`
	const external = `
		{"bom-ref": "rand", "type": "library", "name": "rand", "purl": "pkg:cargo/rand@0.8.5"},
		{"bom-ref": "libc", "type": "library", "name": "libc", "purl": "pkg:cargo/libc@0.2.150"}`
	const app = `{"bom-ref": "app", "type": "library", "name": "app", "purl": "pkg:cargo/app@0.1.0"}`
	tests := []struct {
		name       string
		components string
		edges      string
	}{
		{"project under the lockfile", lockfile + "," + app + "," + external, `
			{"ref": "lockfile", "dependsOn": ["app"]},
			{"ref": "app", "dependsOn": ["rand"]}`},
		{"workspace members", lockfile + "," + app + `,
			{"bom-ref": "workspace", "type": "library", "name": "", "properties": [{"name": "aquasecurity:trivy:PkgType", "value": "cargo"}]},
			{"bom-ref": "leaf", "type": "library", "name": "leaf", "purl": "pkg:cargo/leaf@0.1.0"},` + external, `
			{"ref": "lockfile", "dependsOn": ["workspace"]},
			{"ref": "workspace", "dependsOn": ["app", "leaf"]},
			{"ref": "app", "dependsOn": ["rand"]}`},
		{"project below an invalid PURL", lockfile + "," + external + `,
			{"bom-ref": "leaf", "type": "library", "name": "leaf"},
			{"type": "application", "name": "p", "purl": "bad", "components": [` + app + `]}`, `
			{"ref": "lockfile", "dependsOn": ["app"]},
			{"ref": "app", "dependsOn": ["rand"]}`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result, err := NewAnalyzer().AnalyzeGraph(context.Background(), []byte(`{
				"bomFormat": "CycloneDX",
				"metadata": {"component": {"bom-ref": "root", "type": "application", "name": "."}},
				"components": [`+tt.components+`],
				"dependencies": [
					{"ref": "root", "dependsOn": ["lockfile"]},
					{"ref": "rand", "dependsOn": ["libc", "leaf"]},`+tt.edges+`]
			}`))
			if err != nil {
				t.Fatalf("AnalyzeGraph() error: %v", err)
			}
			if got, want := strings.Join(result.DirectDeps, ","), "pkg:cargo/rand@0.8.5"; got != want {
				t.Errorf("DirectDeps = %s, want %s", got, want)
			}
			if got := result.Metrics["pkg:cargo/rand@0.8.5"].TotalTransitiveCount; got != 1 {
				t.Errorf("transitive count of rand = %d, want 1 (libc)", got)
			}
			if result.TotalTransitive != 1 {
				t.Errorf("TotalTransitive = %d, want 1 (libc)", result.TotalTransitive)
			}
		})
	}
}

// Modules listed only inside metadata.component are reported, not evaluated, so
// they must not appear in the counts either.
func TestAnalyzeGraph_MetadataPartsAreNotCounted(t *testing.T) {
	result, err := NewAnalyzer().AnalyzeGraph(context.Background(), []byte(`{
		"bomFormat": "CycloneDX",
		"metadata": {"component": {"bom-ref": "root", "type": "application", "name": "shop", "components": [
			{"bom-ref": "billing", "type": "library", "name": "billing", "purl": "pkg:maven/com.example/billing@1.0.0"}
		]}},
		"components": [
			{"bom-ref": "guava", "type": "library", "name": "guava", "purl": "pkg:maven/com.google.guava/guava@33.0.0-jre"},
			{"bom-ref": "failureaccess", "type": "library", "name": "failureaccess", "purl": "pkg:maven/com.google.guava/failureaccess@1.0.2"}
		],
		"dependencies": [
			{"ref": "root", "dependsOn": ["billing"]},
			{"ref": "billing", "dependsOn": ["guava"]},
			{"ref": "guava", "dependsOn": ["failureaccess"]}
		]
	}`))
	if err != nil {
		t.Fatalf("AnalyzeGraph() error: %v", err)
	}
	if got, want := strings.Join(result.DirectDeps, ","), "pkg:maven/com.google.guava/guava@33.0.0-jre"; got != want {
		t.Errorf("DirectDeps = %s, want %s", got, want)
	}
	if result.TotalTransitive != 1 {
		t.Errorf("TotalTransitive = %d, want 1 (failureaccess)", result.TotalTransitive)
	}
}

// A bom-ref can be spelled like the PURL of another component. No package may
// leave the counts, and a component below one with an invalid PURL must not
// make a direct dependency transitive.
func TestAnalyzeGraph_BOMRefSpelledLikeAnotherPURL(t *testing.T) {
	const (
		a       = `{"bom-ref": "pkg:npm/b@1", "type": "library", "name": "a", "purl": "pkg:npm/a@1"}`
		b       = `{"type": "library", "name": "b", "purl": "pkg:npm/b@1"}`
		nestedB = `{"type": "application", "name": "p", "purl": "bad", "components": [` + b + `]}`
	)
	tests := []struct {
		name       string
		components string
		wantDirect string
	}{
		{"other package after", a + "," + b, "pkg:npm/b@1"},
		{"other package before", b + "," + a, "pkg:npm/a@1"},
		{"other package below an invalid PURL", a + "," + nestedB, "pkg:npm/a@1"},
		{"other package below an invalid PURL, before", nestedB + "," + a, "pkg:npm/a@1"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result, err := NewAnalyzer().AnalyzeGraph(context.Background(), []byte(`{
				"bomFormat": "CycloneDX",
				"metadata": {"component": {"bom-ref": "root", "type": "application", "name": "app"}},
				"components": [`+tt.components+`],
				"dependencies": [{"ref": "root", "dependsOn": ["pkg:npm/b@1"]}]
			}`))
			if err != nil {
				t.Fatalf("AnalyzeGraph() error: %v", err)
			}
			if got := strings.Join(result.DirectDeps, ","); got != tt.wantDirect {
				t.Errorf("DirectDeps = %s, want %s", got, tt.wantDirect)
			}
			if got, want := strings.Join(result.AllDeps, ","), "pkg:npm/a@1,pkg:npm/b@1"; got != want {
				t.Errorf("AllDeps = %s, want %s", got, want)
			}
			if result.TotalTransitive != 1 {
				t.Errorf("TotalTransitive = %d, want 1", result.TotalTransitive)
			}
		})
	}
}

// Without an entry for the root the direct dependencies are inferred, but the
// members of a workspace are still the project's own packages.
func TestAnalyzeGraph_WorkspaceMembersWithoutRootEntry(t *testing.T) {
	result, err := NewAnalyzer().AnalyzeGraph(context.Background(), []byte(`{
		"bomFormat": "CycloneDX",
		"metadata": {"component": {"bom-ref": "root", "type": "application", "name": "."}},
		"components": [
			{"bom-ref": "lockfile", "type": "application", "name": "Cargo.lock"},
			{"bom-ref": "workspace", "type": "library", "name": ""},
			{"bom-ref": "app", "type": "library", "name": "app", "purl": "pkg:cargo/app@0.1.0"},
			{"bom-ref": "rand", "type": "library", "name": "rand", "purl": "pkg:cargo/rand@0.8.5"}
		],
		"dependencies": [
			{"ref": "lockfile", "dependsOn": ["workspace"]},
			{"ref": "workspace", "dependsOn": ["app"]},
			{"ref": "app", "dependsOn": ["rand"]}
		]
	}`))
	if err != nil {
		t.Fatalf("AnalyzeGraph() error: %v", err)
	}
	if result.TotalTransitive != 1 {
		t.Errorf("TotalTransitive = %d, want 1 (rand)", result.TotalTransitive)
	}
}
