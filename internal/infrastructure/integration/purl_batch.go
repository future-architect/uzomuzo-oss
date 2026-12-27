package integration

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/future-architect/uzomuzo-oss/internal/common"
	"github.com/future-architect/uzomuzo-oss/internal/common/purl"
	domain "github.com/future-architect/uzomuzo-oss/internal/domain/analysis"
	"github.com/future-architect/uzomuzo-oss/internal/infrastructure/depsdev"
)

// AnalyzeFromPURLs efficiently fetches analyses for multiple PURLs using optimized batch processing.
//
// DDD Layer: Infrastructure (external API orchestration & enrichment)
// Responsibilities:
//   - Batch fetch deps.dev details
//   - Populate domain.Analysis aggregates
//   - Enhance with GitHub repo metadata (delegates to enhanceAnalysesWithGitHubBatch)
//   - Emit structured observability metrics
//
// NOTE: This was extracted from service.go to reduce file size and isolate the PURL-centric workflow.
func (s *IntegrationService) AnalyzeFromPURLs(ctx context.Context, purls []string) (map[string]*domain.Analysis, error) {
	return s.analyzeFromPURLs(ctx, purls, false)
}

// AnalyzeFromPURLsWithVersionlessReleaseHistory also fetches release history for versionless npm PURLs.
// See ADR-0030.
func (s *IntegrationService) AnalyzeFromPURLsWithVersionlessReleaseHistory(ctx context.Context, purls []string) (map[string]*domain.Analysis, error) {
	return s.analyzeFromPURLs(ctx, purls, true)
}

func (s *IntegrationService) analyzeFromPURLs(ctx context.Context, purls []string, versionlessReleaseHistory bool) (map[string]*domain.Analysis, error) {
	if len(purls) == 0 {
		return make(map[string]*domain.Analysis), nil
	}

	slog.Debug("starting_purl_batch", "purl_count", len(purls))
	analyses := make(map[string]*domain.Analysis)

	batchResults, err := s.depsdevClient.GetDetailsForPURLs(ctx, purls)
	if err != nil {
		return nil, fmt.Errorf("failed to fetch PURL details in batch: %w", err)
	}

	missingRepoCount := 0
	missingProjectCount := 0
	missingScorecardCount := 0

	for _, p := range purls {
		pkg := s.createPackageFromPURL(p)
		// Preserve user input as OriginalPURL; EffectivePURL starts identical and may diverge
		// later (e.g., version resolution, collapsed coordinate expansion).
		analysis := &domain.Analysis{OriginalPURL: p, EffectivePURL: p, Package: pkg, AnalyzedAt: time.Now()}
		analysis.EnsureCanonical()
		batchResult := batchResults[p]
		newMiss := common.NewResourceNotFoundError
		if batchResult == nil || batchResult.NotFound {
			newMiss = common.NewConfirmedNotFoundError
		}
		if batchResult.HasData() {
			s.populateAnalysisFromBatchResult(ctx, analysis, batchResult)
			// Missing package metadata stays not found for downstream fallbacks. See ADR-0035.
			if batchResult.Package == nil && analysis.Error == nil {
				analysis.Error = newMiss(fmt.Sprintf("package not found in deps.dev: %s", p))
			}
			if analysis.RepoURL == "" {
				missingRepoCount++
			}
			if batchResult.Project == nil && analysis.RepoURL != "" {
				missingProjectCount++
			}
			if batchResult.Project != nil && len(s.extractScorecardChecks(batchResult.Project)) == 0 {
				missingScorecardCount++
			}
		} else {
			analysis.Error = newMiss(fmt.Sprintf("package not found in deps.dev: %s", p))
		}
		analyses[p] = analysis
	}

	// Go vanity repo URL rewrite (best-effort, golang-only).
	// Must run BEFORE GitHub enrichment — the GitHub GraphQL path gates on
	// `github.com` host and silently skips gopkg.in / go.uber.org / k8s.io
	// URLs unless they are first rewritten to their canonical GitHub form.
	// See issue #322.
	s.resolveVanityRepoURLs(ctx, analyses)

	// GitHub enrichment (best-effort)
	if err := s.enhanceAnalysesWithGitHubBatch(ctx, analyses); err != nil {
		slog.Debug("github_enhancement_failed", "error", err)
	}

	// PyPI Summary override (best-effort): for ecosystem=pypi analyses, replace the
	// repo-level Summary with PyPI info.summary — the canonical short field for PyPI
	// packages. Runs after GitHub enrichment so PyPI takes precedence on conflict.
	//
	// Ordering contract for future Repository.Summary writers (issue #316 follow-ups):
	// new per-ecosystem overrides (Maven POM <description>, npm package.json, Cargo.toml)
	// must run AFTER enhanceAnalysesWithGitHubBatch so the package-registry value wins
	// over the repo-level value, and they should be ecosystem-gated like enrichPyPISummary.
	s.enrichPyPISummary(ctx, analyses)

	// Registry-level withdrawal facts (best-effort): record whether the registry
	// reports every published release as yanked. Distinct from RepoState, which
	// describes the source repository. See ADR-0022.
	s.enrichRegistryState(ctx, analyses)

	// OSV.dev lookups (best-effort). One batch first asks which packages, in
	// every OSV-supported ecosystem, have no advisory at all, so the two steps
	// below query only the rest. See ADR-0027.
	s.primeOSVNoAdvisories(ctx, analyses)

	// Advisory-database maintenance facts (best-effort): record whether a
	// third-party advisory curator has flagged the package as unmaintained.
	// Cargo only, and deliberately never an EOL state. See ADR-0025.
	s.enrichAdvisoryDBState(ctx, analyses)

	// Malicious-package advisories (best-effort), every OSV-supported
	// ecosystem. See ADR-0027.
	s.enrichMaliciousState(ctx, analyses)

	// Registry release history (best-effort): npm's publish time for every
	// version, removed ones included, read by the lifecycle assessor to detect a
	// release burst after a long silence. See ADR-0026.
	s.enrichReleaseHistory(ctx, analyses, versionlessReleaseHistory)

	// Manifest-level license fallback (best-effort): when deps.dev and GitHub
	// `licenseInfo` left ProjectLicense or RequestedVersionLicenses missing /
	// non-SPDX, consult the package's own ecosystem manifest. Currently wires
	// Maven pom.xml; NuGet .nuspec and PyPI metadata land in follow-up PRs.
	// Runs after enrichPyPISummary so all upstream license writes are visible.
	s.enrichLicenseFromManifest(ctx, analyses)

	// ClearlyDefined.io safety net (best-effort): after manifest enrichment,
	// consult CD's curated license database for analyses still missing
	// canonical SPDX, or whose RequestedVersionLicenses remain empty / entirely
	// non-SPDX. Runs strictly after the manifest tier so deterministic
	// ecosystem-native results take precedence (per ADR-0018 / issue #354).
	s.enrichLicenseFromClearlyDefined(ctx, analyses)

	// Dependent count + dependency count enrichment (best-effort, parallel).
	// These are independent enrichment steps hitting different deps.dev endpoints,
	// so running them concurrently halves wall-clock time for large batches (30k+ PURLs).
	// depsGraphResults is written inside a goroutine; enrichWg.Wait() establishes
	// a happens-before guarantee so the read after Wait is safe.
	var depsGraphResults map[string]*depsdev.DependenciesResponse
	var enrichWg sync.WaitGroup
	enrichWg.Add(2)
	go func() {
		defer enrichWg.Done()
		s.enrichDependentCounts(ctx, purls, analyses)
	}()
	go func() {
		defer enrichWg.Done()
		// Uses latestReleaseVersion (stable > maxSemver > prerelease) instead of
		// resolvedVersion because catalog DB stores version-agnostic package data;
		// the latest release best represents the current dependency surface for
		// OSS selection.
		depsGraphResults = s.enrichDependencyCounts(ctx, purls, analyses)
	}()
	enrichWg.Wait()

	// Advisory severity enrichment (best-effort).
	// Runs after populateReleaseInfo (via populateAnalysisFromBatchResult) so advisory IDs are available.
	confirmedDirect, direct := s.enrichAdvisorySeverity(ctx, analyses, true)

	// Hex advisories from hex.pm (best-effort). After enrichAdvisorySeverity so
	// deps.dev's zero CVSS3 score and title for Hex GHSA records cannot
	// overwrite the hex.pm v3 score and title.
	s.enrichHexAdvisories(ctx, analyses)

	// Transitive advisory enrichment (best-effort).
	// Reuses dependency graph data from enrichDependencyCounts to avoid redundant API calls.
	// Runs after enrichAdvisorySeverity so direct advisories are already enriched.
	transitive := s.enrichTransitiveAdvisories(ctx, purls, analyses, depsGraphResults, confirmedDirect)
	separateMaintenanceNotices(analyses, direct, transitive)

	total := len(analyses)
	pct := func(n int) float64 {
		if total == 0 {
			return 0
		}
		return float64(n) / float64(total)
	}
	slog.Debug("batch_summary", "total", total,
		"missing_repo_count", missingRepoCount, "missing_repo_pct", pct(missingRepoCount),
		"missing_project_count", missingProjectCount, "missing_project_pct", pct(missingProjectCount),
		"missing_scorecard_count", missingScorecardCount, "missing_scorecard_pct", pct(missingScorecardCount),
	)

	slog.Debug("completed_purl_batch", "count", total, "missing_repo_count", missingRepoCount, "missing_project_count", missingProjectCount, "missing_scorecard_count", missingScorecardCount)
	return analyses, nil
}

// separateMaintenanceNotices partitions Cargo advisories after deduplication. See ADR-0041.
func separateMaintenanceNotices(analyses map[string]*domain.Analysis, direct, transitive map[string]domain.AdvisoryRecord) {
	if len(direct) == 0 && len(transitive) == 0 {
		return
	}
	parser := purl.NewParser()
	for _, a := range analyses {
		if a == nil || a.Package == nil || a.ReleaseInfo == nil {
			continue
		}
		parsed, err := parser.Parse(a.Package.PURL)
		if err != nil || parsed.Ecosystem() != "cargo" || parsed.Namespace() != "" {
			continue
		}
		ri := a.ReleaseInfo
		for i, vd := range []*domain.VersionDetail{ri.StableVersion, ri.MaxSemverVersion} {
			if vd == nil || len(vd.Advisories) == 0 || (i == 1 && vd == ri.StableVersion) {
				continue
			}
			kept, moved := domain.PartitionMaintenanceNotices(strings.TrimSpace(parsed.PackageName()), a.AdvisoryDBState, vd.Advisories, direct, transitive)
			vd.Advisories = kept
			// A second pass sees only survivors and must preserve earlier notices.
			if len(moved) > 0 {
				vd.MaintenanceNotices = moved
			}
		}
	}
}

// enrichDependentCounts fetches dependent counts from deps.dev (npm/Maven/PyPI/Cargo),
// RubyGems, and Packagist, then populates Analysis.Dependents (and the deprecated
// Analysis.DependentCount) for each PURL. Go is not queried. See ADR-0033.
//
// DDD Layer: Infrastructure (parallel processing, best-effort enrichment)
func (s *IntegrationService) enrichDependentCounts(ctx context.Context, purls []string, analyses map[string]*domain.Analysis) {
	// Phase 1: deps.dev batch (npm, Maven, PyPI, Cargo)
	// Use EffectivePURL (versioned) when available, because FetchDependentCount
	// skips versionless PURLs. Build a mapping from effective PURL back to original key.
	effectivePURLs := make([]string, 0, len(purls))
	effectiveToOriginal := make(map[string][]string, len(purls))
	parser := purl.NewParser()
	for _, p := range purls {
		a := analyses[p]
		if a == nil {
			continue
		}
		// FetchDependentCount also skips Go; skipping here avoids building a request for it.
		if a.Package != nil && strings.ToLower(strings.TrimSpace(a.Package.Ecosystem)) == "golang" {
			continue
		}
		ep := a.EffectivePURL
		if ep == "" {
			ep = p
		}
		// FetchDependentCount requires a versioned PURL. If the effective PURL
		// is versionless, inject the resolved version selected earlier by
		// populateReleaseInfo (Package.Version > StableVersion > MaxSemverVersion)
		// using purl.WithVersion to handle qualifiers/subpaths safely.
		if !purl.HasVersion(ep) {
			if v := resolvedVersion(a); v != "" {
				if versioned, err := purl.WithVersion(ep, v); err == nil {
					ep = versioned
				}
			}
		}
		if _, seen := effectiveToOriginal[ep]; !seen {
			effectivePURLs = append(effectivePURLs, ep)
		}
		effectiveToOriginal[ep] = append(effectiveToOriginal[ep], p)
	}
	// Results retain the exact versioned PURL, including qualifiers and subpaths.
	depsdevResults := s.depsdevClient.FetchDependentCountBatch(ctx, effectivePURLs)
	for ep, originalKeys := range effectiveToOriginal {
		resp := depsdevResults[ep]
		if resp == nil {
			continue
		}
		parsed, err := parser.Parse(ep)
		if err != nil {
			slog.Debug("dependents_purl_parse_failed", "purl", ep, "error", err)
			continue
		}
		for _, originalKey := range originalKeys {
			a := analyses[originalKey]
			if a == nil {
				continue
			}
			a.DependentCount = resp.DependentCount
			direct, total := resp.DirectDependentCount, resp.DependentCount
			a.Dependents = &domain.DependentsObservation{Source: domain.DependentsSourceDepsDev, Version: parsed.Version(), Direct: &direct, Total: &total}
		}
	}

	// Phase 2: RubyGems and Packagist (not covered by deps.dev)
	// Duplicate PURLs are skipped, so each goroutine writes to a distinct
	// *Analysis pointer and no mutex is needed for DependentCount and Dependents writes.
	var wg sync.WaitGroup
	seen := make(map[string]struct{}, len(purls))
	for _, p := range purls {
		if _, dup := seen[p]; dup {
			continue
		}
		seen[p] = struct{}{}
		a := analyses[p]
		if a == nil {
			continue
		}
		if a.DependentCount > 0 {
			continue // already populated by deps.dev
		}
		if a.Package == nil {
			continue
		}
		eco := strings.ToLower(strings.TrimSpace(a.Package.Ecosystem))

		switch eco {
		case "gem", "rubygems":
			a.Dependents = nil // deps.dev answers 404 for this ecosystem; only the registry count is reported (ADR-0033)
			if s.rubygemsClient == nil {
				continue
			}
			parsed, err := parser.Parse(p)
			if err != nil {
				continue
			}
			wg.Add(1)
			go func(analysis *domain.Analysis, name string) {
				defer wg.Done()
				count, err := s.rubygemsClient.GetReverseDependencyCount(ctx, name)
				if err != nil {
					slog.Warn("rubygems_dependent_count_failed", "name", name, "error", err)
					return
				}
				if count != nil {
					setRegistryDependents(analysis, domain.DependentsSourceRubyGems, count)
				}
			}(a, parsed.PackageName())

		case "packagist", "composer":
			a.Dependents = nil // deps.dev answers 404 for this ecosystem; only the registry count is reported (ADR-0033)
			if s.packagistClient == nil {
				continue
			}
			parsed, err := parser.Parse(p)
			if err != nil {
				continue
			}
			vendor := parsed.Namespace()
			name := parsed.PackageName()
			if vendor == "" || name == "" {
				continue
			}
			wg.Add(1)
			go func(analysis *domain.Analysis, v, n string) {
				defer wg.Done()
				count, err := s.packagistClient.GetDependentCount(ctx, v, n)
				if err != nil {
					slog.Warn("packagist_dependent_count_failed", "vendor", v, "name", n, "error", err)
					return
				}
				if count != nil {
					setRegistryDependents(analysis, domain.DependentsSourcePackagist, count)
				}
			}(a, vendor, name)
		}
	}
	wg.Wait()
}

// setRegistryDependents records a registry-wide direct dependents count
// (no version scope, no total) on both Dependents and the deprecated DependentCount.
func setRegistryDependents(a *domain.Analysis, src domain.DependentsSource, count *int) {
	direct := *count // copy so analyses never share the client's value
	a.DependentCount = direct
	a.Dependents = &domain.DependentsObservation{Source: src, Direct: &direct}
}

// dependenciesSupportedEcosystem reports whether the deps.dev GetDependencies endpoint
// supports the given ecosystem. Only npm, cargo, maven, and pypi are supported.
func dependenciesSupportedEcosystem(eco string) bool {
	switch strings.ToLower(strings.TrimSpace(eco)) {
	case "npm", "cargo", "maven", "pypi":
		return true
	default:
		return false
	}
}

// enrichDependencyCounts fetches dependency counts (direct + transitive) from deps.dev
// and populates Analysis.DirectDepsCount, Analysis.TransitiveDepsCount,
// Analysis.HasDependencyGraph, and Analysis.DependencyGraphVersion.
// Returns the raw DependenciesResponse map for downstream use (e.g., transitive advisory enrichment).
//
// Version selection: delegated to latestReleaseVersion (StableVersion >
// MaxSemverVersion > PreReleaseVersion). This intentionally differs from
// enrichDependentCounts / resolvedVersion (which prefers Package.Version) —
// Dependents asks "who depends on this exact version" while DirectDepsCount
// asks "what does the current release of this package depend on". Keep the two
// helpers distinct; do not unify them.
// Supported ecosystems: npm, cargo, maven, pypi (deps.dev limitation).
// Unsupported ecosystems are filtered out before making API requests to avoid
// wasting HTTP round-trips on guaranteed 404 responses (important for large batches).
//
// DDD Layer: Infrastructure (best-effort enrichment)
func (s *IntegrationService) enrichDependencyCounts(ctx context.Context, purls []string, analyses map[string]*domain.Analysis) map[string]*depsdev.DependenciesResponse {
	effectivePURLs := make([]string, 0, len(purls))
	// Multiple original PURLs may resolve to the same effective PURL. Use a slice
	// of original keys so all analyses get populated, not just the last one.
	effectiveToOriginals := make(map[string][]string, len(purls))
	seen := make(map[string]bool, len(purls))
	for _, p := range purls {
		a := analyses[p]
		if a == nil {
			continue
		}
		// Skip ecosystems not supported by the :dependencies endpoint.
		if a.Package == nil || !dependenciesSupportedEcosystem(a.Package.Ecosystem) {
			continue
		}
		ep := a.EffectivePURL
		if ep == "" {
			ep = p
		}
		// The :dependencies endpoint requires a versioned PURL.
		// Use the latest release version (stable > maxSemver > prerelease) for catalog consistency.
		hasVer := purl.HasVersion(ep)
		if !hasVer {
			if v := latestReleaseVersion(a); v != "" {
				if versioned, err := purl.WithVersion(ep, v); err == nil {
					ep = versioned
					hasVer = true
				}
			}
		}
		// Skip entries where version could not be resolved: the deps.dev :dependencies
		// endpoint requires a versioned PURL, and an unresolved version would round-trip
		// through the batch layer only to be silently dropped. Logging here makes the
		// condition diagnosable (distinguishes "no version" from "API returned empty").
		if !hasVer {
			slog.Debug("dependency_count_skipped_versionless", "purl", p, "ecosystem", a.Package.Ecosystem)
			continue
		}
		// Deduplicate effective PURLs to avoid redundant API calls.
		if !seen[ep] {
			effectivePURLs = append(effectivePURLs, ep)
			seen[ep] = true
		}
		effectiveToOriginals[ep] = append(effectiveToOriginals[ep], p)
	}

	slog.Debug("dependency_count_filtered", "total_purls", len(purls), "supported_purls", len(effectivePURLs))

	depsResults := s.depsdevClient.FetchDependenciesBatch(ctx, effectivePURLs)

	// Map results back to original PURLs and populate counts.
	// Also build a per-original-PURL map for downstream transitive advisory enrichment.
	// HasDependencyGraph is set whenever deps.dev returned a resolved graph, even
	// when the counts are zero — this lets callers distinguish "genuine leaf
	// package" (e.g., react@19) from "graph not collected" (unsupported ecosystem,
	// 404, a graph deps.dev reported as unresolved, etc.).
	perPURL := make(map[string]*depsdev.DependenciesResponse, len(purls))
	for ep, originalKeys := range effectiveToOriginals {
		resp, ok := depsResults[ep]
		if !ok || resp == nil {
			continue
		}
		direct, transitive := resp.CountByRelation()
		// The SELF node names the version the graph describes, which differs
		// from ep after a version fallback.
		graphVersion := resp.SelfVersion()
		for _, originalKey := range originalKeys {
			a := analyses[originalKey]
			if a == nil {
				continue
			}
			a.DirectDepsCount, a.TransitiveDepsCount = direct, transitive
			a.HasDependencyGraph = true
			a.DependencyGraphVersion = graphVersion
			perPURL[originalKey] = resp
		}
	}
	return perPURL
}

// latestReleaseVersion returns the best version string for dependency count queries.
// Preference order:
//  1. StableVersion     — latest stable release (best representation of the current dependency surface)
//  2. MaxSemverVersion  — highest semver across published versions (often matches stable; useful when deps.dev data lacks IsDefault/stable flags)
//  3. PreReleaseVersion — latest non-stable release, for ecosystems/packages where no stable exists yet
//
// Intentionally does NOT fall back to RequestedVersion or Package.Version:
// the contract is "current dependency surface", not "whatever version happens
// to be pinned". Callers that want version-specific semantics (as in
// DependentCount) use resolvedVersion instead, which has the opposite
// ordering (Package.Version first). Keeping the two helpers distinct prevents
// silent drift between "latest release" and "pinned version" queries.
func latestReleaseVersion(a *domain.Analysis) string {
	if a == nil || a.ReleaseInfo == nil {
		return ""
	}
	if v := a.ReleaseInfo.StableVersion; v != nil && v.Version != "" {
		return v.Version
	}
	if v := a.ReleaseInfo.MaxSemverVersion; v != nil && v.Version != "" {
		return v.Version
	}
	if v := a.ReleaseInfo.PreReleaseVersion; v != nil && v.Version != "" {
		return v.Version
	}
	return ""
}

// resolvedVersion returns the best available version string from an Analysis.
// Preference: Package.Version > StableVersion > MaxSemverVersion.
func resolvedVersion(a *domain.Analysis) string {
	if a.Package != nil && strings.TrimSpace(a.Package.Version) != "" {
		return strings.TrimSpace(a.Package.Version)
	}
	if a.ReleaseInfo != nil {
		if a.ReleaseInfo.StableVersion != nil && a.ReleaseInfo.StableVersion.Version != "" {
			return a.ReleaseInfo.StableVersion.Version
		}
		if a.ReleaseInfo.MaxSemverVersion != nil && a.ReleaseInfo.MaxSemverVersion.Version != "" {
			return a.ReleaseInfo.MaxSemverVersion.Version
		}
	}
	return ""
}
