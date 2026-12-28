package sbomgraph

import (
	"bytes"
	"log"
	"log/slog"
	"maps"
	"strings"
	"testing"
)

func TestResolveDirectPURLs_AggregatorPOM(t *testing.T) {
	// Simulates a multi-module Maven aggregator POM where the root
	// depends on sub-modules, and sub-modules depend on external libs.
	//
	// root (com.example/parent) → [module-a, module-b]
	// module-a → [spring-web, guava]
	// module-b → [jackson]
	bom := &BOMEnvelope{
		Metadata: &BOMMetadata{
			Component: &Component{
				BOMRef: "root-ref",
				PURL:   "pkg:maven/com.example/parent@1.0.0",
			},
		},
		Dependencies: []Dependency{
			{Ref: "root-ref", DependsOn: []string{"mod-a-ref", "mod-b-ref"}},
			{Ref: "mod-a-ref", DependsOn: []string{"spring-web-ref", "guava-ref"}},
			{Ref: "mod-b-ref", DependsOn: []string{"jackson-ref"}},
			{Ref: "spring-web-ref"},
			{Ref: "guava-ref"},
			{Ref: "jackson-ref"},
		},
	}
	refMap := map[string]string{
		"root-ref":       "pkg:maven/com.example/parent@1.0.0",
		"mod-a-ref":      "pkg:maven/com.example/module-a@1.0.0",
		"mod-b-ref":      "pkg:maven/com.example/module-b@1.0.0",
		"spring-web-ref": "pkg:maven/org.springframework/spring-web@6.1.0",
		"guava-ref":      "pkg:maven/com.google.guava/guava@33.0.0",
		"jackson-ref":    "pkg:maven/com.fasterxml.jackson.core/jackson-databind@2.17.0",
	}

	direct := ResolveDirectPURLs(bom, refMap)

	// Sub-modules should be flattened; external deps should be direct.
	wantDirect := map[string]bool{
		"pkg:maven/org.springframework/spring-web@6.1.0":               true,
		"pkg:maven/com.google.guava/guava@33.0.0":                      true,
		"pkg:maven/com.fasterxml.jackson.core/jackson-databind@2.17.0": true,
	}
	wantAbsent := []string{
		"pkg:maven/com.example/module-a@1.0.0",
		"pkg:maven/com.example/module-b@1.0.0",
		"pkg:maven/com.example/parent@1.0.0",
	}

	for purl := range wantDirect {
		if _, ok := direct[purl]; !ok {
			t.Errorf("expected %s in direct deps, got absent", purl)
		}
	}
	for _, purl := range wantAbsent {
		if _, ok := direct[purl]; ok {
			t.Errorf("expected %s absent from direct deps (sub-module), got present", purl)
		}
	}
	if len(direct) != len(wantDirect) {
		t.Errorf("direct dep count = %d, want %d", len(direct), len(wantDirect))
	}
}

func TestResolveDirectPURLs_NormalProject(t *testing.T) {
	// Normal single-module project: root depends on external libs with
	// different namespaces. Should NOT be flattened.
	bom := &BOMEnvelope{
		Metadata: &BOMMetadata{
			Component: &Component{
				BOMRef: "root-ref",
				PURL:   "pkg:maven/com.example/myapp@1.0.0",
			},
		},
		Dependencies: []Dependency{
			{Ref: "root-ref", DependsOn: []string{"spring-ref", "guava-ref"}},
			{Ref: "spring-ref"},
			{Ref: "guava-ref"},
		},
	}
	refMap := map[string]string{
		"root-ref":   "pkg:maven/com.example/myapp@1.0.0",
		"spring-ref": "pkg:maven/org.springframework/spring-web@6.1.0",
		"guava-ref":  "pkg:maven/com.google.guava/guava@33.0.0",
	}

	direct := ResolveDirectPURLs(bom, refMap)

	if _, ok := direct["pkg:maven/org.springframework/spring-web@6.1.0"]; !ok {
		t.Error("expected spring-web in direct deps")
	}
	if _, ok := direct["pkg:maven/com.google.guava/guava@33.0.0"]; !ok {
		t.Error("expected guava in direct deps")
	}
	if len(direct) != 2 {
		t.Errorf("direct dep count = %d, want 2", len(direct))
	}
}

func TestResolveDirectPURLs_NonMavenSharedNamespace(t *testing.T) {
	// npm scoped packages share a namespace but are NOT aggregator modules.
	// The heuristic must NOT flatten them (#299 Copilot review).
	bom := &BOMEnvelope{
		Metadata: &BOMMetadata{
			Component: &Component{
				BOMRef: "root-ref",
				PURL:   "pkg:npm/%40myorg/app@1.0.0",
			},
		},
		Dependencies: []Dependency{
			{Ref: "root-ref", DependsOn: []string{"pkg-a-ref", "pkg-b-ref"}},
			{Ref: "pkg-a-ref", DependsOn: []string{"lodash-ref"}},
			{Ref: "pkg-b-ref", DependsOn: []string{"axios-ref"}},
			{Ref: "lodash-ref"},
			{Ref: "axios-ref"},
		},
	}
	refMap := map[string]string{
		"root-ref":   "pkg:npm/%40myorg/app@1.0.0",
		"pkg-a-ref":  "pkg:npm/%40myorg/utils@1.0.0",
		"pkg-b-ref":  "pkg:npm/%40myorg/core@1.0.0",
		"lodash-ref": "pkg:npm/lodash@4.17.21",
		"axios-ref":  "pkg:npm/axios@1.6.0",
	}

	direct := ResolveDirectPURLs(bom, refMap)

	// Non-Maven: no flattening even though all direct deps share the namespace.
	if _, ok := direct["pkg:npm/%40myorg/utils@1.0.0"]; !ok {
		t.Error("expected @myorg/utils in direct deps (non-Maven, no flattening)")
	}
	if _, ok := direct["pkg:npm/%40myorg/core@1.0.0"]; !ok {
		t.Error("expected @myorg/core in direct deps (non-Maven, no flattening)")
	}
	if len(direct) != 2 {
		t.Errorf("direct dep count = %d, want 2", len(direct))
	}
}

func TestResolveDirectPURLs_MixedNamespaces(t *testing.T) {
	// Root has deps with a mix of same-namespace (sub-modules) and different
	// namespaces (external). Should NOT be flattened because not all direct
	// deps share the root's namespace.
	bom := &BOMEnvelope{
		Metadata: &BOMMetadata{
			Component: &Component{
				BOMRef: "root-ref",
				PURL:   "pkg:maven/com.example/parent@1.0.0",
			},
		},
		Dependencies: []Dependency{
			{Ref: "root-ref", DependsOn: []string{"mod-a-ref", "external-ref"}},
			{Ref: "mod-a-ref", DependsOn: []string{"guava-ref"}},
			{Ref: "external-ref"},
			{Ref: "guava-ref"},
		},
	}
	refMap := map[string]string{
		"root-ref":     "pkg:maven/com.example/parent@1.0.0",
		"mod-a-ref":    "pkg:maven/com.example/module-a@1.0.0",
		"external-ref": "pkg:maven/org.external/lib@1.0.0",
		"guava-ref":    "pkg:maven/com.google.guava/guava@33.0.0",
	}

	direct := ResolveDirectPURLs(bom, refMap)

	// Mixed namespaces: no flattening. Both module-a and external-lib are direct.
	if _, ok := direct["pkg:maven/com.example/module-a@1.0.0"]; !ok {
		t.Error("expected module-a in direct deps (mixed namespaces, no flattening)")
	}
	if _, ok := direct["pkg:maven/org.external/lib@1.0.0"]; !ok {
		t.Error("expected external/lib in direct deps")
	}
}

func TestBuildRefMap_InvalidPURLKeepsNestedComponents(t *testing.T) {
	got := BuildRefMap(&BOMEnvelope{Components: []Component{{
		BOMRef: "parent", Name: "parent", PURL: "bad",
		Components: []Component{{BOMRef: "request", Name: "request", PURL: "pkg:npm/request@2.88.2"}},
	}}})
	want := map[string]string{
		"request":                "pkg:npm/request@2.88.2",
		"pkg:npm/request@2.88.2": "pkg:npm/request@2.88.2",
	}
	if !maps.Equal(got, want) {
		t.Errorf("BuildRefMap() = %v, want %v", got, want)
	}
}

// Not parallel: it swaps the default logger.
func TestBuildRefMap_WarnsAboutSkippedPackages(t *testing.T) {
	var buf bytes.Buffer
	previous, writer, flags := slog.Default(), log.Writer(), log.Flags()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelInfo})))
	t.Cleanup(func() {
		slog.SetDefault(previous)
		// SetDefault also redirects the log package and does not undo it.
		log.SetOutput(writer)
		log.SetFlags(flags)
	})

	valid := Component{Type: "library", Name: "chalk", PURL: "pkg:npm/chalk@5.3.0"}
	metadata := func(parts ...Component) *BOMMetadata {
		return &BOMMetadata{Component: &Component{Name: "app", Components: parts}}
	}
	many := make([]Component, 12)
	for i := range many {
		many[i] = Component{Name: "p", PURL: "pkg:npm/p@1"}
	}
	tests := []struct {
		name       string
		components []Component
		metadata   *BOMMetadata
		want       []string // one substring per expected line
	}{
		{"nothing skipped", []Component{valid}, nil, nil},
		{"invalid PURLs share one line", []Component{{Name: "a", PURL: "bad-1", Components: []Component{{Name: "b", PURL: "bad-2"}}}, valid}, nil,
			[]string{`count=2 components="[a (bad-1) b (bad-2)]"`}},
		{"library and framework without PURL", []Component{valid, {Type: "library", Name: "private-lib"}, {Type: "framework", Name: "Spring"}}, nil,
			[]string{`count=2 components="[private-lib Spring]"`}},
		{"file without PURL is not a package", []Component{valid, {Type: "file", Name: "go.mod"}}, nil, nil},
		{"nameless project root from Trivy is not a package", []Component{valid, {Type: "library"}}, nil, nil},
		{"parts of the project", []Component{valid}, metadata(Component{Name: "a", PURL: "pkg:npm/a@1", Components: []Component{{Type: "library", Name: "b"}}}),
			[]string{`count=2 components="[a b]"`}},
		{"part also listed as a component", []Component{valid}, metadata(valid), nil},
		{"long lists are cut", []Component{valid}, metadata(many...), []string{`count=12 components="[p p p p p p p p p p]"`}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			buf.Reset()
			BuildRefMap(&BOMEnvelope{Components: tt.components, Metadata: tt.metadata})
			lines := strings.FieldsFunc(buf.String(), func(r rune) bool { return r == '\n' })
			if len(lines) != len(tt.want) {
				t.Fatalf("got %d warnings %q, want %d", len(lines), lines, len(tt.want))
			}
			for i, want := range tt.want {
				if !strings.Contains(lines[i], want) {
					t.Errorf("warning %q does not contain %q", lines[i], want)
				}
			}
		})
	}
}

func TestResolveDirectPURLs_FlatTrivyMerge(t *testing.T) {
	marker := []Property{{Name: "aquasecurity:trivy:SchemaVersion", Value: "2"}}
	first := Component{Type: "application", BOMRef: "first", Properties: marker}
	bom := &BOMEnvelope{
		Metadata: &BOMMetadata{Component: &first},
		Components: []Component{
			first,
			{Type: "application", BOMRef: "second", Properties: marker},
			{Type: "application", BOMRef: "other"},
			{Type: "application", BOMRef: "nested", Properties: marker},
			{Type: "application", BOMRef: "lock", Name: "go.mod"},
			{BOMRef: "module", PURL: "pkg:golang/example.org/app"},
			{BOMRef: "a", PURL: "pkg:npm/a"},
			{BOMRef: "b", PURL: "pkg:golang/example.org/b"},
			{BOMRef: "c", PURL: "pkg:npm/c"},
		},
		Dependencies: []Dependency{
			{Ref: "first", DependsOn: []string{"a"}},
			{Ref: "second", DependsOn: []string{"lock"}},
			{Ref: "lock", DependsOn: []string{"module"}},
			{Ref: "module", DependsOn: []string{"b"}},
			{Ref: "a", DependsOn: []string{"nested"}},
			{Ref: "nested", DependsOn: []string{"c"}},
			{Ref: "other", DependsOn: []string{"c"}},
		},
	}
	got, project := ResolveDirectAndProjectPURLs(bom, BuildRefMap(bom))
	want := map[string]struct{}{"pkg:npm/a": {}, "pkg:golang/example.org/b": {}}
	if !maps.Equal(got, want) {
		t.Errorf("direct = %v, want %v", got, want)
	}
	if _, ok := project["pkg:golang/example.org/app"]; !ok {
		t.Errorf("missing project module in %v", project)
	}
}

func TestResolveDirectPURLs_HierarchicalTrivyMerge(t *testing.T) {
	for _, tc := range []struct {
		name        string
		properties  []Property
		wantPackage bool
	}{
		{"Trivy image", []Property{{Name: "aquasecurity:trivy:SchemaVersion", Value: "2"}}, true},
		{"ordinary image dependency", nil, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			bom := &BOMEnvelope{
				Metadata: &BOMMetadata{Component: &Component{BOMRef: "bundle"}},
				Components: []Component{{
					Type: "container", BOMRef: "image", PURL: "pkg:oci/image@1", Properties: tc.properties,
					Components: []Component{
						{BOMRef: "os", Type: "operating-system"},
						{BOMRef: "a", PURL: "pkg:deb/a"},
						{BOMRef: "b", PURL: "pkg:deb/b"},
					},
				}},
				Dependencies: []Dependency{
					{Ref: "bundle", DependsOn: []string{"image"}},
					{Ref: "image", DependsOn: []string{"os"}},
					{Ref: "os", DependsOn: []string{"a"}},
					{Ref: "a", DependsOn: []string{"b"}},
				},
			}
			got := ResolveDirectPURLs(bom, BuildRefMap(bom))
			want := map[string]struct{}{"pkg:oci/image@1": {}}
			if tc.wantPackage {
				want["pkg:deb/a"] = struct{}{}
			}
			if !maps.Equal(got, want) {
				t.Errorf("direct = %v, want %v", got, want)
			}
		})
	}
}

func TestResolveDirectPURLs_MergedScanSelfPURLs(t *testing.T) {
	t.Parallel()
	marker := []Property{{Name: "aquasecurity:trivy:SchemaVersion", Value: "2"}}
	first := Component{Type: "application", BOMRef: "first", PURL: "pkg:npm/first", Properties: marker}
	second := Component{Type: "application", BOMRef: "second", PURL: "pkg:npm/second", Properties: marker}
	bom := &BOMEnvelope{
		Metadata: &BOMMetadata{Component: &first},
		Components: []Component{
			first, second,
			{BOMRef: "self", PURL: second.PURL},
			{BOMRef: "dep", PURL: first.PURL},
			{BOMRef: "child", PURL: "pkg:npm/child"},
		},
		Dependencies: []Dependency{
			{Ref: "first"},
			{Ref: "second", DependsOn: []string{"dep", "self"}},
			{Ref: "self", DependsOn: []string{"dep"}},
			{Ref: "dep", DependsOn: []string{"child"}},
		},
	}
	direct, project := ResolveDirectAndProjectPURLs(bom, BuildRefMap(bom))
	if want := map[string]struct{}{first.PURL: {}}; !maps.Equal(direct, want) {
		t.Errorf("direct = %v, want %v", direct, want)
	}
	if want := map[string]struct{}{first.PURL: {}, second.PURL: {}}; !maps.Equal(project, want) {
		t.Errorf("project = %v, want %v", project, want)
	}
}

func TestResolveDirectPURLs_NonTrivyMetadata(t *testing.T) {
	t.Parallel()
	marker := []Property{{Name: "aquasecurity:trivy:SchemaVersion", Value: "2"}}
	for _, tc := range []struct {
		name       string
		properties []Property
		referenced bool
		wantDirect bool
	}{
		{"unmarked application", nil, false, false},
		{"referenced Trivy application", marker, true, false},
		{"independent Trivy scan", marker, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			bom := &BOMEnvelope{
				Metadata: &BOMMetadata{Component: &Component{BOMRef: "root"}},
				Components: []Component{
					{BOMRef: "a", PURL: "pkg:npm/a"},
					{BOMRef: "app", Type: "application", Properties: tc.properties},
					{BOMRef: "b", PURL: "pkg:npm/b"},
				},
				Dependencies: []Dependency{
					{Ref: "root", DependsOn: []string{"a"}},
					{Ref: "app", DependsOn: []string{"b"}},
				},
			}
			if tc.referenced {
				bom.Dependencies = append(bom.Dependencies, Dependency{Ref: "a", DependsOn: []string{"app"}})
			}
			got := ResolveDirectPURLs(bom, BuildRefMap(bom))
			want := map[string]struct{}{"pkg:npm/a": {}}
			if tc.wantDirect {
				want["pkg:npm/b"] = struct{}{}
			}
			if !maps.Equal(got, want) {
				t.Errorf("direct = %v, want %v", got, want)
			}
		})
	}
}
