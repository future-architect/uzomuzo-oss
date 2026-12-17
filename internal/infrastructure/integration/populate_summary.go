package integration

import (
	"context"
	"log/slog"
	"strings"
	"sync"

	"github.com/future-architect/uzomuzo-oss/internal/common/purl"
	domain "github.com/future-architect/uzomuzo-oss/internal/domain/analysis"
	"github.com/future-architect/uzomuzo-oss/internal/infrastructure/pypi"
)

// enrichPyPISummary overrides Repository.Summary with a non-empty PyPI info.summary
// for analyses whose ecosystem is pypi, and records the requested version's earliest
// upload time (Analysis.ObservePyPIPublishedAt, ADR-0031) and the registry
// existence (Analysis.ObserveExistence, ADR-0042) from the same response.
// No-op when the PyPI client is unwired or no PyPI analyses are present. Best-effort:
// per-package fetch failures are logged at debug level and leave the existing
// Summary untouched.
//
// Precondition: analyses without a populated Repository (e.g., a PyPI package for
// which deps.dev returned no Project and no repository URL could be inferred) are
// skipped. Summary lives on Repository per the domain model; if we have no
// Repository to host it, there is nothing to override and we don't synthesise a
// Repository just for the field. This matches the behavior of Description, which
// is only written when a Repository already exists.
//
// DDD Layer: Infrastructure (parallel best-effort enrichment, mirroring the
// WaitGroup-only fan-out used by enrichDependentCounts/enrichDependencyCounts).
// Concurrency is unbounded (one goroutine per unique PyPI package name),
// consistent with sibling enrichers. In practice the pypi.Client in-memory
// cache and the underlying http.Transport's MaxIdleConnsPerHost limit
// simultaneous outbound requests, but no explicit in-process cap is imposed.
//
// Ordering: must run AFTER deps.dev populate and GitHub enrichment, so PyPI's
// canonical short summary takes precedence over the repo-level fallback.
func (s *IntegrationService) enrichPyPISummary(ctx context.Context, analyses map[string]*domain.Analysis) {
	if s.pypiClient == nil || len(analyses) == 0 {
		return
	}

	parser := purl.NewParser()
	// Deduplicate by lowercased PyPI package name. Multiple analyses can share a
	// package (e.g., case-variant PURLs); a single fetch resolves them all and
	// avoids redundant cache writes.
	jobs := make(map[string][]*domain.Analysis)
	// observeExistence marks analyses whose response describes their PyPI
	// project: a namespaced pypi PURL names none (ADR-0042). Read-only once
	// the goroutines start.
	observeExistence := make(map[*domain.Analysis]bool)
	for _, a := range analyses {
		if a == nil || a.Repository == nil || a.Package == nil {
			continue
		}
		if !strings.EqualFold(strings.TrimSpace(a.Package.Ecosystem), "pypi") {
			continue
		}
		parsed, err := parser.Parse(a.Package.PURL)
		if err != nil {
			continue
		}
		name := strings.ToLower(strings.TrimSpace(parsed.PackageName()))
		if name == "" {
			continue
		}
		jobs[name] = append(jobs[name], a)
		observeExistence[a] = parsed.Namespace() == ""
	}
	if len(jobs) == 0 {
		return
	}

	var wg sync.WaitGroup
	for name, targets := range jobs {
		wg.Add(1)
		go func(name string, targets []*domain.Analysis) {
			defer wg.Done()
			// A cancelled context sends no request, so nothing is recorded.
			if ctx.Err() != nil {
				return
			}
			info, found, err := s.pypiClient.GetProject(ctx, name)
			existence := domain.ExistenceFound
			switch {
			case err != nil:
				existence = domain.ExistenceUnknown
			case !found || info == nil:
				existence = domain.ExistenceNotFound
			case info.FromOtherHost || !pypi.SameProject(name, info.Name):
				existence = domain.ExistenceUnknown
			}
			for _, a := range targets {
				if observeExistence[a] {
					a.ObserveExistence(existence, domain.ExistenceSourcePyPI)
				}
			}
			if err != nil {
				slog.Debug("pypi_summary_fetch_failed", "name", name, "error", err)
				return
			}
			if !found || info == nil {
				return
			}
			summary := domain.NormalizeSummary(info.Summary)
			for _, a := range targets {
				if summary != "" {
					a.Repository.Summary = summary
				}
				a.ObservePyPIPublishedAt(info.ReleasePublishedAt[a.Package.Version])
			}
		}(name, targets)
	}
	wg.Wait()
}
