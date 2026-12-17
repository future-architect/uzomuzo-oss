package analysis

import "time"

// NewPackageWindow is how long after its first publish a package is marked as
// new. See ADR-0041.
const NewPackageWindow = 45 * 24 * time.Hour

// PackageHistory is a registry's package-level publish record, independent of
// the analysed version. Build it with NpmPackageHistory or PyPIPackageHistory
// and record it with Analysis.ObservePackageHistory. See ADR-0041.
type PackageHistory struct {
	// Registry names the source: RegistryNpm or RegistryPyPI.
	Registry string
	// FirstPublished is the earliest publish time the registry reports.
	FirstPublished time.Time
	// VersionCount is the number of versions the registry still serves.
	VersionCount int
}

// PackageAge records how long ago a package was first published, whatever
// version was analysed. A nil pointer means no package history was observed
// or its first publish time is in the future. See ADR-0041.
type PackageAge struct {
	// FirstPublished is PackageHistory.FirstPublished.
	FirstPublished time.Time
	// Days is the whole days from FirstPublished to the scan clock.
	Days int
	// VersionCount is PackageHistory.VersionCount.
	VersionCount int
	// SourceRepo is the repository URL resolved for the package; empty when none.
	SourceRepo string
	// NewPackage is true when FirstPublished is no more than NewPackageWindow
	// before the scan clock.
	NewPackage bool
}

// NpmPackageHistory builds the package record from an npm packument: the
// earliest per-version publish time, unpublished versions included, and the
// number of installable versions. It returns nil when no version has a
// non-zero publish time.
func NpmPackageHistory(publishedAt map[string]time.Time, installable map[string]struct{}) *PackageHistory {
	first := earliestTime(publishedAt)
	if first.IsZero() {
		return nil
	}
	return &PackageHistory{Registry: RegistryNpm, FirstPublished: first, VersionCount: len(installable)}
}

// PyPIPackageHistory builds the package record from a PyPI project response,
// given each release's earliest file upload time keyed by release. Every key
// counts as a version, so the caller passes only releases with at least one
// file. PyPI does not list deleted files, so the earliest upload can be later
// than the true first publish. It returns nil when no release has a non-zero
// upload time.
func PyPIPackageHistory(releaseUploads map[string]time.Time) *PackageHistory {
	first := earliestTime(releaseUploads)
	if first.IsZero() {
		return nil
	}
	return &PackageHistory{Registry: RegistryPyPI, FirstPublished: first, VersionCount: len(releaseUploads)}
}

// ObservePackageHistory records h as the analysis's package history. A nil
// receiver or a nil h is a no-op, so a failed lookup never clears a record.
func (a *Analysis) ObservePackageHistory(h *PackageHistory) {
	if a == nil || h == nil {
		return
	}
	cp := *h
	a.PackageHistory = &cp
}

// EvaluatePackageAge evaluates the observed package history at the scan clock.
// It returns nil when no history was observed, the first publish time is zero,
// or it is after now.
func (a *Analysis) EvaluatePackageAge(now time.Time) *PackageAge {
	if a == nil || a.PackageHistory == nil {
		return nil
	}
	h := a.PackageHistory
	if h.FirstPublished.IsZero() || h.FirstPublished.After(now) {
		return nil
	}
	return &PackageAge{
		FirstPublished: h.FirstPublished,
		Days:           daysBetween(h.FirstPublished, now),
		VersionCount:   h.VersionCount,
		SourceRepo:     a.RepoURL,
		NewPackage:     now.Sub(h.FirstPublished) <= NewPackageWindow,
	}
}

// earliestTime returns the earliest non-zero value in m, or the zero time.
func earliestTime(m map[string]time.Time) time.Time {
	var first time.Time
	for _, t := range m {
		if !t.IsZero() && (first.IsZero() || t.Before(first)) {
			first = t
		}
	}
	return first
}
