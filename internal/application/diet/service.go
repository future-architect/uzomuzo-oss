// Package diet orchestrates the 4-phase dependency diet analysis pipeline.
package diet

import (
	"context"
	"fmt"
	"log/slog"
	"maps"
	"math"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/future-architect/uzomuzo-oss/internal/application"
	domain "github.com/future-architect/uzomuzo-oss/internal/domain/analysis"
	domaindiet "github.com/future-architect/uzomuzo-oss/internal/domain/diet"
	"github.com/package-url/packageurl-go"
)

// SourceAnalyzer abstracts static analysis of source code against dependencies.
type SourceAnalyzer interface {
	// AnalyzeCoupling scans the source tree and returns coupling data per PURL.
	// importPaths maps PURL -> []string of import paths for that ecosystem.
	AnalyzeCoupling(ctx context.Context, sourceRoot string, importPaths map[string][]string) (map[string]*domaindiet.CouplingAnalysis, error)
	// AnalyzePythonModuleCoupling reads only Python files. modules maps PURL ->
	// dotted module names; "a.b" also matches "from a import b".
	AnalyzePythonModuleCoupling(ctx context.Context, sourceRoot string, modules map[string][]string) (map[string]*domaindiet.CouplingAnalysis, error)
	// AnalyzeJavaPackageCoupling reads only Java files and, unlike AnalyzeCoupling,
	// matches wildcard imports of one-word packages. packages maps PURL -> known
	// package or class names, matched with their case; "a.B" also matches
	// "import a.*".
	AnalyzeJavaPackageCoupling(ctx context.Context, sourceRoot string, importPaths, packages map[string][]string) (map[string]*domaindiet.CouplingAnalysis, error)
}

// GraphAnalyzer abstracts dependency graph analysis from an SBOM.
type GraphAnalyzer interface {
	AnalyzeGraph(ctx context.Context, sbomData []byte) (*domaindiet.GraphResult, error)
}

// PyPIImportResolver resolves Python import names from wheel metadata.
// This is the fallback used when heuristic import path guessing fails.
type PyPIImportResolver interface {
	// ResolveImportNames fetches the actual Python import names for a PyPI
	// package by downloading and inspecting the smallest wheel file.
	// It may return an error if metadata lookup, wheel download, or inspection
	// fails. Callers should treat such errors as non-fatal fallback failures
	// (graceful degradation) and continue with heuristic guesses or an empty
	// result when appropriate. A dotted name is a module inside a namespace
	// package ("google.protobuf").
	ResolveImportNames(ctx context.Context, packageName string) ([]string, error)
}

// DietInput contains the inputs for a diet analysis run.
type DietInput struct {
	SBOMData   []byte
	SBOMPath   string
	SourceRoot string // empty = skip source analysis
	// ToolDeps is a set of module paths declared in go.mod tool directives
	// (Go 1.24+). These are dev/CI executables that intentionally have zero
	// source imports and should not be flagged as unused.
	ToolDeps map[string]struct{}
}

// Service orchestrates the 4-phase diet pipeline.
type Service struct {
	graphAnalyzer   GraphAnalyzer
	sourceAnalyzer  SourceAnalyzer     // nil = skip source analysis
	pypiResolver    PyPIImportResolver // nil = skip wheel fallback
	analysisService *application.AnalysisService
}

// NewService creates a new diet service.
func NewService(
	graphAnalyzer GraphAnalyzer,
	sourceAnalyzer SourceAnalyzer,
	pypiResolver PyPIImportResolver,
	analysisService *application.AnalysisService,
) *Service {
	return &Service{
		graphAnalyzer:   graphAnalyzer,
		sourceAnalyzer:  sourceAnalyzer,
		pypiResolver:    pypiResolver,
		analysisService: analysisService,
	}
}

// Run executes the full 4-phase diet pipeline.
func (s *Service) Run(ctx context.Context, input DietInput) (*domaindiet.DietPlan, error) {
	// Phase 1: Graph analysis
	slog.Info("Phase 1: Analyzing dependency graph from SBOM")
	graphResult, err := s.graphAnalyzer.AnalyzeGraph(ctx, input.SBOMData)
	if err != nil {
		return nil, fmt.Errorf("graph analysis failed: %w", err)
	}
	// Filter workspace-local packages (npm monorepo internals) before analysis.
	preFilterCount := len(graphResult.DirectDeps)
	graphResult.DirectDeps = filterWorkspaceDeps(graphResult.DirectDeps)

	slog.Info("Phase 1 complete",
		"direct", len(graphResult.DirectDeps),
		"totalTransitive", graphResult.TotalTransitive,
		"workspaceDepsFiltered", preFilterCount-len(graphResult.DirectDeps),
	)

	// Phase 2 & 3: run concurrently (both only depend on graphResult from Phase 1)
	var couplingResults map[string]*domaindiet.CouplingAnalysis
	var healthResults map[string]*domain.Analysis
	var wg sync.WaitGroup

	wg.Add(1)
	go func() {
		defer wg.Done()
		// Phase 2: Static analysis (optional)
		if s.sourceAnalyzer != nil && input.SourceRoot != "" {
			slog.Info("Phase 2: Analyzing source code coupling", "source", input.SourceRoot)
			importPaths := buildImportPaths(graphResult.DirectDeps)
			var couplingErr error
			couplingResults, couplingErr = s.sourceAnalyzer.AnalyzeCoupling(ctx, input.SourceRoot, importPaths)
			if couplingErr != nil {
				slog.Warn("Phase 2 failed, continuing without coupling data", "error", couplingErr)
				couplingResults = nil
			} else if len(couplingResults) == 0 {
				slog.Warn("Phase 2: no imports matched any dependency — verify --source points to the correct directory", "source", input.SourceRoot)
			} else {
				slog.Info("Phase 2 complete", "analyzed", len(couplingResults))
			}

			// Phase 2.5: Wheel-based fallback for PyPI packages with zero matches.
			// Gate on couplingErr (not couplingResults) because AnalyzeCoupling
			// returns (nil, nil) when no imports matched — that nil map is exactly
			// the scenario the wheel fallback should recover from.
			var namespacePaths map[string][]string
			if s.pypiResolver != nil && couplingErr == nil {
				var retryPaths map[string][]string
				retryPaths, namespacePaths = s.resolveUnmatchedPyPI(ctx, graphResult.DirectDeps, couplingResults)
				if len(retryPaths) > 0 {
					slog.Info("Phase 2.5: Retrying coupling with wheel-resolved import names", "count", len(retryPaths))

					// Build combined importPaths (original heuristic + wheel-resolved)
					// so AnalyzeCoupling sees the full dependency set and collision
					// attribution stays consistent with Phase 2.
					combinedImportPaths := make(map[string][]string, len(importPaths))
					for purl, paths := range importPaths {
						copiedPaths := make([]string, len(paths))
						copy(copiedPaths, paths)
						combinedImportPaths[purl] = copiedPaths
					}
					for purl, paths := range retryPaths {
						seen := make(map[string]struct{}, len(combinedImportPaths[purl])+len(paths))
						mergedPaths := make([]string, 0, len(combinedImportPaths[purl])+len(paths))
						for _, p := range combinedImportPaths[purl] {
							if _, ok := seen[p]; ok {
								continue
							}
							seen[p] = struct{}{}
							mergedPaths = append(mergedPaths, p)
						}
						for _, p := range paths {
							if _, ok := seen[p]; ok {
								continue
							}
							seen[p] = struct{}{}
							mergedPaths = append(mergedPaths, p)
						}
						combinedImportPaths[purl] = mergedPaths
					}

					retryCoupling, retryErr := s.sourceAnalyzer.AnalyzeCoupling(ctx, input.SourceRoot, combinedImportPaths)
					if retryErr != nil {
						slog.Warn("Phase 2.5 failed, continuing with heuristic results", "error", retryErr)
					} else {
						couplingResults = retryCoupling
						slog.Info("Phase 2.5 complete", "resolved", len(retryCoupling))
					}
				}
			}
			if couplingErr == nil {
				measured := couplingResults != nil
				couplingResults = s.addNamespaceCoupling(ctx, input.SourceRoot, namespacePaths, couplingResults)
				couplingResults = s.addMavenJarCoupling(ctx, input.SourceRoot, graphResult.DirectDeps, couplingResults)
				if !measured {
					leaveUnjudged(graphResult.DirectDeps, couplingResults)
				}
			}
		} else {
			slog.Info("Phase 2: Skipped (no source root provided)")
		}
	}()

	wg.Add(1)
	go func() {
		defer wg.Done()
		// Phase 3: Health signals
		slog.Info("Phase 3: Fetching health signals", "count", len(graphResult.DirectDeps))
		healthResults = make(map[string]*domain.Analysis)
		if s.analysisService != nil && len(graphResult.DirectDeps) > 0 {
			var healthErr error
			healthResults, healthErr = s.analysisService.ProcessBatchPURLs(ctx, graphResult.DirectDeps)
			if healthErr != nil {
				slog.Warn("Health signal fetch failed, continuing without health data", "error", healthErr)
				healthResults = make(map[string]*domain.Analysis)
			}
		}
		slog.Info("Phase 3 complete", "fetched", len(healthResults))
	}()

	wg.Wait()
	failedMaliciousChecks := 0
	for _, a := range healthResults {
		if a != nil && a.MaliciousState != nil && a.MaliciousState.Status == domain.MaliciousStatusLookupFailed {
			failedMaliciousChecks++
		}
	}
	if failedMaliciousChecks > 0 {
		slog.Warn("malicious check incomplete: OSV lookup failed for dependencies", "count", failedMaliciousChecks)
	}
	if unknown := domain.CountDependencyAdvisoryAgeUnknown(healthResults); unknown > 0 {
		slog.Warn("dependency advisory age check incomplete: OSV lookup failed; these packages may be EOL-Effective", "count", unknown)
	}
	warnCVSS4LookupFailures(healthResults)

	// Phase 4: Scoring and prioritization
	slog.Info("Phase 4: Computing scores and ranking")
	maxExclusive := 0
	for _, purl := range graphResult.DirectDeps {
		if metrics := graphResult.Metrics[purl]; metrics != nil {
			maxExclusive = max(maxExclusive, metrics.ExclusiveTransitiveCount)
		}
	}
	entries := s.buildEntries(graphResult, couplingResults, healthResults, maxExclusive, input.ToolDeps)
	domaindiet.RankEntries(entries)
	summary := domaindiet.ComputeSummary(entries, graphResult.TotalTransitive)

	plan := &domaindiet.DietPlan{
		Entries:    entries,
		Summary:    summary,
		SBOMPath:   input.SBOMPath,
		SourceRoot: input.SourceRoot,
		AnalyzedAt: time.Now(),
	}

	slog.Info("Diet analysis complete",
		"entries", len(entries),
		"easyWins", summary.EasyWins,
		"unusedDirect", summary.UnusedDirect,
	)

	return plan, nil
}

// warnCVSS4LookupFailures reports, as one count of analyses, advisories whose
// OSV v4 lookup failed or exceeded the request budget. See ADR-0037.
func warnCVSS4LookupFailures(analyses map[string]*domain.Analysis) {
	if failed := domain.CountCVSS4LookupFailures(analyses); failed > 0 {
		slog.Warn("CVSS v4 severity check incomplete: OSV lookup failed or ran out of time budget for advisories of these packages; a package's own unscored advisory still counts as possibly HIGH, but an unscored dependency advisory may hide an EOL-Effective result", "count", failed)
	}
}

func (s *Service) buildEntries(
	graph *domaindiet.GraphResult,
	coupling map[string]*domaindiet.CouplingAnalysis,
	health map[string]*domain.Analysis,
	maxExclusive int,
	toolDeps map[string]struct{},
) []domaindiet.DietEntry {
	entries := make([]domaindiet.DietEntry, 0, len(graph.DirectDeps))
	for _, purl := range graph.DirectDeps {
		entry := domaindiet.DietEntry{
			PURL:     purl,
			Relation: domaindiet.RelationDirect,
		}

		entry.Name, entry.Ecosystem, entry.Version = parsePURLParts(purl)

		// Check if this dependency is a Go tool directive dep.
		if toolDeps != nil {
			if _, ok := toolDeps[entry.Name]; ok {
				entry.Scope = domaindiet.ScopeTool
			}
		}

		// Check if this dependency is a Maven runtime dep (reflection-loaded).
		if entry.Scope == "" && entry.Ecosystem == "maven" {
			if _, ok := mavenRuntimeDeps[strings.ToLower(entry.Name)]; ok {
				entry.Scope = domaindiet.ScopeRuntime
			}
		}

		if m, ok := graph.Metrics[purl]; ok {
			entry.Graph = *m
		}

		if coupling != nil {
			if c, ok := coupling[purl]; ok {
				entry.Coupling = *c
			} else {
				entry.Coupling = domaindiet.CouplingAnalysis{IsUnused: true}
			}
		}

		// Non-static-import scopes (tool directives, runtime/reflection deps)
		// intentionally have zero source imports. Override IsUnused so they are
		// not flagged as trivial removals, and provide a minimal synthetic
		// coupling signal so downstream scoring does not treat them as zero-effort.
		if entry.Scope == domaindiet.ScopeTool || entry.Scope == domaindiet.ScopeRuntime {
			if entry.Coupling.IsUnused {
				entry.Coupling.IsUnused = false
			}
			if entry.Coupling.ImportFileCount == 0 &&
				entry.Coupling.CallSiteCount == 0 &&
				entry.Coupling.APIBreadth == 0 {
				entry.Coupling.APIBreadth = 1
			}
		}

		if a, ok := health[purl]; ok && a != nil {
			entry.Health = computeHealthSignals(a)
		} else {
			entry.Health = domaindiet.HealthSignals{HealthRisk: 0.5} // unknown = moderate
		}

		entry.Scores = domaindiet.ComputeImpactScore(
			entry.Graph, entry.Coupling, entry.Health, maxExclusive,
		)

		entries = append(entries, entry)
	}
	return entries
}

func computeHealthSignals(a *domain.Analysis) domaindiet.HealthSignals {
	h := domaindiet.HealthSignals{
		OverallScore: a.OverallScore,
	}

	// Map EOL state to health signals.
	// domain.EOLEndOfLife is the terminal state; we use FinalMaintenanceStatus()
	// to get the refined label (EOL-Confirmed vs EOL-Effective).
	switch a.EOL.State {
	case domain.EOLEndOfLife:
		h.IsEOL = true
		ms := a.FinalMaintenanceStatus()
		h.MaintenanceStatus = ms.String()
		h.HealthRisk = 0.9
		if ms == domain.LabelEOLEffective {
			h.HealthRisk = 0.85
		}
	case domain.EOLScheduled:
		h.MaintenanceStatus = domain.LabelEOLScheduled.String()
		h.HealthRisk = 0.7
	default:
		ms := a.FinalMaintenanceStatus()
		h.MaintenanceStatus = ms.String()
		h.HealthRisk = 0.2
		// Elevate risk for non-active statuses
		switch ms {
		case domain.LabelStalled:
			h.IsStalled = true
			h.HealthRisk = 0.6
		case domain.LabelLegacySafe:
			h.HealthRisk = 0.4
		case domain.LabelReviewNeeded:
			h.HealthRisk = 0.5
		}
	}

	// Check repo state for archived/stalled
	if a.RepoState != nil {
		if a.RepoState.IsArchived {
			h.MaintenanceStatus = domaindiet.MaintenanceStatusArchived
			h.HealthRisk = math.Max(h.HealthRisk, 0.85)
		}
		if a.RepoState.DaysSinceLastCommit > 365 {
			h.IsStalled = true
			h.HealthRisk = math.Max(h.HealthRisk, 0.6)
		}
	}
	if a.Malicious() {
		h.HealthRisk = 1
	}

	// Vulnerability info from the latest version detail
	if a.ReleaseInfo != nil {
		if vd := a.ReleaseInfo.LatestVersionDetail(); vd != nil {
			for _, adv := range vd.Advisories {
				h.VulnerabilityCount++
				if score, known := adv.EffectiveSeverityScore(); known && score > h.MaxCVSSScore {
					h.MaxCVSSScore = score
				}
			}
			if h.VulnerabilityCount > 0 {
				h.HasVulnerabilities = true
				h.HealthRisk = math.Min(h.HealthRisk+h.MaxCVSSScore/10.0*0.2, 1.0)
			}
		}
	}

	// Low Scorecard score increases risk
	if a.OverallScore > 0 {
		h.HealthRisk = math.Min(h.HealthRisk+(1.0-a.OverallScore/10.0)*0.1, 1.0)
	}

	return h
}

// parsePURLParts extracts name, ecosystem, version from a PURL string.
func parsePURLParts(purlStr string) (name, ecosystem, version string) {
	parsed, err := packageurl.FromString(purlStr)
	if err != nil {
		return purlStr, "", ""
	}
	n := parsed.Name
	if parsed.Namespace != "" {
		n = parsed.Namespace + "/" + parsed.Name
	}
	return n, parsed.Type, parsed.Version
}

// resolveUnmatchedPyPI identifies PyPI PURLs that had zero coupling matches
// and attempts to resolve their import names via wheel metadata. Returns
// two maps of PURL → resolved import paths: top-level names for a retry
// AnalyzeCoupling call, and modules inside namespace packages for
// addNamespaceCoupling.
func (s *Service) resolveUnmatchedPyPI(
	ctx context.Context,
	directDeps []string,
	couplingResults map[string]*domaindiet.CouplingAnalysis,
) (topLevel, namespaced map[string][]string) {
	topLevel = make(map[string][]string)
	namespaced = make(map[string][]string)
	for _, purl := range directDeps {
		parsed, err := packageurl.FromString(purl)
		if err != nil || parsed.Type != "pypi" {
			continue
		}
		// Only retry packages that got zero matches from heuristic paths.
		if _, found := couplingResults[purl]; found {
			continue
		}
		names, resolveErr := s.pypiResolver.ResolveImportNames(ctx, parsed.Name)
		if resolveErr != nil {
			slog.Debug("pypi_wheel: resolve failed, skipping", "package", parsed.Name, "error", resolveErr)
			continue
		}
		for _, name := range names {
			if strings.Contains(name, ".") {
				namespaced[purl] = append(namespaced[purl], name)
			} else {
				topLevel[purl] = append(topLevel[purl], name)
			}
		}
	}
	return topLevel, namespaced
}

// addNamespaceCoupling adds results for the PURLs in paths that coupling does
// not have yet. It is a separate analysis, not more names for the retry: there,
// "google.protobuf" would take imports away from the packages known only as
// "google", and nothing proves that those do not provide the module (#548).
func (s *Service) addNamespaceCoupling(
	ctx context.Context,
	sourceRoot string,
	paths map[string][]string,
	coupling map[string]*domaindiet.CouplingAnalysis,
) map[string]*domaindiet.CouplingAnalysis {
	return addUnmatchedCoupling(ctx, sourceRoot, paths, coupling, s.sourceAnalyzer.AnalyzePythonModuleCoupling)
}

// addMavenJarCoupling adds results for the Maven dependencies that coupling
// does not have yet, using mavenJarPackages and, for "import scala.*", one-word
// packages. Like addNamespaceCoupling it is a
// separate analysis: in the shared one, a name such as "graphql" would also match
// JavaScript and Python imports and change what those are credited to (#547).
func (s *Service) addMavenJarCoupling(
	ctx context.Context,
	sourceRoot string,
	directDeps []string,
	coupling map[string]*domaindiet.CouplingAnalysis,
) map[string]*domaindiet.CouplingAnalysis {
	var mavenDeps []string
	for _, purl := range directDeps {
		if _, ecosystem, _ := parsePURLParts(purl); ecosystem == "maven" {
			mavenDeps = append(mavenDeps, purl)
		}
	}
	importPaths := buildImportPaths(mavenDeps)
	isOneWord := func(path string) bool { return !strings.Contains(path, ".") }
	unmatched := make(map[string][]string)
	for _, purl := range mavenDeps {
		name, _, _ := parsePURLParts(purl)
		packages := mavenJarPackages[strings.ToLower(name)]
		if len(packages) > 0 || slices.ContainsFunc(importPaths[purl], isOneWord) {
			unmatched[purl] = packages
		}
	}
	return addUnmatchedCoupling(ctx, sourceRoot, unmatched, coupling,
		func(ctx context.Context, sourceRoot string, packages map[string][]string) (map[string]*domaindiet.CouplingAnalysis, error) {
			// importPaths has all Maven dependencies so that a longer groupId still
			// wins: io.reactivex.rxjava3 is not a use of RxJava 2 ("io.reactivex").
			return s.sourceAnalyzer.AnalyzeJavaPackageCoupling(ctx, sourceRoot, importPaths, packages)
		})
}

// addUnmatchedCoupling runs analyze for the PURLs in paths that coupling does
// not have yet and adds their results. Existing results are never changed.
func addUnmatchedCoupling(
	ctx context.Context,
	sourceRoot string,
	paths map[string][]string,
	coupling map[string]*domaindiet.CouplingAnalysis,
	analyze func(context.Context, string, map[string][]string) (map[string]*domaindiet.CouplingAnalysis, error),
) map[string]*domaindiet.CouplingAnalysis {
	maps.DeleteFunc(paths, func(purl string, _ []string) bool {
		_, found := coupling[purl]
		return found
	})
	if len(paths) == 0 {
		return coupling
	}
	added, err := analyze(ctx, sourceRoot, paths)
	if err != nil {
		slog.Warn("Phase 2.5 analysis of unmatched dependencies failed, continuing without it", "error", err)
		return coupling
	}
	maps.DeleteFunc(added, func(purl string, _ *domaindiet.CouplingAnalysis) bool {
		_, wanted := paths[purl]
		return !wanted
	})
	if len(added) == 0 {
		return coupling
	}
	if coupling == nil {
		return added
	}
	maps.Copy(coupling, added)
	return coupling
}

// leaveUnjudged gives every dependency missing from coupling an empty result,
// which buildEntries does not report as unused. It is for projects where the
// shared analysis matched nothing: that yields no unused verdicts, and a few
// results added afterwards do not show that the other dependencies are unused.
func leaveUnjudged(directDeps []string, coupling map[string]*domaindiet.CouplingAnalysis) {
	if coupling == nil {
		return
	}
	for _, purl := range directDeps {
		if _, ok := coupling[purl]; !ok {
			coupling[purl] = &domaindiet.CouplingAnalysis{}
		}
	}
}
