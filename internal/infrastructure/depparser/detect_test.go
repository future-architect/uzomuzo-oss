package depparser_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/future-architect/uzomuzo-oss/internal/domain/depparser"
	infradepparser "github.com/future-architect/uzomuzo-oss/internal/infrastructure/depparser"
)

// stubParser is a minimal DependencyParser for testing DetectFileParser routing.
type stubParser struct {
	name string
}

func (s *stubParser) Parse(_ context.Context, _ []byte) ([]depparser.ParsedDependency, error) {
	return nil, nil
}

func (s *stubParser) FormatName() string { return s.name }

func TestDetectFileParser(t *testing.T) {
	parsers := map[string]depparser.DependencyParser{
		"gomod":   &stubParser{name: "go.mod"},
		"sbom":    &stubParser{name: "CycloneDX SBOM"},
		"npmlock": &stubParser{name: "package-lock.json"},
	}

	tests := []struct {
		name       string
		filePath   string
		wantParser string // expected FormatName, empty means nil parser
		wantErr    bool
	}{
		{
			name:       "go.mod file",
			filePath:   "testdata/gomod/go.mod",
			wantParser: "go.mod",
		},
		{
			name:       "renamed go.mod detected by content sniffing",
			filePath:   "testdata/gomod/renamed-go.mod",
			wantParser: "go.mod",
		},
		{
			name:       "CycloneDX SBOM JSON",
			filePath:   "testdata/tiny-sbom.json",
			wantParser: "CycloneDX SBOM",
		},
		{
			name:       "package-lock.json",
			filePath:   "testdata/npm/package-lock.json",
			wantParser: "package-lock.json",
		},
		{
			name:       "package.json falls through",
			filePath:   "testdata/npm/package.json",
			wantParser: "",
		},
		{
			name:       "plain text file falls through",
			filePath:   "testdata/purls.input",
			wantParser: "",
		},
		{
			name:     "nonexistent go.mod returns error",
			filePath: "testdata/nonexistent/go.mod",
			wantErr:  true,
		},
		{
			name:     "nonexistent JSON returns error",
			filePath: "testdata/nonexistent.json",
			wantErr:  true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			parser, data, err := infradepparser.DetectFileParser(tt.filePath, parsers)
			if tt.wantErr {
				if err == nil {
					t.Fatal("expected error, got nil")
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}

			if tt.wantParser == "" {
				if parser != nil {
					t.Errorf("expected nil parser, got %q", parser.FormatName())
				}
				if data != nil {
					t.Error("expected nil data when parser is nil")
				}
				return
			}

			if parser == nil {
				t.Fatalf("expected parser %q, got nil", tt.wantParser)
			}
			if parser.FormatName() != tt.wantParser {
				t.Errorf("parser = %q, want %q", parser.FormatName(), tt.wantParser)
			}
			if len(data) == 0 {
				t.Error("expected non-empty data")
			}
		})
	}
}

func TestDetectFileParser_ContentSniffing(t *testing.T) {
	parsers := map[string]depparser.DependencyParser{
		"gomod": &stubParser{name: "go.mod"},
	}

	tests := []struct {
		name       string
		content    string
		wantParser bool
	}{
		{
			name:       "standard go.mod",
			content:    "module example.com/foo\n\ngo 1.21\n",
			wantParser: true,
		},
		{
			name:       "go.mod with leading comment",
			content:    "// Copyright 2024\n\nmodule example.com/foo\n",
			wantParser: true,
		},
		{
			name:       "not a go.mod - PURL list",
			content:    "pkg:npm/express@4.18.2\npkg:npm/lodash@4.17.21\n",
			wantParser: false,
		},
		{
			name:       "not a go.mod - JSON",
			content:    `{"name": "test"}`,
			wantParser: false,
		},
		{
			name:       "empty file",
			content:    "",
			wantParser: false,
		},
		{
			name:       "go.mod with blank lines before module",
			content:    "\n\n\nmodule example.com/bar\n",
			wantParser: true,
		},
		{
			name:       "go.mod with tab after module",
			content:    "module\texample.com/foo\n\ngo 1.21\n",
			wantParser: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tmpFile := filepath.Join(t.TempDir(), "test-file")
			if err := os.WriteFile(tmpFile, []byte(tt.content), 0o644); err != nil {
				t.Fatalf("failed to write temp file: %v", err)
			}

			parser, _, err := infradepparser.DetectFileParser(tmpFile, parsers)
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}

			if tt.wantParser && parser == nil {
				t.Error("expected go.mod parser, got nil")
			}
			if !tt.wantParser && parser != nil {
				t.Errorf("expected nil parser, got %q", parser.FormatName())
			}
		})
	}
}

// The name package-lock.json is decided by the top-level keys, wherever they are.
func TestDetectFileParser_PackageLockContent(t *testing.T) {
	parsers := map[string]depparser.DependencyParser{
		"sbom":    &stubParser{name: "CycloneDX SBOM"},
		"npmlock": &stubParser{name: "package-lock.json"},
	}
	filler := strings.Repeat("x", 600)
	tests := []struct {
		name, data, want string
	}{
		{"nested bomFormat in a lockfile", `{"packages": {"": {"bin": {"bomFormat": "CycloneDX"}, "license": "` + filler + `"}}, "lockfileVersion": 3}`, "package-lock.json"},
		{"bomFormat after the first 512 bytes", `{"components": [{"name": "` + filler + `"}], "bomFormat": "CycloneDX"}`, "CycloneDX SBOM"},
		{"broken JSON", `{`, "package-lock.json"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "package-lock.json")
			if err := os.WriteFile(path, []byte(tt.data), 0o600); err != nil {
				t.Fatal(err)
			}
			parser, data, err := infradepparser.DetectFileParser(path, parsers)
			if err != nil {
				t.Fatal(err)
			}
			if parser == nil || parser.FormatName() != tt.want || string(data) != tt.data {
				t.Errorf("parser = %v, want %s", parser, tt.want)
			}
		})
	}
}

func TestDetectFileParser_MissingParser(t *testing.T) {
	empty := map[string]depparser.DependencyParser{}

	_, _, err := infradepparser.DetectFileParser("testdata/gomod/go.mod", empty)
	if err == nil {
		t.Fatal("expected error for missing gomod parser, got nil")
	}

	_, _, err = infradepparser.DetectFileParser("testdata/tiny-sbom.json", empty)
	if err == nil {
		t.Fatal("expected error for missing sbom parser, got nil")
	}

	_, _, err = infradepparser.DetectFileParser("testdata/npm/package-lock.json", empty)
	if err == nil {
		t.Fatal("expected error for missing package-lock.json parser, got nil")
	}
}
