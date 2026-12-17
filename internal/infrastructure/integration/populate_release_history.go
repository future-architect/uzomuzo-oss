package integration

import (
	"context"
	"log/slog"
	"maps"
	"slices"
	"strings"

	"github.com/future-architect/uzomuzo-oss/internal/common/links"
	"github.com/future-architect/uzomuzo-oss/internal/common/purl"
	domain "github.com/future-architect/uzomuzo-oss/internal/domain/analysis"
	"github.com/future-architect/uzomuzo-oss/internal/infrastructure/npmjs"
)

// enrichReleaseHistory populates Analysis.ReleaseHistory for npm analyses with
// the registry's publish time for every version, removed ones included. The
// lifecycle assessor reads it against the analysed version to detect a release
// burst after a long silence (ADR-0026). It also carries the current maintainers
// and the first appearance of each address for --maintainer-domain (ADR-0030).
// The same packument gives Analysis.PackageHistory for the package-age marker
// (ADR-0042) and Analysis.Existence (ADR-0043), so npm PURLs without a
// selected version are always fetched.
// No-op when the npm client is unwired.
//
// Best-effort: a fetch failure leaves ReleaseHistory and PackageHistory nil,
// which the readers take as "not asked". Each distinct package name is fetched
// once. ReleaseHistory is set for a versionless PURL only when
// includeVersionless is true, so the version-level readers see what they saw
// before package age existed.
//
// Unlike collectPackageJobs, scoped names are kept: npm namespaces are part of
// the package name ("@solana/web3.js"), not a different package.
//
// DDD Layer: Infrastructure (best-effort parallel enrichment).
func (s *IntegrationService) enrichReleaseHistory(ctx context.Context, analyses map[string]*domain.Analysis, includeVersionless bool) {
	if len(analyses) == 0 || s.npmClient == nil {
		return
	}
	jobs := map[packageJobKey]*packageJob[npmLookup]{}
	parser := purl.NewParser()
	versionless := map[*domain.Analysis]bool{}
	for _, a := range analyses {
		if a == nil || a.Package == nil {
			continue
		}
		parsed, err := parser.Parse(a.Package.PURL)
		if err != nil || parsed.Ecosystem() != "npm" {
			continue
		}
		versionless[a] = parsed.Version() == ""
		name := strings.TrimSpace(parsed.Name())
		if name == "" {
			continue
		}
		full := links.JoinNpmName(parsed.Namespace(), name)
		key := packageJobKey{ecosystem: "npm", name: full}
		job, seen := jobs[key]
		if !seen {
			job = &packageJob[npmLookup]{fetch: s.lookupNpmPackage}
			jobs[key] = job
		}
		job.targets = append(job.targets, a)
	}
	runPackageJobs(ctx, "release_history", jobs, func(a *domain.Analysis, l npmLookup) {
		a.ObserveExistence(l.existence, domain.ExistenceSourceNpm)
		h := l.history
		if h == nil {
			return
		}
		a.ObservePackageHistory(domain.NpmPackageHistory(h.PublishedAt, h.Installable))
		// Only the maintainer domain check reads a versionless packument's
		// version-level history.
		if versionless[a] && !includeVersionless {
			return
		}
		// Each analysis owns its maps: the history is returned to library
		// callers, and an edit to one version's copy must not change another's.
		cp := *h
		cp.PublishedAt = maps.Clone(h.PublishedAt)
		cp.Installable = maps.Clone(h.Installable)
		cp.PublisherKinds = maps.Clone(h.PublisherKinds)
		cp.Maintainers = slices.Clone(h.Maintainers)
		cp.PublisherHistory.Latest = make(map[string][]domain.PublisherPublish, len(h.PublisherHistory.Latest))
		for account, publishes := range h.PublisherHistory.Latest {
			cp.PublisherHistory.Latest[account] = slices.Clone(publishes)
		}
		cp.PublisherHistory.HiddenPublishedAt = slices.Clone(h.PublisherHistory.HiddenPublishedAt)
		cp.PublisherHistory.Maintainers = maps.Clone(h.PublisherHistory.Maintainers)
		a.ReleaseHistory = &cp
	})
}

// npmLookup is one packument lookup: the release history (nil when the
// registry did not return a packument) and what it says about existence.
// See ADR-0043.
type npmLookup struct {
	history   *domain.ReleaseHistory
	existence domain.ExistenceStatus
}

// lookupNpmPackage asks registry.npmjs.org for the packument and returns every
// answer as a value, so the apply step records existence: runPackageJobs drops
// not-found results silently and reports errors and never-started lookups
// alike, while only an attempted lookup may record unknown.
func (s *IntegrationService) lookupNpmPackage(ctx context.Context, fullName string) (npmLookup, bool, error) {
	// Cancelled after dispatch but before the request: nothing was asked, so
	// report "not found" to runPackageJobs, which drops it and records nothing.
	if ctx.Err() != nil {
		return npmLookup{}, false, nil
	}
	h, found, err := s.npmClient.GetPublishHistory(ctx, fullName)
	switch {
	case err != nil:
		slog.Debug("package_fact_fetch_failed", "what", "release_history", "name", fullName, "error", err)
		return npmLookup{existence: domain.ExistenceUnknown}, true, nil
	case !found || h == nil:
		return npmLookup{existence: domain.ExistenceNotFound}, true, nil
	}
	return npmLookup{history: releaseHistoryFrom(h), existence: npmPackumentExistence(h, fullName)}, true, nil
}

// npmPackumentExistence reads existence from a 200 packument. One that names
// another package, or none (a body of null or {}), or came from another host
// does not show that this name exists: unknown. One whose every version was
// unpublished is not_found, because installing it answers 404 and the name can
// be registered again (ADR-0043). The history is kept either way.
func npmPackumentExistence(h *npmjs.PublishHistory, fullName string) domain.ExistenceStatus {
	switch {
	case h.FromOtherHost || !npmjs.SamePackage(h.Name, fullName):
		return domain.ExistenceUnknown
	case h.PackageUnpublished:
		return domain.ExistenceNotFound
	}
	return domain.ExistenceFound
}

// releaseHistoryFrom converts an npm publish history to the domain record.
func releaseHistoryFrom(h *npmjs.PublishHistory) *domain.ReleaseHistory {
	maintainers := make([]domain.MaintainerAddress, 0, len(h.Maintainers))
	publisherHistory := h.PublisherHistory
	for _, p := range h.Maintainers {
		// The account name is shown in the terminal notice; see
		// StripControlRunes for what it removes.
		account := domain.StripControlRunes(p.Name)
		maintainers = append(maintainers, domain.MaintainerAddress{Account: account, Email: p.Email, FirstSeen: h.FirstSeen[domain.NormalizeEmail(p.Email)]})
		if account != "" {
			if publisherHistory.Maintainers == nil {
				publisherHistory.Maintainers = make(map[string]struct{}, len(h.Maintainers))
			}
			publisherHistory.Maintainers[account] = struct{}{}
		}
	}
	return &domain.ReleaseHistory{
		Registry:         domain.RegistryNpm,
		PublishedAt:      h.PublishedAt,
		Installable:      h.Installable,
		Maintainers:      maintainers,
		PublisherHistory: publisherHistory,
		PublisherKinds:   h.PublisherKinds,
	}
}
