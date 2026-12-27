package pypi

import (
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestExtractImportNamesFromWheel_Namespace(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name  string
		files map[string]string
		want  []string
	}{
		{
			name: "protobuf: no top_level.txt and no google/__init__.py",
			files: map[string]string{
				"google/_upb/_message.abi3.so":         "",
				"google/protobuf/__init__.py":          "",
				"google/protobuf/internal/__init__.py": "",
				"google/protobuf/json_format.py":       "",
				"protobuf-7.37.1.dist-info/RECORD":     "google/protobuf/__init__.py,,\n",
			},
			want: []string{"google._upb._message", "google.protobuf"},
		},
		{
			name: "nested namespace, and a loose module that does not claim its directory",
			files: map[string]string{
				"google/cloud/tasks/__init__.py": "",
				"google/cloud/version.py":        "",
				"google/cloud/version.pyi":       "",
				"tasks-1.0.dist-info/WHEEL":      "",
			},
			want: []string{"google.cloud.tasks", "google.cloud.version"},
		},
		{
			name: "regular package next to a namespace",
			files: map[string]string{
				"vertexai/__init__.py":            "",
				"vertexai/data/helper.py":         "",
				"google/genai/__init__.py":        "",
				"vertexai-1.0.dist-info/RECORD":   "vertexai/__init__.py,,\n",
				"vertexai-1.0.dist-info/METADATA": "",
			},
			want: []string{"vertexai", "google.genai"},
		},
		{
			name: "top_level.txt is used as is",
			files: map[string]string{
				"google/cloud/storage/__init__.py":                    "",
				"google_cloud_storage-3.18.2.dist-info/top_level.txt": "google\n",
			},
			want: []string{"google"},
		},
		{
			name: "empty top_level.txt counts as missing",
			files: map[string]string{
				"ns/plugin.py":                          "",
				"ns_plugin-1.0.dist-info/top_level.txt": "\n",
			},
			want: []string{"ns.plugin"},
		},
		{
			name: "extension modules, but not other shared libraries",
			files: map[string]string{
				"ns/a.so":                              "",
				"ns/b.cpython-311-x86_64-linux-gnu.so": "",
				"ns/c.abi3.so":                         "",
				"ns/d.pyd":                             "",
				"ns/e.cp311-win_amd64.pyd":             "",
				"ns/libcodec.debug.so":                 "",
				"ns/libssl.so.3":                       "",
				"ns/f.debug.pyd":                       "",
			},
			want: []string{"ns.a", "ns.b", "ns.c", "ns.d", "ns.e"},
		},
		{
			name: "files that cannot be imported, and tests shipped by accident",
			files: map[string]string{
				"ns/mod/__init__.py":        "",
				"ns/api/tool.debug.py":      "",
				"ns/not-importable/x.py":    "",
				"tests/test_mod.py":         "",
				"ns_mod-1.0.dist-info/x.py": "",
			},
			want: []string{"ns.mod"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := extractImportNamesFromWheel(buildTestWheel(t, tt.files)); !slices.Equal(got, tt.want) {
				t.Errorf("names = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestExtractImportNamesFromWheel_DeepNames(t *testing.T) {
	t.Parallel()
	deep := strings.Repeat("a/", 30000)
	files := map[string]string{"ns/plugin.py": "", "pkg/" + deep + "m.py": "", "b/c/__init__.py": "", "b/c/" + deep + "m.py": ""}
	for i := range 40 {
		files[deep+"m"+strconv.Itoa(i)+".py"] = ""
	}
	start := time.Now()
	got := extractImportNamesFromWheel(buildTestWheel(t, files))
	if want := []string{"b.c", "ns.plugin"}; !slices.Equal(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}
	if took := time.Since(start); took > 5*time.Second {
		t.Errorf("took %v; the work per name must not grow with its depth", took)
	}
}
