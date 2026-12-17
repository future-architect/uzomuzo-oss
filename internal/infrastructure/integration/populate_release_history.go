package integration

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/future-architect/uzomuzo-oss/internal/common/links"
	"github.com/future-architect/uzomuzo-oss/internal/common/purl"
	domain "github.com/future-architect/uzomuzo-oss/internal/domain/analysis"
)

// enrichReleaseHistory populates Analysis.ReleaseHistory for npm analyses with
// the registry's publish time for every version, removed ones included. The
// lifecycle assessor reads it against the analysed version to detect a release
// burst after a long silence (ADR-0026). It also carries the current maintainers
// and the first appearance of each address for --maintainer-domain (ADR-0030).
// The same packument gives Analysis.PackageHistory for the package-age marker
// (ADR-0041) and Analysis.Existence (ADR-0042), so npm PURLs without a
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
		h := l.history
		if h == nil {
			a.ObserveExistence(domain.ExistenceNotFound, domain.ExistenceSourceNpm)
			return
		}
		a.ObserveExistence(domain.ExistenceFound, domain.ExistenceSourceNpm)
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
	}, func(_ packageJobKey, targets []*domain.Analysis) {
		// A failed or never-started request says nothing about existence.
		for _, a := range targets {
			a.ObserveExistence(domain.ExistenceUnknown, domain.ExistenceSourceNpm)
		}
	})
}

// npmLookup is one packument lookup; a nil history means the registry
// answered 404. See ADR-0042.
type npmLookup struct {
	history *domain.ReleaseHistory
}

// lookupNpmPackage wraps fetchNpmReleaseHistory so that a 404 reaches the
// apply step as a value: runPackageJobs drops not-found results silently.
func (s *IntegrationService) lookupNpmPackage(ctx context.Context, fullName string) (npmLookup, bool, error) {
	h, found, err := s.fetchNpmReleaseHistory(ctx, fullName)
	if err != nil {
		return npmLookup{}, false, err
	}
	if !found {
		return npmLookup{}, true, nil
	}
	return npmLookup{history: h}, true, nil
}

// fetchNpmReleaseHistory asks registry.npmjs.org for the package's publish times.
func (s *IntegrationService) fetchNpmReleaseHistory(ctx context.Context, fullName string) (*domain.ReleaseHistory, bool, error) {
	h, found, err := s.npmClient.GetPublishHistory(ctx, fullName)
	if err != nil {
		return nil, false, fmt.Errorf("release history: %w", err)
	}
	if !found || h == nil {
		return nil, false, nil
	}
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
	}, true, nil
}
