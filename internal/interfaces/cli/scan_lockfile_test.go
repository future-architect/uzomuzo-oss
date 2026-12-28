package cli

import (
	"context"
	"log/slog"
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/future-architect/uzomuzo-oss/internal/application"
	scanapp "github.com/future-architect/uzomuzo-oss/internal/application/scan"
	"github.com/future-architect/uzomuzo-oss/internal/domain/depparser"
	"github.com/future-architect/uzomuzo-oss/internal/domain/scan"
	infradepparser "github.com/future-architect/uzomuzo-oss/internal/infrastructure/depparser"
	"github.com/future-architect/uzomuzo-oss/internal/infrastructure/depparser/npmlock"
)

// onePackageParser returns one direct dependency without a declaration line.
type onePackageParser struct{ purl string }

func (p onePackageParser) FormatName() string { return p.purl }
func (p onePackageParser) Parse(context.Context, []byte) ([]depparser.ParsedDependency, error) {
	return []depparser.ParsedDependency{{PURL: p.purl, Relation: depparser.RelationDirect}}, nil
}

func TestRunScanAutoDetect_PicksFile(t *testing.T) {
	parsers := map[string]depparser.DependencyParser{
		"gomod":   onePackageParser{"pkg:golang/example.com/a@v1.0.0"},
		"npmlock": onePackageParser{"pkg:npm/a@1.0.0"},
	}
	const notice = "scan: reading go.mod only; package-lock.json is also in this directory (use --file package-lock.json to scan it)\n"
	tests := []struct {
		name       string
		files      []string
		wantInputs []string
		wantNotice bool
		wantErr    string
	}{
		{"go.mod only", []string{"go.mod"}, []string{"pkg:golang/example.com/a@v1.0.0"}, false, ""},
		{"package-lock.json only", []string{"package-lock.json"}, []string{"pkg:npm/a@1.0.0"}, false, ""},
		{"both", []string{"go.mod", "package-lock.json"}, []string{"pkg:golang/example.com/a@v1.0.0"}, true, ""},
		{"neither", []string{"yarn.lock"}, nil, false, "no go.mod or package-lock.json found"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Chdir(t.TempDir())
			for _, f := range tt.files {
				if err := os.WriteFile(f, []byte("content"), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			source := &sarifInputSource{}
			svc, err := scanapp.NewService(application.NewAnalysisService(source))
			if err != nil {
				t.Fatal(err)
			}
			var runErr error
			_, stderr := captureStdoutStderr(t, func() {
				runErr = runScanAutoDetect(context.Background(), svc, ScanOptions{Format: FormatTable}, parsers, scan.FailPolicy{})
			})
			if tt.wantErr == "" && runErr != nil {
				t.Fatal(runErr)
			}
			if tt.wantErr != "" && (runErr == nil || !strings.Contains(runErr.Error(), tt.wantErr)) {
				t.Fatalf("err = %v, want %q", runErr, tt.wantErr)
			}
			if !reflect.DeepEqual(source.inputs, tt.wantInputs) {
				t.Errorf("evaluated %v, want %v", source.inputs, tt.wantInputs)
			}
			if got := strings.Contains(stderr, notice); got != tt.wantNotice {
				t.Errorf("notice on stderr = %v, want %v:\n%s", got, tt.wantNotice, stderr)
			}
		})
	}
}

// A lockfile finding has no line, so SARIF points at the file, as for an SBOM.
func TestPackageLockSARIFLocation(t *testing.T) {
	t.Chdir(t.TempDir())
	if err := os.WriteFile("package-lock.json", []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	svc, err := scanapp.NewService(application.NewAnalysisService(&sarifInputSource{}))
	if err != nil {
		t.Fatal(err)
	}
	parser := onePackageParser{"pkg:npm/a@1.0.0"}
	parsers := map[string]depparser.DependencyParser{"npmlock": parser}
	detect := func(string, map[string]depparser.DependencyParser) (depparser.DependencyParser, []byte, error) {
		return parser, []byte("{}"), nil
	}
	tests := []struct {
		name string
		run  func() error
	}{
		{"auto-detect", func() error {
			return runScanAutoDetect(context.Background(), svc, ScanOptions{Format: FormatSARIF}, parsers, scan.FailPolicy{})
		}},
		{"--file", func() error {
			opts := ScanOptions{Format: FormatSARIF, ProcessingOptions: ProcessingOptions{Filename: "package-lock.json"}}
			return runScanFile(context.Background(), svc, opts, parsers, scan.FailPolicy{}, detect, nil, nil, scanapp.ActionsConfig{})
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			log, err := captureSARIF(t, tt.run)
			if err != nil {
				t.Fatal(err)
			}
			if len(log.Runs) != 1 || len(log.Runs[0].Results) != 1 {
				t.Fatalf("runs = %+v", log.Runs)
			}
			locs := log.Runs[0].Results[0].Locations
			if len(locs) != 1 || locs[0].PhysicalLocation.ArtifactLocation.URI != "package-lock.json" || locs[0].PhysicalLocation.Region != nil {
				t.Errorf("locations = %+v, want package-lock.json without a region", locs)
			}
		})
	}
}

// The real detector and parser, with both ways to name the file.
func TestPackageLockEndToEnd(t *testing.T) {
	data, err := os.ReadFile("../../infrastructure/depparser/testdata/npm/package-lock.json")
	if err != nil {
		t.Fatal(err)
	}
	t.Chdir(t.TempDir())
	if err := os.WriteFile("package-lock.json", data, 0o600); err != nil {
		t.Fatal(err)
	}
	parsers := map[string]depparser.DependencyParser{"npmlock": &npmlock.Parser{}}
	for _, name := range []string{"auto-detect", "--file"} {
		t.Run(name, func(t *testing.T) {
			source := &sarifInputSource{}
			svc, err := scanapp.NewService(application.NewAnalysisService(source))
			if err != nil {
				t.Fatal(err)
			}
			opts := ScanOptions{Format: FormatTable}
			captureStdoutStderr(t, func() {
				if name == "--file" {
					opts.Filename = "package-lock.json"
					err = runScanFile(context.Background(), svc, opts, parsers, scan.FailPolicy{}, infradepparser.DetectFileParser, nil, nil, scanapp.ActionsConfig{})
				} else {
					err = runScanAutoDetect(context.Background(), svc, opts, parsers, scan.FailPolicy{})
				}
			})
			if err != nil {
				t.Fatal(err)
			}
			if want := []string{"pkg:npm/express@4.18.2"}; !reflect.DeepEqual(source.inputs, want) {
				t.Errorf("evaluated %v, want %v", source.inputs, want)
			}
		})
	}
}

// --fail-on passes when nothing was evaluated, so the notice must not depend on
// the log level.
func TestPackageLockNothingEvaluatedNotice(t *testing.T) {
	const notice = "scan: 0 dependencies evaluated from package-lock.json"
	policy, err := scan.ParseFailPolicy("eol-confirmed")
	if err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name string
		data string
		want int
	}{
		{"only development dependencies", `{"lockfileVersion": 3, "packages": {"": {"devDependencies": {"a": "1"}}, "node_modules/a": {"version": "1.0.0", "dev": true}}}`, 1},
		{"one production dependency", `{"lockfileVersion": 3, "packages": {"": {"dependencies": {"a": "1"}}, "node_modules/a": {"version": "1.0.0"}}}`, 0},
	}
	parsers := map[string]depparser.DependencyParser{"npmlock": &npmlock.Parser{}}
	for _, tt := range tests {
		for _, filename := range []string{"", "package-lock.json"} {
			t.Run(tt.name+"/file="+filename, func(t *testing.T) {
				t.Chdir(t.TempDir())
				if err := os.WriteFile("package-lock.json", []byte(tt.data), 0o600); err != nil {
					t.Fatal(err)
				}
				previous := slog.Default()
				slog.SetDefault(slog.New(slog.DiscardHandler))
				t.Cleanup(func() { slog.SetDefault(previous) })
				svc, err := scanapp.NewService(application.NewAnalysisService(&sarifInputSource{}))
				if err != nil {
					t.Fatal(err)
				}
				opts := ScanOptions{Format: FormatTable, ProcessingOptions: ProcessingOptions{Filename: filename}}
				_, stderr := captureStdoutStderr(t, func() {
					if filename == "" {
						err = runScanAutoDetect(context.Background(), svc, opts, parsers, policy)
					} else {
						err = runScanFile(context.Background(), svc, opts, parsers, policy, infradepparser.DetectFileParser, nil, nil, scanapp.ActionsConfig{})
					}
				})
				if err != nil {
					t.Fatal(err)
				}
				if got := strings.Count(stderr, notice); got != tt.want {
					t.Errorf("notices = %d, want %d:\n%s", got, tt.want, stderr)
				}
			})
		}
	}
}
