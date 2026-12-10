package integration

import (
	"context"
	"slices"
	"sort"
	"strings"

	"github.com/future-architect/uzomuzo-oss/internal/common/purl"
	domain "github.com/future-architect/uzomuzo-oss/internal/domain/analysis"
	"github.com/future-architect/uzomuzo-oss/internal/infrastructure/hex"
)

// enrichHexAdvisories records hex.pm security advisories on Hex analyses.
// deps.dev does not index Hex, so these analyses otherwise have no ReleaseInfo
// and no advisories. The latest stable release becomes StableVersion, the
// version every advisory consumer reads (ReleaseInfo.LatestVersionDetail and
// the lifecycle assessor). An existing StableVersion is left untouched.
//
// hex.pm publishes CVSS v3.x scores for older advisories and v4.0 scores for
// newer ones. Each score goes to the field of its version (CVSS3Score or
// CVSS4Score), as deps.dev and OSV scores do. See ADR-0037.
//
// Must run after enrichAdvisorySeverity: deps.dev returns GHSA records for Hex
// advisories with cvss3Score 0 and its own title, which would overwrite the
// hex.pm v3 score and title.
// Namespaced PURLs (private Hex organizations) are skipped.
func (s *IntegrationService) enrichHexAdvisories(ctx context.Context, analyses map[string]*domain.Analysis) {
	if s.hexClient == nil || len(analyses) == 0 {
		return
	}
	jobs := collectPackageJobs(analyses, func(parsed *purl.ParsedPURL) (packageJobKey, packageFetch[*domain.VersionDetail]) {
		name := strings.ToLower(strings.TrimSpace(parsed.PackageName()))
		if parsed.Ecosystem() != "hex" || parsed.Namespace() != "" || name == "" {
			return packageJobKey{}, nil
		}
		return packageJobKey{ecosystem: "hex", name: name}, s.fetchHexStable
	})
	runPackageJobs(ctx, "hex_advisories", jobs, func(a *domain.Analysis, vd *domain.VersionDetail) {
		if vd == nil {
			return
		}
		if a.ReleaseInfo == nil {
			a.ReleaseInfo = &domain.ReleaseInfo{}
		}
		if a.ReleaseInfo.StableVersion != nil {
			return
		}
		// Copy per analysis: later enrichments mutate advisories in place.
		cp := *vd
		cp.Advisories = slices.Clone(vd.Advisories)
		a.ReleaseInfo.StableVersion = &cp
	})
}

// fetchHexStable returns the latest stable Hex release with its advisories,
// sorted by effective score descending as enrichVersionAdvisories does for deps.dev.
func (s *IntegrationService) fetchHexStable(ctx context.Context, name string) (*domain.VersionDetail, bool, error) {
	version, advs, err := s.hexClient.GetStableAdvisories(ctx, name)
	if err != nil || version == "" {
		return nil, false, err
	}
	vd := &domain.VersionDetail{Version: version}
	for _, adv := range advs {
		vd.Advisories = append(vd.Advisories, hexAdvisory(adv))
	}
	sort.SliceStable(vd.Advisories, func(i, j int) bool {
		left, _ := vd.Advisories[i].EffectiveSeverityScore()
		right, _ := vd.Advisories[j].EffectiveSeverityScore()
		return left > right
	})
	return vd, true, nil
}

// hexAdvisory converts a hex.pm advisory, storing its score under the CVSS
// version that its vector names. A score without a recognized vector is left
// unknown rather than guessed.
func hexAdvisory(adv hex.SecurityAdvisory) domain.Advisory {
	src, u := classifyAdvisory(adv.ID)
	out := domain.Advisory{ID: adv.ID, Source: src, URL: u, Title: adv.Summary}
	if adv.CVSSScore != nil {
		switch {
		case strings.HasPrefix(adv.CVSSVector, "CVSS:4.0/"):
			out.CVSS4Score, out.CVSS4Known = *adv.CVSSScore, true
		case strings.HasPrefix(adv.CVSSVector, "CVSS:3."):
			out.CVSS3Score = *adv.CVSSScore
		}
	}
	score, known := out.EffectiveSeverityScore()
	out.Severity = domain.SeverityFromScore(score, known)
	return out
}
