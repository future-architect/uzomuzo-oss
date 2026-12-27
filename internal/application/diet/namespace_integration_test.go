//go:build cgo

package diet

import (
	"context"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	domaindiet "github.com/future-architect/uzomuzo-oss/internal/domain/diet"
	"github.com/future-architect/uzomuzo-oss/internal/infrastructure/treesitter"
)

// runNamespaceDiet runs the service with the real source analyzer over files and
// returns the coupling of each dependency. wheels maps a distribution name to
// the names its wheel lookup returns.
func runNamespaceDiet(t *testing.T, analyzer SourceAnalyzer, files map[string]string, wheels map[string][]string) map[string]domaindiet.CouplingAnalysis {
	t.Helper()
	dir := t.TempDir()
	for name, code := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(code), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	var purls []string
	for _, name := range slices.Sorted(maps.Keys(wheels)) {
		purls = append(purls, "pkg:pypi/"+name+"@1.0")
	}
	svc := NewService(
		&stubGraphAnalyzer{result: &domaindiet.GraphResult{DirectDeps: purls}},
		analyzer,
		&stubPyPIResolver{names: wheels},
		nil,
	)
	plan, err := svc.Run(context.Background(), DietInput{SourceRoot: dir})
	if err != nil {
		t.Fatalf("Run() error: %v", err)
	}
	got := make(map[string]domaindiet.CouplingAnalysis)
	for _, e := range plan.Entries {
		got[e.Name] = e.Coupling
	}
	return got
}

func TestRun_PythonNamespaceOwnerIsCredited(t *testing.T) {
	wheels := map[string][]string{
		"protobuf":             {"google._upb._message", "google.protobuf"},
		"google-cloud-storage": {"google"},
		"opentelemetry-api":    {"opentelemetry.context", "opentelemetry.trace"},
		"opentelemetry-sdk":    {"opentelemetry.sdk"},
	}
	tests := []struct {
		name string
		code string
		want map[string]int // call sites of each used dependency
	}{
		{
			name: "from module",
			code: "from google.protobuf.json_format import MessageToDict\nMessageToDict(m)\n",
			// The wheel of google-cloud-storage names only "google".
			want: map[string]int{"protobuf": 1, "google-cloud-storage": 1},
		},
		{
			name: "import module as alias",
			code: "import google.protobuf.message as pm\npm.Message()\n",
			want: map[string]int{"protobuf": 1, "google-cloud-storage": 1},
		},
		{
			name: "from namespace",
			code: "from opentelemetry import trace\ntrace.get_tracer('x')\n",
			want: map[string]int{"opentelemetry-api": 1},
		},
		{
			name: "from namespace with alias",
			code: "from opentelemetry import trace as t, sdk\nt.get_tracer('x')\nt.get_span()\nsdk.f()\n",
			want: map[string]int{"opentelemetry-api": 2, "opentelemetry-sdk": 1},
		},
		{
			name: "try import",
			code: "try:\n    from opentelemetry import trace\nexcept ImportError:\n    trace = None\n",
			want: map[string]int{"opentelemetry-api": 1},
		},
		{
			name: "type checking only",
			code: "if TYPE_CHECKING:\n    from opentelemetry import trace\nimport opentelemetry.sdk\n",
			want: map[string]int{"opentelemetry-sdk": 0},
		},
		{
			name: "module nobody ships",
			code: "from opentelemetry import exporter\nimport opentelemetry.sdk\nexporter.f()\n",
			want: map[string]int{"opentelemetry-sdk": 0},
		},
	}
	analyzer := treesitter.NewAnalyzer()
	t.Cleanup(analyzer.Close)
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := make(map[string]int)
			for name, c := range runNamespaceDiet(t, analyzer, map[string]string{"main.py": tt.code}, wheels) {
				if c.ImportFileCount > 0 {
					got[name] = c.CallSiteCount
				}
			}
			if !maps.Equal(got, tt.want) {
				t.Errorf("call sites = %v, want %v", got, tt.want)
			}
		})
	}
}

// When the shared analysis matches nothing, no dependency gets an unused
// verdict. A match found only by the namespace analysis must not change that.
func TestRun_PythonNamespaceMatchAloneLeavesOthersUnjudged(t *testing.T) {
	const useProtobuf = "from google.protobuf.message import Message\nMessage()\n"
	wheels := map[string][]string{
		"protobuf": {"google.protobuf"},
		"requests": nil,
		"flask":    nil,
	}
	tests := []struct {
		name       string
		code       string
		wantUnused map[string]bool
	}{
		{
			name:       "only the namespace analysis matches",
			code:       useProtobuf,
			wantUnused: map[string]bool{"protobuf": false, "requests": false, "flask": false},
		},
		{
			name:       "the shared analysis matches too",
			code:       useProtobuf + "import flask\nflask.Flask('x')\n",
			wantUnused: map[string]bool{"protobuf": false, "requests": true, "flask": false},
		},
	}
	analyzer := treesitter.NewAnalyzer()
	t.Cleanup(analyzer.Close)
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := runNamespaceDiet(t, analyzer, map[string]string{"main.py": tt.code}, wheels)
			unused := make(map[string]bool)
			for name, c := range got {
				unused[name] = c.IsUnused
			}
			if !maps.Equal(unused, tt.wantUnused) {
				t.Errorf("IsUnused = %v, want %v", unused, tt.wantUnused)
			}
			if got["protobuf"].CallSiteCount != 1 {
				t.Errorf("protobuf calls = %d, want 1", got["protobuf"].CallSiteCount)
			}
			if got["requests"].ImportFileCount != 0 {
				t.Errorf("requests imports = %d, want 0", got["requests"].ImportFileCount)
			}
		})
	}
}

func TestRun_PythonNamespaceIgnoresOtherLanguages(t *testing.T) {
	analyzer := treesitter.NewAnalyzer()
	t.Cleanup(analyzer.Close)
	got := runNamespaceDiet(t, analyzer, map[string]string{
		"main.py": "import requests\nrequests.get('x')\n",
		"main.js": "import fs from \"node:fs\";\nfs.readFileSync(\"x\");\n",
	}, map[string][]string{"requests": {"requests"}, "acme-addon": {"node.fs"}})
	if c := got["acme-addon"]; !c.IsUnused || c.CallSiteCount != 0 {
		t.Errorf("acme-addon = %+v, want unused: node:fs is a JavaScript import", c)
	}
	if got["requests"].CallSiteCount != 1 {
		t.Errorf("requests = %+v, want 1 call", got["requests"])
	}
}

// TestRun_PythonNamespaceNeverReducesCredit checks that dotted wheel names only
// add credit: every dependency keeps at least the files and calls it gets from
// the rules that ignore them. Those rules are written out in topLevelRuleCredit.
func TestRun_PythonNamespaceNeverReducesCredit(t *testing.T) {
	wheels := map[string][]string{
		"protobuf":             {"google.protobuf"},
		"google-cloud-storage": {"google", "google.cloud.storage"},
		"google":               {"googlesearch"},
		// The pinned release still ships acme.storage; the latest does not.
		"acme-core":  {"acme", "acme.auth"},
		"acme-extra": {"acme", "acme.extra", "acme.storage"},
		// ns.core defines storage in ns/__init__.py; ns-storage ships ns/storage.py.
		"ns.core":    {"ns"},
		"ns-storage": {"ns", "ns.storage"},
		"ns.client":  {"ns", "ns.client", "ns.other"},
		"ns-api":     {"ns.api"},
		// a.b.d is reachable after "import a.b.c" when a.b.c imports it.
		"a-c": {"a", "a.b.c"},
		"a-d": {"a", "a.b.d"},
	}
	statements := []struct {
		code   string
		module string // the module path the import statement names
		calls  int
	}{
		{"from google.protobuf.json_format import MessageToDict\nMessageToDict(m)\n", "google.protobuf.json_format", 1},
		{"import google.protobuf\ngoogle.protobuf.f()\n", "google.protobuf", 1},
		{"from google import protobuf\nprotobuf.f()\nprotobuf.g()\n", "google", 2},
		{"from google.cloud import storage as gcs\ngcs.Client()\n", "google.cloud", 1},
		{"from acme import storage\nstorage.open()\n", "acme", 1},
		{"import acme.storage as s\ns.open()\n", "acme.storage", 1},
		{"from ns import storage\nstorage()\n", "ns", 1},
		{"from ns import client, other\nclient.connect()\nother.run()\n", "ns", 2},
		{"import ns.client as c\nc.connect()\n", "ns.client", 1},
		{"from ns import api\napi.f()\n", "ns", 1},
		{"import a.b.c\na.b.d.f()\n", "a.b.c", 1},
		{"from a.b import d\nd.f()\n", "a.b", 1},
	}

	analyzer := treesitter.NewAnalyzer()
	t.Cleanup(analyzer.Close)
	names := slices.Sorted(maps.Keys(wheels))
	for i, first := range names {
		for _, second := range names[i:] {
			present := map[string][]string{first: wheels[first], second: wheels[second]}
			for _, st := range statements {
				got := runNamespaceDiet(t, analyzer, map[string]string{"main.py": st.code}, present)
				for _, name := range topLevelRuleCredit(st.module, present) {
					if c := got[name]; c.IsUnused || c.ImportFileCount < 1 || c.CallSiteCount < st.calls {
						t.Errorf("deps %v, %q: %s has %d files and %d calls, want at least 1 and %d",
							present, st.code, name, c.ImportFileCount, c.CallSiteCount, st.calls)
					}
				}
			}
		}
	}
}

// topLevelRuleCredit returns the distributions credited with an import of
// module when only top-level wheel names are used: match the guessed names,
// look up the wheels of the unmatched distributions, match again with both.
// The module of "from a.b import c" is "a.b".
func topLevelRuleCredit(module string, wheels map[string][]string) []string {
	owners := make(map[string][]string) // import name -> distributions
	for name := range wheels {
		for _, guess := range buildPyPIImportPaths(name) {
			owners[guess] = append(owners[guess], name)
		}
	}
	match := func() []string {
		if found, ok := owners[module]; ok {
			return found
		}
		if found, ok := owners[strings.Split(module, ".")[0]]; ok {
			return found
		}
		best := ""
		for name := range owners {
			if strings.HasPrefix(module, name+".") && len(name) > len(best) {
				best = name
			}
		}
		return owners[best]
	}
	matched := match()
	for name, found := range wheels {
		if slices.Contains(matched, name) {
			continue
		}
		for _, n := range found {
			if !strings.Contains(n, ".") {
				owners[n] = append(owners[n], name)
			}
		}
	}
	return match()
}
