package integration

import (
	"context"
	"strings"
	"time"

	"github.com/future-architect/uzomuzo-oss/internal/common/purl"
	domain "github.com/future-architect/uzomuzo-oss/internal/domain/analysis"
)

// osvCratesEcosystem is OSV.dev's identifier for the Rust package registry.
// It is not the PURL type ("cargo") and OSV matches it case-sensitively.
const osvCratesEcosystem = "crates.io"

// enrichAdvisoryDBState populates Analysis.AdvisoryDBState for cargo analyses
// using one lookup per crate and a separate decision for each selected release.
// It does nothing when the OSV client is unwired.
//
// Cargo only: crates.io publishes no deprecation signal of its own, so RustSec
// is the Rust ecosystem's only machine-readable "this package is unmaintained"
// statement. Other ecosystems already have a registry-native signal with a rule
// in the EOL evaluator. See ADR-0025.
//
// Best-effort: a fetch failure leaves AdvisoryDBState nil, which the lifecycle
// assessor reads as "not asked" rather than "not flagged". A successful lookup
// always writes it, including the Unmaintained=false case.
//
// DDD Layer: Infrastructure (best-effort parallel enrichment). The admission
// rules live in analysis.ClassifyUnmaintainedForRelease.
func (s *IntegrationService) enrichAdvisoryDBState(ctx context.Context, analyses map[string]*domain.Analysis) {
	if len(analyses) == 0 || s.osvClient == nil {
		return
	}
	// One evaluation time for the whole batch, so two versions of the same crate
	// cannot straddle the cooldown boundary within a single run.
	now := time.Now()
	type crateAdvisories struct {
		name    string
		records []domain.AdvisoryRecord
	}
	jobs := collectPackageJobs(analyses, func(parsed *purl.ParsedPURL) (packageJobKey, packageFetch[crateAdvisories]) {
		name := strings.TrimSpace(parsed.PackageName())
		if parsed.Ecosystem() != "cargo" || parsed.Namespace() != "" || name == "" {
			return packageJobKey{}, nil
		}
		return packageJobKey{ecosystem: "cargo", name: name}, func(ctx context.Context, name string) (crateAdvisories, bool, error) {
			recs, err := s.osvClient.QueryPackage(ctx, osvCratesEcosystem, name)
			return crateAdvisories{name: name, records: recs}, err == nil, err
		}
	})
	runPackageJobs(ctx, "advisory_db_state", jobs, func(a *domain.Analysis, crate crateAdvisories) {
		state := domain.ClassifyUnmaintainedForRelease(crate.records, osvCratesEcosystem, crate.name, now, a.ReleaseInfo)
		a.AdvisoryDBState = &state
	})
}
