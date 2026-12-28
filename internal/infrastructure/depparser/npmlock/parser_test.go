package npmlock

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/future-architect/uzomuzo-oss/internal/domain/depparser"
)

// wantV3 is what testdata/v3.json yields. The entries it leaves out:
//   - eslint: a development dependency
//   - from-git, from-tarball: not from a registry
//   - linked, tool: local folders
var wantV3 = map[string]depparser.DependencyRelation{
	"pkg:npm/%40babel/runtime@7.24.0": depparser.RelationDirect,
	"pkg:npm/accepts@1.3.8":           depparser.RelationTransitive,
	"pkg:npm/bundled@1.2.0":           depparser.RelationTransitive,
	// Needed by a development and an optional dependency.
	"pkg:npm/dev-or-optional@1.0.0": depparser.RelationTransitive,
	"pkg:npm/express@4.18.2":        depparser.RelationDirect,
	"pkg:npm/fsevents@2.3.3":        depparser.RelationDirect,
	// An npm alias is reported under the real package name.
	"pkg:npm/lodash@4.17.21": depparser.RelationDirect,
	// A direct devDependency that express also needs in production.
	"pkg:npm/ms@2.1.3":          depparser.RelationDirect,
	"pkg:npm/private-lib@2.0.0": depparser.RelationDirect,
	// Declared by a workspace.
	"pkg:npm/semver@7.5.4": depparser.RelationDirect,
}

func TestParser_Parse(t *testing.T) {
	v3, err := os.ReadFile(filepath.Join("testdata", "v3.json"))
	if err != nil {
		t.Fatal(err)
	}
	var minified bytes.Buffer
	if err := json.Compact(&minified, v3); err != nil {
		t.Fatal(err)
	}
	// npm keeps the indentation of package.json.
	var tabbed bytes.Buffer
	if err := json.Indent(&tabbed, minified.Bytes(), "", "\t"); err != nil {
		t.Fatal(err)
	}

	tests := []struct {
		name string
		data []byte
		want map[string]depparser.DependencyRelation
	}{
		{"v3 as npm writes it", v3, wantV3},
		{"v3 minified", minified.Bytes(), wantV3},
		{"v3 indented with tabs", tabbed.Bytes(), wantV3},
		{
			"v2 reads packages, not the v1 dependencies tree",
			[]byte(`{
  "name": "example-app",
  "lockfileVersion": 2,
  "requires": true,
  "packages": {
    "": {
      "dependencies": {
        "express": "^4.18.2"
      }
    },
    "node_modules/express": {
      "version": "4.18.2",
      "resolved": "https://registry.npmjs.org/express/-/express-4.18.2.tgz"
    }
  },
  "dependencies": {
    "express": {
      "version": "4.18.2",
      "resolved": "https://registry.npmjs.org/express/-/express-4.18.2.tgz"
    },
    "only-in-v1-tree": {
      "version": "1.0.0"
    }
  }
}
`),
			map[string]depparser.DependencyRelation{"pkg:npm/express@4.18.2": depparser.RelationDirect},
		},
		{
			"fields in another order than npm writes",
			[]byte(`{"packages": {
    "node_modules/a": {
      "dependencies": {
        "version": "^2.0.0"
      },
      "engines": {
        "node": ">=18"
      },
      "version": "1.0.0"
    },
    "node_modules/version": {
      "version": "2.0.0"
    },
    "": {
      "dependencies": {
        "a": "^1.0.0"
      }
    }
  },
  "lockfileVersion": 3
}`),
			map[string]depparser.DependencyRelation{"pkg:npm/a@1.0.0": depparser.RelationDirect, "pkg:npm/version@2.0.0": depparser.RelationTransitive},
		},
		{
			"a scope named like the install folder",
			[]byte(`{"lockfileVersion": 3, "packages": {
				"": {"dependencies": {"@node_modules/demo": "1", "@scope/node_modules": "1", "demo": "1"}},
				"node_modules/@scope/node_modules": {"version": "1.0.0"},
				"node_modules/@node_modules/demo": {"version": "1.0.0"},
				"node_modules/demo": {"version": "1.0.0"}}}`),
			map[string]depparser.DependencyRelation{"pkg:npm/%40node_modules/demo@1.0.0": depparser.RelationDirect, "pkg:npm/%40scope/node_modules@1.0.0": depparser.RelationDirect, "pkg:npm/demo@1.0.0": depparser.RelationDirect},
		},
		{
			"project without dependencies",
			[]byte(`{"lockfileVersion": 3, "packages": {"": {"name": "example-app"}}}`),
			map[string]depparser.DependencyRelation{},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			deps, err := (&Parser{}).Parse(context.Background(), tt.data)
			if err != nil {
				t.Fatal(err)
			}
			if len(deps) != len(tt.want) {
				t.Errorf("%d dependencies, want %d without duplicates: %+v", len(deps), len(tt.want), deps)
			}
			got := make(map[string]depparser.DependencyRelation, len(deps))
			for _, d := range deps {
				got[d.PURL] = d.Relation
				if d.Ecosystem != "npm" || d.Name == "" || d.Version == "" {
					t.Errorf("incomplete dependency: %+v", d)
				}
			}
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("got  %v\nwant %v", got, tt.want)
			}
		})
	}
}

// The packages left out must not disappear silently.
func TestParser_Parse_LogsWhatIsLeftOut(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("testdata", "v3.json"))
	if err != nil {
		t.Fatal(err)
	}
	logs := captureLogs(t)

	if _, err := (&Parser{}).Parse(context.Background(), data); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		`development dependencies are not evaluated" count=1`, // eslint
		`workspaces and linked folders are not evaluated themselves, only their dependencies" count=2`,
		`packages="[from-git@3.0.0 from-tarball@1.0.0]"`,
	} {
		if !strings.Contains(logs.String(), want) {
			t.Errorf("log misses %s:\n%s", want, logs.String())
		}
	}
}

// Only "resolved" decides whether a package is evaluated. What a package.json asks
// for adds a warning at most.
func TestParser_Parse_PackageSource(t *testing.T) {
	const (
		direct     = depparser.RelationDirect
		transitive = depparser.RelationTransitive
		registry   = "https://registry.npmjs.org/a/-/a-1.0.0.tgz"
	)
	tests := []struct {
		name      string
		packages  string
		want      map[string]depparser.DependencyRelation
		wantURL   string // packages in the warning about URL requests
		wantOmits string // packages in the warning about git and local files
	}{
		{
			"requested by URL",
			`"": {"dependencies": {"a": "https://example.com/a.tgz", "b": "npm:c@1", "d": "latest"}},
			"node_modules/a": {"version": "1.0.0", "resolved": "https://example.com/a.tgz"},
			"node_modules/b": {"name": "c", "version": "1.0.0"},
			"node_modules/d": {"version": "1.0.0"}`,
			map[string]depparser.DependencyRelation{"pkg:npm/a@1.0.0": direct, "pkg:npm/c@1.0.0": direct, "pkg:npm/d@1.0.0": direct}, "a@1.0.0", "",
		},
		{
			"requested by a URL that Go cannot parse",
			`"": {"dependencies": {"a": "https://example.com/a.tgz#100%"}},
			"node_modules/a": {"version": "1.0.0", "resolved": "https://example.com/a.tgz#100%"}`,
			map[string]depparser.DependencyRelation{"pkg:npm/a@1.0.0": direct}, "a@1.0.0", "",
		},
		{
			"requested by URL and fetched from a mirror",
			`"": {"dependencies": {"a": "https://archives.example/vendor/a.tgz?rev=7"}},
			"node_modules/a": {"version": "1.0.0", "resolved": "https://mirror.example/vendor/a.tgz"}`,
			map[string]depparser.DependencyRelation{"pkg:npm/a@1.0.0": direct}, "a@1.0.0", "",
		},
		{
			"a URL that an override replaced with a registry version",
			`"": {"dependencies": {"b": "1"}},
			"node_modules/a": {"version": "1.0.0", "resolved": "` + registry + `"},
			"node_modules/b": {"version": "1.0.0", "dependencies": {"a": "https://example.com/a.tgz"}}`,
			map[string]depparser.DependencyRelation{"pkg:npm/a@1.0.0": transitive, "pkg:npm/b@1.0.0": direct}, "a@1.0.0", "",
		},
		{
			"a peer dependency on another registry's tarball that npm did not use",
			`"": {"dependencies": {"a": "1.0.0", "b": "1"}},
			"node_modules/a": {"version": "1.0.0", "resolved": "` + registry + `"},
			"node_modules/b": {"version": "1.0.0", "peerDependencies": {"a": "https://registry.yarnpkg.com/a/-/a-1.0.0.tgz"}}`,
			map[string]depparser.DependencyRelation{"pkg:npm/a@1.0.0": direct, "pkg:npm/b@1.0.0": direct}, "a@1.0.0", "",
		},
		{
			"a peer dependency on git next to a version",
			`"": {"dependencies": {"a": "^1.0.0"}, "peerDependencies": {"a": "git+ssh://git@github.com:example/a.git"}},
			"node_modules/a": {"version": "1.0.0", "resolved": "` + registry + `"}`,
			map[string]depparser.DependencyRelation{"pkg:npm/a@1.0.0": direct}, "a@1.0.0", "",
		},
		{
			"bundled packages have no resolved value",
			`"": {"dependencies": {"b": "1"}},
			"node_modules/b": {"version": "1.0.0", "dependencies": {"a": "github:example/a", "c": "1"}},
			"node_modules/b/node_modules/a": {"version": "1.0.0", "inBundle": true},
			"node_modules/b/node_modules/c": {"version": "1.0.0", "inBundle": true}`,
			map[string]depparser.DependencyRelation{"pkg:npm/a@1.0.0": transitive, "pkg:npm/b@1.0.0": direct, "pkg:npm/c@1.0.0": transitive}, "a@1.0.0", "",
		},
		{
			"a second copy is requested by URL",
			`"": {"dependencies": {"a": "1", "b": "1"}},
			"node_modules/a": {"version": "1.0.0", "resolved": "` + registry + `"},
			"node_modules/b": {"version": "1.0.0", "dependencies": {"a": "https://example.com/a.tgz"}},
			"node_modules/b/node_modules/a": {"version": "1.0.0", "resolved": "https://example.com/a.tgz"}`,
			map[string]depparser.DependencyRelation{"pkg:npm/a@1.0.0": direct, "pkg:npm/b@1.0.0": direct}, "a@1.0.0", "",
		},
		{
			"a direct git package does not make its registry namesake direct",
			`"": {"dependencies": {"a": "github:example/a", "b": "1"}},
			"node_modules/a": {"version": "1.0.0", "resolved": "git+ssh://git@github.com/example/a.git#abc"},
			"node_modules/b": {"version": "1.0.0", "dependencies": {"a": "1"}},
			"node_modules/b/node_modules/a": {"version": "1.0.0", "resolved": "` + registry + `"}`,
			map[string]depparser.DependencyRelation{"pkg:npm/a@1.0.0": transitive, "pkg:npm/b@1.0.0": direct}, "", "a@1.0.0",
		},
		{
			"a dependency of a local tarball without a version",
			`"": {"dependencies": {"local": "file:local.tgz"}},
			"node_modules/local": {"resolved": "file:local.tgz", "dependencies": {"a": "https://example.com/a.tgz"}},
			"node_modules/a": {"version": "1.0.0", "resolved": "https://example.com/a.tgz"}`,
			map[string]depparser.DependencyRelation{"pkg:npm/a@1.0.0": transitive}, "a@1.0.0", "",
		},
		{
			"a link to an installed package",
			`"": {"dependencies": {"a": "1.0.0", "copy": "file:node_modules/a"}},
			"node_modules/a": {"version": "1.0.0", "resolved": "` + registry + `"},
			"node_modules/copy": {"resolved": "node_modules/a", "link": true}`,
			map[string]depparser.DependencyRelation{"pkg:npm/a@1.0.0": direct}, "a@1.0.0", "",
		},
		{
			"links to an installed package that only another package requires by version",
			`"": {"dependencies": {"copy": "file:node_modules/second", "b": "1"}},
			"node_modules/copy": {"resolved": "node_modules/second", "link": true},
			"node_modules/second": {"resolved": "node_modules/a", "link": true},
			"node_modules/a": {"version": "1.0.0", "integrity": "sha512-AAAA"},
			"node_modules/b": {"version": "1.0.0", "dependencies": {"a": "1"}}`,
			map[string]depparser.DependencyRelation{"pkg:npm/a@1.0.0": direct, "pkg:npm/b@1.0.0": direct}, "a@1.0.0", "",
		},
		{
			"file names without a slash or a colon",
			`"": {"dependencies": {"a": "1", "b": "1", "c": "1.x"}, "peerDependencies": {"a": "a.tgz", "b": "B.TAR.GZ"}},
			"node_modules/a": {"version": "1.0.0"},
			"node_modules/b": {"version": "1.0.0"},
			"node_modules/c": {"version": "1.0.0"}`,
			map[string]depparser.DependencyRelation{"pkg:npm/a@1.0.0": direct, "pkg:npm/b@1.0.0": direct, "pkg:npm/c@1.0.0": direct}, "a@1.0.0 b@1.0.0", "",
		},
		{
			"a linked folder inside another project's node_modules",
			`"": {"dependencies": {"b": "file:../other/node_modules/lib"}},
			"../other/node_modules/lib": {"version": "1.0.0", "dependencies": {"a": "1"}},
			"../other/node_modules/lib/node_modules/a": {"version": "1.0.0"},
			"node_modules/b": {"resolved": "../other/node_modules/lib", "link": true}`,
			map[string]depparser.DependencyRelation{"pkg:npm/a@1.0.0": direct}, "", "",
		},
		{
			"a link to a package installed inside a workspace, without its registry URL",
			`"": {"dependencies": {"b": "file:app/node_modules/a"}},
			"app": {"dependencies": {"a": "1"}},
			"app/node_modules/a": {"version": "1.0.0", "integrity": "sha512-AAAA"},
			"node_modules/b": {"resolved": "app/node_modules/a", "link": true}`,
			map[string]depparser.DependencyRelation{"pkg:npm/a@1.0.0": direct}, "a@1.0.0", "",
		},
		{
			"a linked folder inside the project whose path looks installed",
			`"": {"dependencies": {"b": "file:vendor/node_modules/lib"}},
			"vendor/node_modules/lib": {"version": "1.0.0", "dependencies": {"a": "1"}},
			"vendor/node_modules/lib/node_modules/a": {"version": "1.0.0"},
			"node_modules/b": {"resolved": "vendor/node_modules/lib", "link": true}`,
			map[string]depparser.DependencyRelation{"pkg:npm/a@1.0.0": direct}, "", "",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			logs := captureLogs(t)
			deps, err := (&Parser{}).Parse(context.Background(), []byte(`{"lockfileVersion": 3, "packages": {`+tt.packages+`}}`))
			if err != nil {
				t.Fatal(err)
			}
			got := make(map[string]depparser.DependencyRelation, len(deps))
			for _, d := range deps {
				got[d.PURL] = d.Relation
			}
			if len(deps) != len(tt.want) || !reflect.DeepEqual(got, tt.want) {
				t.Errorf("got  %v\nwant %v", got, tt.want)
			}
			for message, packages := range map[string]string{"the installed code may differ": tt.wantURL, "are not evaluated, because registry data": tt.wantOmits} {
				var got, want []string
				for line := range strings.Lines(logs.String()) {
					if strings.Contains(line, "level=WARN") && strings.Contains(line, message) {
						_, list, _ := strings.Cut(strings.ReplaceAll(strings.TrimSpace(line), `"`, ""), "packages=")
						got = append(got, list)
					}
				}
				if packages != "" {
					want = []string{"[" + packages + "]"}
				}
				if !reflect.DeepEqual(got, want) {
					t.Errorf("warnings %q list %q, want %q", message, got, want)
				}
			}
		})
	}
}

func TestParser_Parse_ViaParents(t *testing.T) {
	// The nested copy of c belongs to b, so a does not pull it in, although both
	// have a copy of x@1.0.0. A git package is not evaluated but still named as a
	// parent.
	data := []byte(`{"lockfileVersion": 3, "packages": {
		"": {"dependencies": {"a": "1", "b": "1", "g": "github:example/g"}},
		"node_modules/a": {"version": "1.0.0", "dependencies": {"x": "1", "alias": "npm:real@1"}},
		"node_modules/x": {"version": "1.0.0", "dependencies": {"c": "*"}},
		"node_modules/alias": {"name": "real", "version": "1.0.0"},
		"node_modules/b": {"version": "1.0.0", "dependencies": {"x": "1"}},
		"node_modules/b/node_modules/x": {"version": "1.0.0", "dependencies": {"c": "*"}},
		"node_modules/b/node_modules/c": {"version": "2.0.0"},
		"node_modules/c": {"version": "1.0.0"},
		"node_modules/g": {"version": "1.0.0", "resolved": "git+ssh://git@github.com/example/g.git#abc", "dependencies": {"c": "1"}}}}`)
	deps, err := (&Parser{}).Parse(context.Background(), data)
	if err != nil {
		t.Fatal(err)
	}
	if len(deps) != 6 {
		t.Errorf("%d dependencies, want 6 without duplicates: %+v", len(deps), deps)
	}
	got := make(map[string][]string)
	for _, d := range deps {
		got[d.PURL] = d.ViaParents
	}
	want := map[string][]string{
		"pkg:npm/a@1.0.0":    nil,
		"pkg:npm/b@1.0.0":    nil,
		"pkg:npm/c@1.0.0":    {"a", "g"},
		"pkg:npm/c@2.0.0":    {"b"},
		"pkg:npm/real@1.0.0": {"a"},
		"pkg:npm/x@1.0.0":    {"a", "b"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got  %v\nwant %v", got, want)
	}
}

func TestParser_Parse_WarnsAboutIncompleteLockfile(t *testing.T) {
	tests := []struct {
		name    string
		data    string
		wantLog string // "" means no warning
	}{
		{
			"required package without an entry",
			`{"lockfileVersion": 3, "packages": {"": {"dependencies": {"gone": "^1.0.0"}, "peerDependencies": {"gone": "2"}}}}`,
			"packages=[gone@^1.0.0]",
		},
		{
			"optional and peer packages may be absent",
			`{"lockfileVersion": 3, "packages": {"": {"optionalDependencies": {"a": "1"}, "peerDependencies": {"b": "1"}}}}`,
			"",
		},
		{
			"link to a folder without an entry",
			`{"lockfileVersion": 3, "packages": {"": {"dependencies": {"lib": "file:packages/lib"}}, "node_modules/lib": {"resolved": "packages/lib", "link": true}}}`,
			"paths=[node_modules/lib]",
		},
		{
			"link without a target",
			`{"lockfileVersion": 3, "packages": {"": {"dependencies": {"lib": "file:packages/lib"}}, "node_modules/lib": {"link": true}}}`,
			"paths=[node_modules/lib]",
		},
		{
			"link to a link that leads to a folder",
			`{"lockfileVersion": 3, "packages": {"": {}, "node_modules/a": {"resolved": "node_modules/b", "link": true}, "node_modules/b": {"resolved": "lib", "link": true}, "lib": {}}}`,
			"",
		},
		{
			"link to a link without an entry behind it",
			`{"lockfileVersion": 3, "packages": {"": {}, "node_modules/a": {"resolved": "node_modules/b", "link": true}, "node_modules/b": {"resolved": "lib", "link": true}}}`,
			`linked folders have no entry, so their dependencies are not evaluated; the lockfile may be out of date" paths="[node_modules/a node_modules/b]"`,
		},
		{
			"link to itself",
			`{"lockfileVersion": 3, "packages": {"": {"dependencies": {"lib": "file:lib"}}, "node_modules/lib": {"resolved": "node_modules/lib", "link": true}}}`,
			`links that only point to each other are ignored" paths=[node_modules/lib]`,
		},
		{
			"git package that is only a development dependency",
			`{"lockfileVersion": 3, "packages": {"": {"devDependencies": {"a": "github:example/a"}}, "node_modules/a": {"version": "1.0.0", "dev": true, "resolved": "git+ssh://git@github.com/example/a.git#abc"}}}`,
			"packages=[a@1.0.0]",
		},
		{
			"entry without a version",
			`{"lockfileVersion": 3, "packages": {"": {}, "node_modules/a": {"resolved": "https://registry.npmjs.org/a/-/a-1.0.0.tgz"}}}`,
			"paths=[node_modules/a]",
		},
		{
			"install path without a package name",
			`{"lockfileVersion": 3, "packages": {"": {}, "node_modules/@scope": {"version": "1.0.0"}}}`,
			"paths=[node_modules/@scope]",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			logs := captureLogs(t)
			deps, err := (&Parser{}).Parse(context.Background(), []byte(tt.data))
			if err != nil || len(deps) != 0 {
				t.Fatalf("deps = %v, err = %v", deps, err)
			}
			if tt.wantLog != "" && !strings.Contains(logs.String(), "level=WARN") {
				t.Errorf("logs = %q, want a warning", logs.String())
			}
			if tt.wantLog == "" && strings.Contains(logs.String(), "level=WARN") || !strings.Contains(logs.String(), tt.wantLog) {
				t.Errorf("logs = %q, want %q", logs.String(), tt.wantLog)
			}
		})
	}
}

func captureLogs(t *testing.T) *bytes.Buffer {
	t.Helper()
	var logs bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })
	return &logs
}

func TestParser_Parse_Unsupported(t *testing.T) {
	tests := []struct {
		name    string
		data    string
		wantErr string
	}{
		{"v1", `{"lockfileVersion": 1, "dependencies": {"express": {"version": "4.18.2"}}}`, "npm install --package-lock-only"},
		{"no lockfileVersion", `{"packages": {}}`, "lockfileVersion 0 is not supported"},
		{"future version", `{"lockfileVersion": 4, "packages": {}}`, "lockfileVersion 4 is not supported"},
		{"no packages section", `{"lockfileVersion": 3}`, `no "packages" section`},
		{"no root entry", `{"lockfileVersion": 3, "packages": {"node_modules/a": {"version": "1.0.0"}}}`, "no entry for the root project"},
		{"truncated", `{"lockfileVersion": 3, "packages": {"node_modules/a": {"version": "1.0.0"}`, "invalid lockfile JSON"},
		{"merge conflict", "{\n<<<<<<< HEAD\n  \"lockfileVersion\": 3\n}", "invalid lockfile JSON"},
		{"empty", ``, "invalid lockfile JSON"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			deps, err := (&Parser{}).Parse(context.Background(), []byte(tt.data))
			if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Fatalf("deps = %v, err = %v, want an error with %q", deps, err, tt.wantErr)
			}
		})
	}
}
