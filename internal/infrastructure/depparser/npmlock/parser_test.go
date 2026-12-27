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
//   - eslint, dev-or-optional: development scope
//   - from-git, from-tarball: not from a registry
//   - linked, tool: local folders
var wantV3 = map[string]depparser.DependencyRelation{
	"pkg:npm/%40babel/runtime@7.24.0": depparser.RelationDirect,
	"pkg:npm/accepts@1.3.8":           depparser.RelationTransitive,
	"pkg:npm/bundled@1.2.0":           depparser.RelationTransitive,
	"pkg:npm/express@4.18.2":          depparser.RelationDirect,
	"pkg:npm/fsevents@2.3.3":          depparser.RelationDirect,
	// An npm alias is reported under the real package name.
	"pkg:npm/lodash@4.17.21": depparser.RelationDirect,
	// A direct devDependency that express also needs in production.
	"pkg:npm/ms@2.1.3":          depparser.RelationDirect,
	"pkg:npm/private-lib@2.0.0": depparser.RelationDirect,
	// Declared by a workspace, not by the root project.
	"pkg:npm/semver@7.5.4": depparser.RelationTransitive,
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
	var logs bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })

	if _, err := (&Parser{}).Parse(context.Background(), data); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		`development dependencies are not evaluated" count=2`, // eslint, dev-or-optional
		`workspaces and linked folders are not evaluated" count=2`,
		`packages="[from-git@3.0.0 from-tarball@1.0.0]"`,
	} {
		if !strings.Contains(logs.String(), want) {
			t.Errorf("log misses %s:\n%s", want, logs.String())
		}
	}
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
		{"truncated", `{"lockfileVersion": 3, "packages": {"node_modules/a": {"version": "1.0.0"}`, "invalid lockfile JSON"},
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
