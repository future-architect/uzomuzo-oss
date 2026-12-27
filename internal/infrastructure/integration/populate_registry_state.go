package integration

import (
	"context"
	"log/slog"
	"net/url"
	"strings"

	"github.com/future-architect/uzomuzo-oss/internal/common"
	"github.com/future-architect/uzomuzo-oss/internal/common/purl"
	domain "github.com/future-architect/uzomuzo-oss/internal/domain/analysis"
	"github.com/future-architect/uzomuzo-oss/internal/infrastructure/pypi"
)

// enrichRegistryState populates Analysis.RegistryState for pypi and cargo
// analyses with the registry's package-level withdrawal fact ("every published
// release is yanked"). No-op when the corresponding client is unwired.
//
// Best-effort: a fetch failure leaves RegistryState nil, which the lifecycle
// assessor reads as "not asked" rather than "nothing yanked". A successful fetch
// always writes RegistryState, including the AllReleasesYanked=false case.
//
// Analyses are skipped — leaving RegistryState nil — when the PURL does not
// parse, when it carries a namespace (pypi and cargo PURLs have none, so a
// namespaced one would query a different package), or when the ecosystem is
// neither pypi nor cargo.
//
// Unlike enrichPyPISummary this does not require a populated Repository: the
// fact is asserted by the registry and is independent of the source repository.
// For the same reason the PyPI response also gives Analysis.PackageHistory for
// the package-age marker (ADR-0042) and Analysis.Existence (ADR-0043), with no
// extra request.
//
// DDD Layer: Infrastructure (best-effort parallel enrichment).
func (s *IntegrationService) enrichRegistryState(ctx context.Context, analyses map[string]*domain.Analysis) {
	if len(analyses) == 0 {
		return
	}
	jobs := collectPackageJobs(analyses, func(parsed *purl.ParsedPURL) (packageJobKey, packageFetch[*registryFacts]) {
		name := strings.TrimSpace(parsed.PackageName())
		if parsed.Namespace() != "" || name == "" {
			return packageJobKey{}, nil
		}
		key := packageJobKey{ecosystem: parsed.Ecosystem(), name: name}
		switch parsed.Ecosystem() {
		case "pypi":
			if s.pypiClient != nil {
				return key, s.fetchPyPIRegistryState
			}
		case "cargo":
			if s.cratesClient != nil {
				// Fetched for versioned PURLs too: AnalyzeFromGitHubURL synthesises
				// a version from the deps.dev stable release, so gating on
				// "unversioned only" would drop the fact for that entry path alone.
				return key, s.fetchCratesRegistryState
			}
		}
		return packageJobKey{}, nil
	})
	runPackageJobs(ctx, "registry_state", jobs, func(a *domain.Analysis, facts *registryFacts) {
		if facts == nil {
			return
		}
		if facts.existence != "" {
			a.ObserveExistence(facts.existence, domain.ExistenceSourcePyPI)
		}
		if facts.state == nil {
			return
		}
		cp := *facts.state
		a.RegistryState = &cp
		a.ObservePackageHistory(facts.history)
		if facts.verified && facts.state.AllReleasesYanked {
			common.MarkRegistryResolved(a.Error)
		}
	})
}

// registryFacts is what one registry lookup yields for enrichRegistryState.
type registryFacts struct {
	state *domain.RegistryState
	// history is the package-level publish record; nil for crates.io.
	history *domain.PackageHistory
	// existence is what PyPI answered: found, not_found for a 404, or unknown
	// for a failed request (state is nil for the last two). Empty for crates.io.
	existence domain.ExistenceStatus
	// verified is true when the answer names the requested package and, for
	// PyPI, came from the host that was asked.
	verified bool
}

// fetchPyPIRegistryState reports whether PyPI has yanked every release.
// It also returns the package's publish record from the same response.
func (s *IntegrationService) fetchPyPIRegistryState(ctx context.Context, name string) (*registryFacts, bool, error) {
	// Cancelled after dispatch but before the request: nothing was asked, so
	// report "not found" to runPackageJobs, which drops it and records nothing.
	if ctx.Err() != nil {
		return nil, false, nil
	}
	info, found, err := s.pypiClient.GetProject(ctx, name)
	// Every answer is returned as a value so the apply step records existence:
	// runPackageJobs drops not-found results silently and reports errors and
	// never-started lookups alike, while only an attempted lookup may record
	// unknown. A failure still leaves RegistryState nil, as before.
	if err != nil {
		slog.Debug("package_fact_fetch_failed", "what", "registry_state", "name", name, "error", err)
		return &registryFacts{existence: domain.ExistenceUnknown}, true, nil
	}
	if !found || info == nil {
		return &registryFacts{existence: domain.ExistenceNotFound}, true, nil
	}
	existence := domain.ExistenceFound
	if info.FromOtherHost || !pypi.SameProject(name, info.Name) {
		existence = domain.ExistenceUnknown
	}
	return &registryFacts{
		existence: existence,
		state: &domain.RegistryState{
			AllReleasesYanked: info.Yanked,
			Registry:          domain.RegistryPyPI,
			Reason:            sanitizeRegistryReason(info.YankedReason),
			Reference:         "https://pypi.org/project/" + url.PathEscape(name) + "/",
		},
		verified: existence == domain.ExistenceFound,
		history:  domain.PyPIPackageHistory(info.ReleasePublishedAt),
	}, true, nil
}

// fetchCratesRegistryState reports whether crates.io has yanked every version.
// crates.io yanks carry no reason text, so Reason stays empty.
func (s *IntegrationService) fetchCratesRegistryState(ctx context.Context, name string) (*registryFacts, bool, error) {
	info, found, err := s.cratesClient.GetCrate(ctx, name)
	if err != nil || !found || info == nil {
		return nil, found, err
	}
	return &registryFacts{state: &domain.RegistryState{
		AllReleasesYanked: info.Yanked,
		Registry:          domain.RegistryCrates,
		Reference:         "https://crates.io/crates/" + url.PathEscape(name),
	}, verified: sameCrate(name, info.Name)}, true, nil
}

// sameCrate reports whether two names are one crate: crates.io ignores letter
// case and treats "-" and "_" as equal.
func sameCrate(requested, returned string) bool {
	fold := func(s string) string { return strings.ReplaceAll(strings.TrimSpace(s), "_", "-") }
	return strings.EqualFold(fold(requested), fold(returned))
}

// sanitizeRegistryReason makes a package maintainer's free-text yank reason safe
// to print, then collapses it to a single capped line.
//
// Both control characters (Cc, which carry the ANSI escape introducer and the
// carriage return) and format characters (Cf, which carry the bidirectional
// overrides and zero-width characters) are dropped: the CLI prints the reason
// verbatim, and either class can repaint or visually reorder the surrounding
// output. Whitespace is exempt so ordinary line breaks survive to be collapsed.
func sanitizeRegistryReason(raw string) string {
	return domain.SanitizeExternalSummary(raw)
}
