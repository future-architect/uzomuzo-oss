package cli

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"strings"
	"time"

	"github.com/future-architect/uzomuzo-oss/internal/application"
	scanapp "github.com/future-architect/uzomuzo-oss/internal/application/scan"
	analysispkg "github.com/future-architect/uzomuzo-oss/internal/domain/analysis"
	domainaudit "github.com/future-architect/uzomuzo-oss/internal/domain/audit"
	domaincfg "github.com/future-architect/uzomuzo-oss/internal/domain/config"
	"github.com/future-architect/uzomuzo-oss/internal/domain/depparser"
	domainscan "github.com/future-architect/uzomuzo-oss/internal/domain/scan"
)

// FileDetector inspects a file path and returns the matching parser and file data.
// Returns (nil, nil, nil) when the file is not a recognized structured format.
type FileDetector func(filePath string, parsers map[string]depparser.DependencyParser) (depparser.DependencyParser, []byte, error)

// WorkflowDetector checks whether filePath is a GitHub Actions workflow YAML.
// If it is, it returns (data, true, nil). Otherwise (nil, false, nil).
// The data is the full file content, ready for parsing.
type WorkflowDetector func(filePath string) (data []byte, ok bool, err error)

// WorkflowParser extracts GitHub repository URLs from workflow YAML data.
type WorkflowParser func(data []byte) ([]string, map[string][]depparser.SourceLocation, error)

// ErrScanFailPolicy is returned by RunScan when at least one dependency
// matches the --fail-on or --deny-licenses policy, signaling the caller to exit with code 1.
var ErrScanFailPolicy = errors.New("scan: one or more dependencies matched --fail-on or --deny-licenses policy")

// ScanOptions contains all scan-specific options parsed from CLI flags.
type ScanOptions struct {
	ProcessingOptions

	// ToolVersion is the running binary version reported in SARIF.
	ToolVersion string

	Format              string // "detailed", "table", "json", "csv", "sarif" (empty = smart default)
	FailOnRaw           string // raw --fail-on CSV string
	DenyLicensesRaw     string // raw --deny-licenses CSV string
	ShowOnlyRaw         string // raw --show-only CSV string (ok,caution,replace,review)
	SBOMPath            string // --sbom flag
	ConfigSampleDefault int    // Config-level default sample size (applied only to PURL/URL list files)
	IncludeActions      bool   // --include-actions: scan GitHub Actions referenced by input repos
	ShowTransitive      bool   // --show-transitive: include transitive dependencies in output
	MaintainerDomain    bool   // --maintainer-domain: check npm maintainer e-mail domains

	// renderOptions is filled by RunScan, the runScan* helpers and
	// finalizeScanOutput (TransitiveSkipped), not by callers.
	renderOptions scanRenderOptions
}

// ActionsDiscovererFactory creates an ActionsDiscoverer from the scan service's analysis service.
// This avoids importing infrastructure packages directly in the interfaces layer.
type ActionsDiscovererFactory func(svc *scanapp.Service) (scanapp.ActionsDiscoverer, error)

// RunScan is the entry point for the "scan" subcommand.
//
// Input resolution order:
//  1. --sbom: CycloneDX SBOM JSON (or "-" for stdin)
//  2. --file: go.mod, package-lock.json, SBOM, GitHub Actions workflow YAML, or PURL/URL list file
//  3. Positional args: PURLs or GitHub URLs (direct mode)
//  4. Stdin pipe
//  5. Auto-detect: go.mod, then package-lock.json, in current directory
//
// DDD Layer: Interfaces (CLI handler, delegates to Application)
func RunScan(ctx context.Context, cfg *domaincfg.Config, args []string, opts ScanOptions, parsers map[string]depparser.DependencyParser, detectFile FileDetector, detectWorkflow WorkflowDetector, parseWorkflow WorkflowParser, actionsFactory ActionsDiscovererFactory) error {
	// Parse fail-on policy
	var deny []string
	if strings.TrimSpace(opts.DenyLicensesRaw) != "" {
		deny = strings.Split(opts.DenyLicensesRaw, ",")
	}
	policy, err := domainscan.ParseFailPolicyWithDeny(opts.FailOnRaw, deny)
	if err != nil {
		return fmt.Errorf("parse fail policy: %w", err)
	}
	if policy.NeedsRepositoryState() && cfg.GitHub.Token == "" {
		return fmt.Errorf("--fail-on archived and disabled require GITHUB_TOKEN to read the repository state")
	}
	warnIfNoToken(os.Stderr, cfg.GitHub.Token)

	opts.renderOptions = scanRenderOptions{Policy: policy, ToolVersion: opts.ToolVersion}
	var serviceOptions []application.Option
	if opts.MaintainerDomain {
		serviceOptions = append(serviceOptions, application.WithMaintainerDomain())
	}
	analysisService := createAnalysisService(cfg, serviceOptions...)
	scanService, err := scanapp.NewService(analysisService)
	if err != nil {
		return fmt.Errorf("failed to initialize scan service: %w", err)
	}

	// Build actions config for modes that support --include-actions.
	var actionsCfg scanapp.ActionsConfig
	if opts.IncludeActions {
		if actionsFactory == nil {
			return fmt.Errorf("include actions: actions discoverer factory is required")
		}
		discoverer, err := actionsFactory(scanService)
		if err != nil {
			return fmt.Errorf("include actions: %w", err)
		}
		if discoverer == nil {
			return fmt.Errorf("include actions: actions discoverer factory returned nil")
		}
		actionsCfg = scanapp.ActionsConfig{
			Enabled:        true,
			Discoverer:     discoverer,
			ShowTransitive: opts.ShowTransitive,
		}
	}

	// Route to the appropriate input handler
	switch {
	case opts.SBOMPath != "":
		return runScanSBOM(ctx, scanService, opts, parsers, policy)

	case opts.Filename != "":
		if detectFile == nil {
			return fmt.Errorf("file detector is required for --file mode")
		}
		return runScanFile(ctx, scanService, opts, parsers, policy, detectFile, detectWorkflow, parseWorkflow, actionsCfg)

	case len(args) > 0:
		return runScanDirect(ctx, scanService, args, opts, policy, actionsCfg)

	case !IsStdinTerminal():
		return runScanStdin(ctx, scanService, opts, policy, actionsCfg)

	default:
		return runScanAutoDetect(ctx, scanService, opts, parsers, policy)
	}
}

// runScanSBOM handles --sbom input.
func runScanSBOM(ctx context.Context, svc *scanapp.Service, opts ScanOptions, parsers map[string]depparser.DependencyParser, policy domainscan.FailPolicy) error {
	opts.renderOptions.SBOM = true
	if opts.SBOMPath != "-" {
		opts.renderOptions.ArtifactURI = opts.SBOMPath
	}
	data, err := readSBOMData(opts.SBOMPath)
	if err != nil {
		return err
	}

	parser, ok := parsers["sbom"]
	if !ok {
		return fmt.Errorf("SBOM parser not available")
	}

	result, err := svc.RunFromParser(ctx, parser, data, policy, scanapp.ParserConfig{ShowTransitive: opts.ShowTransitive})
	if err != nil {
		return fmt.Errorf("scan failed: %w", err)
	}

	return finalizeScanOutput(svc, result, opts, len(result.Entries))
}

// runScanFile handles --file input (go.mod, package-lock.json, SBOM, GitHub Actions workflow YAML, or PURL/URL list).
func runScanFile(ctx context.Context, svc *scanapp.Service, opts ScanOptions, parsers map[string]depparser.DependencyParser, policy domainscan.FailPolicy, detectFile FileDetector, detectWorkflow WorkflowDetector, parseWorkflow WorkflowParser, actionsCfg scanapp.ActionsConfig) error {
	filePath := opts.Filename
	opts.renderOptions.ArtifactURI = filePath

	// Try structured format (go.mod / package-lock.json / CycloneDX SBOM) first
	parser, data, err := detectFile(filePath, parsers)
	if err != nil {
		return fmt.Errorf("failed to detect file format for '%s': %w", filePath, err)
	}
	if parser != nil {
		opts.renderOptions.SBOM = parser == parsers["sbom"] || parser == parsers["npmlock"]
		// --sample, --line-range, and --include-actions are only meaningful for
		// PURL/URL list files; reject them for structured formats.
		if opts.SampleSize > 0 {
			return fmt.Errorf("--sample is not supported for %s files", parser.FormatName())
		}
		if opts.LineStart > 0 || opts.LineEnd > 0 {
			return fmt.Errorf("--line-range is not supported for %s files", parser.FormatName())
		}
		if opts.IncludeActions {
			return fmt.Errorf("--include-actions is not supported for %s files", parser.FormatName())
		}
		result, err := svc.RunFromParser(ctx, parser, data, policy, scanapp.ParserConfig{ShowTransitive: opts.ShowTransitive})
		if err != nil {
			return fmt.Errorf("scan failed: %w", err)
		}
		if parser == parsers["npmlock"] {
			writeNoLockfileEntriesNotice(os.Stderr, result)
		}
		return finalizeScanOutput(svc, result, opts, len(result.Entries))
	}

	// Try GitHub Actions workflow YAML before falling back to PURL/URL list.
	if detectWorkflow != nil && parseWorkflow != nil {
		wfData, ok, wfErr := detectWorkflow(filePath)
		if wfErr != nil {
			return fmt.Errorf("failed to read workflow file '%s': %w", filePath, wfErr)
		}
		if ok {
			// --sample, --line-range, and --include-actions are only meaningful for
			// PURL/URL list files; reject them for workflow YAML.
			if opts.SampleSize > 0 {
				return fmt.Errorf("--sample is not supported for workflow files")
			}
			if opts.LineStart > 0 || opts.LineEnd > 0 {
				return fmt.Errorf("--line-range is not supported for workflow files")
			}
			if opts.IncludeActions {
				return fmt.Errorf("--include-actions is not supported for workflow files")
			}
			return runScanWorkflow(ctx, svc, wfData, opts, policy, parseWorkflow)
		}
	}

	// Fall back to PURL/URL list
	return runScanPURLList(ctx, svc, opts, filePath, policy, actionsCfg)
}

// runScanPURLList reads a file as a PURL/URL line list and runs the scan.
func runScanPURLList(ctx context.Context, svc *scanapp.Service, opts ScanOptions, filePath string, policy domainscan.FailPolicy, actionsCfg scanapp.ActionsConfig) error {
	if err := validateLineRange(&opts.ProcessingOptions); err != nil {
		return fmt.Errorf("invalid line range: %w", err)
	}
	purls, githubURLs, locations, err := categorizeFileLines(filePath, opts.ProcessingOptions)
	if err != nil {
		return fmt.Errorf("read PURL/URL list: %w", err)
	}

	// Apply config default sample size only for plain PURL/URL list files
	sampleSize := opts.SampleSize
	if sampleSize == 0 && opts.ConfigSampleDefault > 0 {
		sampleSize = opts.ConfigSampleDefault
	}
	if sampleSize > 0 {
		purls = randomSample(purls, sampleSize)
		githubURLs = randomSample(githubURLs, sampleSize)
	}

	if len(purls) == 0 && len(githubURLs) == 0 {
		return fmt.Errorf("no valid PURLs or GitHub URLs found in file '%s'", filePath)
	}

	result, err := svc.RunFromPURLsWithActions(ctx, purls, githubURLs, policy, actionsCfg)
	if err != nil {
		return fmt.Errorf("scan failed: %w", err)
	}

	attachInputLocations(result, locations)
	return finalizeScanOutput(svc, result, opts, len(purls)+len(githubURLs))
}

// runScanDirect handles positional args (PURLs / GitHub URLs).
func runScanDirect(ctx context.Context, svc *scanapp.Service, args []string, opts ScanOptions, policy domainscan.FailPolicy, actionsCfg scanapp.ActionsConfig) error {
	purls, githubURLs := categorizeInputs(args)
	if len(purls) == 0 && len(githubURLs) == 0 {
		return fmt.Errorf("no valid PURLs or GitHub URLs found in arguments")
	}

	result, err := svc.RunFromPURLsWithActions(ctx, purls, githubURLs, policy, actionsCfg)
	if err != nil {
		return fmt.Errorf("scan failed: %w", err)
	}

	return finalizeScanOutput(svc, result, opts, len(purls)+len(githubURLs))
}

// runScanStdin reads PURLs/GitHub URLs from stdin.
func runScanStdin(ctx context.Context, svc *scanapp.Service, opts ScanOptions, policy domainscan.FailPolicy, actionsCfg scanapp.ActionsConfig) error {
	var lines []string
	scanner := bufio.NewScanner(os.Stdin)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		lines = append(lines, line)
	}
	if err := scanner.Err(); err != nil {
		return fmt.Errorf("failed to read from stdin: %w", err)
	}
	if len(lines) == 0 {
		return fmt.Errorf("no valid input read from stdin")
	}
	slog.Info("Read inputs from stdin", "count", len(lines))

	purls, githubURLs := categorizeInputs(lines)
	if len(purls) == 0 && len(githubURLs) == 0 {
		return fmt.Errorf("no valid PURLs or GitHub URLs found in stdin")
	}

	result, err := svc.RunFromPURLsWithActions(ctx, purls, githubURLs, policy, actionsCfg)
	if err != nil {
		return fmt.Errorf("scan failed: %w", err)
	}

	return finalizeScanOutput(svc, result, opts, len(purls)+len(githubURLs))
}

// autoDetectFile is a dependency file that a scan without arguments looks for.
type autoDetectFile struct {
	name      string
	parserKey string
}

// autoDetectFiles lists the files in the order they are tried.
var autoDetectFiles = []autoDetectFile{
	{name: "go.mod", parserKey: "gomod"},
	{name: "package-lock.json", parserKey: "npmlock"},
}

// runScanAutoDetect scans the first of autoDetectFiles in the current directory
// and tells the user about the ones it did not read.
func runScanAutoDetect(ctx context.Context, svc *scanapp.Service, opts ScanOptions, parsers map[string]depparser.DependencyParser, policy domainscan.FailPolicy) error {
	file, data, err := readAutoDetectFile()
	if err != nil {
		return err
	}
	slog.Info("auto-detected " + file.name + " in current directory")
	writeUnreadFilesNotice(os.Stderr, file.name)
	opts.renderOptions.ArtifactURI = file.name
	opts.renderOptions.SBOM = file.parserKey == "npmlock"

	parser, ok := parsers[file.parserKey]
	if !ok {
		return fmt.Errorf("%s parser not available", file.name)
	}

	result, err := svc.RunFromParser(ctx, parser, data, policy, scanapp.ParserConfig{ShowTransitive: opts.ShowTransitive})
	if err != nil {
		return fmt.Errorf("scan failed: %w", err)
	}

	if file.parserKey == "npmlock" {
		writeNoLockfileEntriesNotice(os.Stderr, result)
	}
	return finalizeScanOutput(svc, result, opts, len(result.Entries))
}

// readAutoDetectFile returns the first of autoDetectFiles that exists in the
// current directory, with its content.
func readAutoDetectFile() (autoDetectFile, []byte, error) {
	for _, f := range autoDetectFiles {
		data, err := os.ReadFile(f.name)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return autoDetectFile{}, nil, fmt.Errorf("failed to read %s: %w", f.name, err)
		}
		return f, data, nil
	}
	return autoDetectFile{}, nil, fmt.Errorf("no input provided and no go.mod or package-lock.json found in current directory; "+
		"%s; run 'uzomuzo scan --help' for usage", sbomHint)
}

// writeUnreadFilesNotice names the other autoDetectFiles in the current
// directory, so that choosing one is not silent. Writes are best-effort: a
// failed notice must not stop the scan.
func writeUnreadFilesNotice(w io.Writer, read string) {
	for _, f := range autoDetectFiles {
		if f.name == read {
			continue
		}
		if _, err := os.Stat(f.name); err != nil {
			continue
		}
		_, _ = fmt.Fprintf(w, "scan: reading %s only; %s is also in this directory (use --file %s to scan it)\n", read, f.name, f.name)
	}
}

// finalizeScanOutput resolves format, renders output, prints rate limit, and returns exit error if needed.
func finalizeScanOutput(svc *scanapp.Service, result *scanapp.Result, opts ScanOptions, inputCount int) error {
	format, err := ResolveFormat(opts.Format, inputCount)
	if err != nil {
		return fmt.Errorf("invalid output format: %w", err)
	}

	showOnly, err := ParseShowOnly(opts.ShowOnlyRaw)
	if err != nil {
		return fmt.Errorf("invalid --show-only filter: %w", err)
	}
	opts.renderOptions.TransitiveSkipped = result.TransitiveSkipped
	displayEntries := filterEntriesByVerdict(result.Entries, showOnly)
	filterActive := showOnly != nil

	var bootstrap *analysispkg.RDAPBootstrapInfo
	if as := svc.AnalysisService(); as != nil {
		bootstrap = as.RDAPBootstrap()
	}
	if err := renderScanOutput(os.Stdout, result.Entries, displayEntries, format, filterActive, bootstrap, opts.renderOptions); err != nil {
		return fmt.Errorf("failed to render output: %w", err)
	}

	writeTransitiveSkippedNotice(os.Stderr, result.TransitiveSkipped)
	writeLicenseDeniedNotice(os.Stderr, result.Entries, opts.renderOptions.Policy)
	writeLicenseUncheckedNotice(os.Stderr, result.Entries, opts.renderOptions.Policy)

	// Print GitHub API rate limit summary
	if as := svc.AnalysisService(); as != nil {
		remaining, resetAt := as.GitHubRateLimitSummary()
		if resetAt != "" {
			resetLocal := resetAt
			if t, err := time.Parse(time.RFC3339, resetAt); err == nil {
				resetLocal = t.Local().Format("15:04 MST")
			}
			fmt.Fprintf(os.Stderr, "GitHub API: remaining=%d, resets at %s\n", remaining, resetLocal)
		}
	}

	if result.HasFailure {
		return ErrScanFailPolicy
	}
	return nil
}

// runScanWorkflow parses a GitHub Actions workflow YAML and evaluates referenced Actions.
func runScanWorkflow(ctx context.Context, svc *scanapp.Service, data []byte, opts ScanOptions, policy domainscan.FailPolicy, parseWorkflow WorkflowParser) error {
	githubURLs, locations, err := parseWorkflow(data)
	if err != nil {
		return fmt.Errorf("failed to parse workflow: %w", err)
	}
	if len(githubURLs) == 0 {
		slog.Info("scan: no supported GitHub Actions references found in workflow; returning empty result")
		return finalizeScanOutput(svc, &scanapp.Result{}, opts, 0)
	}

	slog.Info("scan: found GitHub Actions references in workflow", "count", len(githubURLs))

	result, err := svc.RunFromPURLs(ctx, nil, githubURLs, policy)
	if err != nil {
		return fmt.Errorf("scan failed: %w", err)
	}
	attachInputLocations(result, locations)
	return finalizeScanOutput(svc, result, opts, len(githubURLs))
}

// IsStdinTerminal reports whether stdin is connected to a terminal.
func IsStdinTerminal() bool {
	fi, err := os.Stdin.Stat()
	if err != nil {
		return true
	}
	return fi.Mode()&os.ModeCharDevice != 0
}

func attachInputLocations(result *scanapp.Result, locations map[string][]depparser.SourceLocation) {
	for i := range result.Entries {
		if result.Entries[i].Source == domainaudit.SourceDirect {
			result.Entries[i].Locations = locations[result.Entries[i].PURL]
		}
	}
}

// warnIfNoToken tells the user when a scan runs without GITHUB_TOKEN. It writes to
// stderr so that --format json, csv and sarif output on stdout stays parseable.
func warnIfNoToken(w io.Writer, token string) {
	if token != "" {
		return
	}
	_, _ = fmt.Fprintln(w, "warning: GITHUB_TOKEN is not set, so commit history and repository state are not checked. "+
		"An archived repository can go undetected and some labels are less precise. "+
		"Set it with: export GITHUB_TOKEN=$(gh auth token)") // best effort: a failed warning must not stop the scan
}
