// Package analysis defines the core domain aggregates
package analysis

import (
	"errors"
	"strings"
	"time"

	"github.com/future-architect/uzomuzo-oss/internal/common/purl"
)

// Analysis represents the complete analysis result using domain entities (Aggregate Root)
// Optimized for direct external usage without JSON serialization overhead
type Analysis struct {
	// ---------------------------------------------------------------------------
	// Identification fields (externally observable)
	// ---------------------------------------------------------------------------
	// OriginalPURL:
	//   - The coordinate supplied to the analysis layer. A PURL the caller passed directly
	//     is preserved verbatim; a format-specific adapter may derive or normalize it (the
	//     CycloneDX parser strips tool-added qualifiers and subpaths, go.mod applies replace
	//     directives, a GitHub URL becomes its unversioned base PURL). Every such adapter
	//     preserves the caller-selected version.
	//   - Never rewritten for stylistic normalization (case, qualifier ordering, etc.).
	//   - May be versionless even when a version is later resolved. It must NOT be
	//     back-filled with a version uzomuzo resolved on the caller's behalf. See ADR-0021.
	//   - Purpose: auditability, faithful echo-back, reproducibility of the *request*.
	//   - Examples:
	//       Input: "pkg:npm/React"             => OriginalPURL = "pkg:npm/React"
	//       GitHub URL -> base:                => OriginalPURL = "pkg:golang/github.com/gin-gonic/gin"
	//       GitHub URL, no package identity:   => OriginalPURL = "https://github.com/owner/repo"
	//       Collapsed Maven coords input:      => OriginalPURL = "pkg:maven/org.slf4j:slf4j-api@2.0.16"
	OriginalPURL string

	// EffectivePURL:
	//   - The *resolved* / *normalized for analysis* identifier actually used for downstream
	//     fetching, scoring and enrichment.
	//   - May add or replace a version (@1.2.3), expand collapsed coordinates, or apply
	//     ecosystem-specific canonical forms required by APIs (while preserving OriginalPURL).
	//   - If the user already supplied a fully qualified versioned PURL and no transformation
	//     is needed, it will equal OriginalPURL.
	//   - Examples continuing from above:
	//       Input: "pkg:npm/React" (latest resolved 18.3.1)  => EffectivePURL = "pkg:npm/react@18.3.1"
	//       GitHub URL base (stable v1.10.0)                 => EffectivePURL = "pkg:golang/github.com/gin-gonic/gin@v1.10.0"
	//       Collapsed Maven (expanded path)                  => EffectivePURL = "pkg:maven/org.slf4j/slf4j-api@2.0.16"
	EffectivePURL string

	// CanonicalKey:
	//   - Deterministic, lowercase, versionless key produced by purl.CanonicalKey.
	//   - Used ONLY for internal maps / dedup / catalog lookups (never display directly).
	//   - Computation preference order: OriginalPURL > EffectivePURL (first non-empty).
	//   - Safe to leave empty; callers should invoke EnsureCanonical() when needed.
	//   - Example for any of the above React variants => "pkg:npm/react".
	CanonicalKey string

	RepoURL string

	// Aggregate components
	Package    *Package
	Repository *Repository

	// Scores
	OverallScore float64
	Scores       map[string]*ScoreEntity

	// Repository state and activity
	RepoState   *RepoState
	CommitStats *CommitStats

	// RegistryState holds package-level facts asserted by the package registry
	// (distinct from RepoState, which describes the source repository host).
	RegistryState *RegistryState

	// AdvisoryDBState holds maintenance facts asserted by a
	// third-party advisory database, distinct from RegistryState (the registry's
	// own assertions) and from EOL (primary-source lifecycle declarations).
	AdvisoryDBState *AdvisoryDBState

	// MaliciousState records the result of the OSV malicious advisory check.
	MaliciousState *MaliciousState

	// ReleaseHistory holds the registry's publish time for every version of the
	// package, including removed ones. Read against Package.Version to detect a
	// return from a long silence (see DetectDormantBurst and
	// DetectFreshDormantRelease).
	ReleaseHistory *ReleaseHistory

	// MaintainerDomain holds the maintainer e-mail domain findings. It is nil
	// when the check is not enabled, when the package is not npm, when
	// ReleaseHistory is nil (for example, after a failed registry request),
	// or when the context was cancelled before or during the package's check.
	// See ADR-0030.
	MaintainerDomain *MaintainerDomainResult

	// DormantRelease is set when the analysed version is a release that
	// followed a long silence. Filled after enrichment by
	// EvaluateDormantRelease. See ADR-0028.
	DormantRelease *DormantRelease

	// PyPIPublishedAt is the earliest upload time for the requested version
	// observed in a PyPI response already fetched during this analysis; set it
	// through ObservePyPIPublishedAt. Kept outside ReleaseHistory so the
	// dormant-release rules stay npm-only. See ADR-0031.
	PyPIPublishedAt time.Time
	// ReleaseAge records a recent or unknown publish time. See ADR-0031.
	ReleaseAge *ReleaseAge
	// PackageHistory is the registry's package-level publish record for npm or
	// PyPI, set through ObservePackageHistory. Nil when the registry was not
	// asked, the request failed, or the package was not found. See ADR-0042.
	PackageHistory *PackageHistory
	// PackageAge records when the package was first published. See ADR-0042.
	PackageAge *PackageAge
	// Existence records whether the public npm or PyPI registry has the
	// package, set through ObserveExistence. Nil when no lookup was attempted.
	// See ADR-0043.
	Existence *Existence

	// Release information
	ReleaseInfo *ReleaseInfo

	// UnmatchedPackage is the registry package a GitHub URL input was mapped to by
	// name and then discarded because its repository link does not point back to
	// that repository. Nil unless that happened. It is kept so the report can
	// name the package the user may still want to check by hand (see #539).
	UnmatchedPackage *UnmatchedPackage

	// AxisResults stores per-axis assessment outputs (extensible: lifecycle, build_health, etc.)
	AxisResults map[AssessmentAxis]*AssessmentResult
	// Zero value of EOL means not evaluated or no evidence of EOL.
	EOL EOLStatus

	// Dependents records a measured observation. Nil means unavailable. See ADR-0033.
	Dependents *DependentsObservation

	// DependentCount retains the historical count, with zero also representing unknown.
	//
	// Deprecated: use Dependents for the source, scope, and measured counts. See ADR-0033.
	DependentCount int

	// DirectDepsCount is the number of direct dependencies for the package version
	// used in the deps.dev query:
	//   - If EffectivePURL includes a version, that exact version is used.
	//   - Otherwise, the latest release is used (stable > maxSemver > prerelease).
	// Supported ecosystems: npm, cargo, maven, pypi (deps.dev limitation).
	// When HasDependencyGraph is true, zero means the resolved version genuinely
	// has no direct dependencies (e.g., react@19 declares none). When
	// HasDependencyGraph is false, zero is uninformative — the graph was not
	// reached (unsupported ecosystem, no resolvable release, 404, a graph
	// deps.dev reported as unresolved, or transport error). Always consult
	// HasDependencyGraph before interpreting zero. Cargo graphs also contain dev
	// and optional dependencies; use HasRuntimeDependencyCounts to decide whether
	// to report the count (ADR-0034).
	DirectDepsCount int

	// TransitiveDepsCount is the number of transitive (indirect) dependencies for the
	// package version used in the deps.dev query:
	//   - If EffectivePURL includes a version, that exact version is used.
	//   - Otherwise, the latest release is used (stable > maxSemver > prerelease).
	// Supported ecosystems: npm, cargo, maven, pypi (deps.dev limitation).
	// When HasDependencyGraph is true, zero means the resolved version genuinely
	// has no transitive dependencies in the graph. When HasDependencyGraph is
	// false, zero is uninformative. Always consult HasDependencyGraph before
	// interpreting zero. Use HasRuntimeDependencyCounts to decide whether to
	// report the count (ADR-0034).
	TransitiveDepsCount int

	// HasDependencyGraph reports whether a deps.dev dependency-graph response was
	// successfully retrieved for this analysis. When true, DirectDepsCount and
	// TransitiveDepsCount reflect the graph contents (zero means the resolved
	// version genuinely has no dependencies in that relation class). When false,
	// the graph was unavailable — typical reasons are an unsupported ecosystem,
	// a versionless analysis with no resolvable release, a 404 from deps.dev, a
	// 200 response whose top-level "error" says the graph could not be resolved,
	// or a transport error — so the counts carry no positive information.
	HasDependencyGraph bool

	// DependencyGraphVersion is the version the dependency graph describes (its
	// SELF node). It can differ from the requested version when deps.dev had no
	// graph for that version and a fallback version was counted. Empty when
	// HasDependencyGraph is false or the graph names no SELF version.
	DependencyGraphVersion string

	// Canonical package links (homepage, registry, docs, changelog)
	PackageLinks *PackageLinks

	// External references (populated from deps.dev project data)
	// Direct links to OpenSSF Scorecard viewer and API for this project
	ScorecardURL    string
	ScorecardAPIURL string

	// ProjectLicense provides repository-wide license info as a single SPDX
	// expression. Zero value means no project-level license detected.
	// Non-standard placeholder from deps.dev: Expression=="",
	// Source==LicenseSourceDepsDevProjectNonStandard, Raw holds original.
	// Promotion from a single-leaf version expression:
	// Source==LicenseSourceDerivedFromVersion. See
	// docs/adr/0019-license-expression-of-truth.md for the full data model.
	ProjectLicense ResolvedLicense

	// RequestedVersionLicense provides license information for the explicitly
	// requested version, as a single SPDX expression. Multiple license
	// declarations from upstream (e.g., deps.dev's Version.Licenses array)
	// are OR-joined into one canonical expression
	// (e.g., ["MIT", "Apache-2.0"] -> "MIT OR Apache-2.0"). Compound shapes
	// AND / OR / WITH / + survive in the single string — never split.
	//
	// Fallback semantics:
	//   - If version-specific probing yields no usable license and
	//     ProjectLicense is set, this is populated from ProjectLicense with
	//     Source==LicenseSourceProjectFallback.
	//   - If the version expression is non-SPDX while ProjectLicense is a
	//     valid SPDX expression, the field is replaced with a project-
	//     fallback entry (previously referred to as "harmonize").
	RequestedVersionLicense ResolvedLicense

	// Metadata
	AnalyzedAt time.Time
	Duration   time.Duration
	Error      error
	// GitHubLookupError preserves a failed repository lookup when another
	// error already controls assessment and may be cleared by a fallback.
	GitHubLookupError error `json:"-"`
}

// HasRecentStableRelease determines if there was a recent stable release within the given days
func (a *Analysis) HasRecentStableRelease(days int) bool {
	return a.hasRecentStableReleaseAt(days, time.Now())
}

// HasRecentPrereleaseRelease determines if there was a recent prerelease within the given days
func (a *Analysis) HasRecentPrereleaseRelease(days int) bool {
	return a.hasRecentPrereleaseReleaseAt(days, time.Now())
}

// ObservePyPIPublishedAt records at as PyPIPublishedAt when at is non-zero and
// either no time is recorded yet or at is earlier than the recorded one. A nil
// receiver is a no-op.
func (a *Analysis) ObservePyPIPublishedAt(at time.Time) {
	if a == nil {
		return
	}
	if !at.IsZero() && (a.PyPIPublishedAt.IsZero() || at.Before(a.PyPIPublishedAt)) {
		a.PyPIPublishedAt = at
	}
}

// HasRequestedVersionInfo determines if requested version information is available
func (a *Analysis) HasRequestedVersionInfo() bool {
	return a.ReleaseInfo != nil &&
		a.ReleaseInfo.RequestedVersion != nil &&
		a.ReleaseInfo.RequestedVersion.Version != ""
}

// HasCommitData returns true when GitHub commit history was actually fetched.
// When GITHUB_TOKEN is not set, RepoState is created but CommitStats remains nil.
func (a *Analysis) HasCommitData() bool {
	return a.RepoState != nil && a.RepoState.CommitStats != nil
}

// IsVCSDirectDelivery returns true when the package ecosystem delivers updates
// directly via VCS (git tags/commits) rather than requiring a registry publish.
// For these ecosystems, recent commits are equivalent to a release from the
// consumer's perspective.
//
// VCS-direct ecosystems:
//   - golang: `go get` resolves modules from Git tags/commits via the Go module proxy
//   - composer: Composer can resolve packages directly from VCS repositories (VCS mode)
//
// Registry-dependent ecosystems (npm, pypi, maven, nuget, cargo, gem, hex):
//
//	Consumers install from a central registry; commits alone do not reach users.
func (a *Analysis) IsVCSDirectDelivery() bool {
	if a.Package == nil {
		return false
	}
	switch a.Package.Ecosystem {
	case "golang", "composer":
		return true
	default:
		return false
	}
}

// DependencyGraphSourceDepsDev names the provider of DirectDepsCount and
// TransitiveDepsCount: the deps.dev GetDependencies API.
const DependencyGraphSourceDepsDev = "deps.dev"

// HasRuntimeDependencyCounts reports whether DirectDepsCount and
// TransitiveDepsCount may be reported as the dependencies the package needs.
// It is false when no graph was retrieved, when the graph's version is
// unknown, and for cargo, whose deps.dev graph also contains dev and optional
// dependencies. See ADR-0034.
func (a *Analysis) HasRuntimeDependencyCounts() bool {
	if !a.HasDependencyGraph || a.DependencyGraphVersion == "" || a.Package == nil {
		return false
	}
	return !strings.EqualFold(strings.TrimSpace(a.Package.Ecosystem), "cargo")
}

// HasRecentCommit checks if there's a recent commit within the given days
func (a *Analysis) HasRecentCommit(days int) bool {
	if a.RepoState == nil {
		return false
	}
	return a.GetDaysSinceLastCommit() <= days
}

// HasRecentHumanCommit checks if there's a recent human commit within the given days
func (a *Analysis) HasRecentHumanCommit(days int) bool {
	return a.hasRecentHumanCommitAt(days, time.Now())
}

// GetDaysSinceLastCommit returns days since the last commit
func (a *Analysis) GetDaysSinceLastCommit() int {
	if a.RepoState == nil {
		return 9999 // Large number if no data
	}
	return a.RepoState.DaysSinceLastCommit
}

// GetDaysSinceLastHumanCommit returns days since the last human commit
func (a *Analysis) GetDaysSinceLastHumanCommit() int {
	return a.daysSinceLastHumanCommitAt(time.Now())
}

// GetLastHumanCommitYears returns years since the last human commit
func (a *Analysis) GetLastHumanCommitYears() float64 {
	return a.lastHumanCommitYearsAt(time.Now())
}

// HasPublishData returns true when at least one version slot has a non-zero publish date.
func (a *Analysis) HasPublishData() bool {
	return a.hasPublishDataAt(time.Now())
}

// GetDaysSinceLatestPublish returns the number of days since the most recently
// published version across all known version slots (stable, prerelease, maxSemver, requested).
// Returns 9999 when no publish date is available.
func (a *Analysis) GetDaysSinceLatestPublish() int {
	return a.daysSinceLatestPublishAt(time.Now())
}

// GetBotRatio gets the ratio of bot commits
func (a *Analysis) GetBotRatio() float64 {
	if a.RepoState == nil || a.RepoState.CommitStats == nil {
		return 0.0
	}
	return a.RepoState.CommitStats.BotRatio
}

// IsArchived returns whether the repository is archived
func (a *Analysis) IsArchived() bool {
	if a == nil || a.RepoState == nil {
		return false
	}
	return a.RepoState.IsArchived
}

// AdvisoryDBUnmaintained reports whether a third-party advisory database has
// flagged the package or its selected release as unmaintained. See AdvisoryDBState.
func (a *Analysis) AdvisoryDBUnmaintained() bool {
	return a != nil && a.AdvisoryDBState != nil && a.AdvisoryDBState.Unmaintained
}

// AllReleasesYanked reports whether the package registry has yanked every
// published release of this package. See RegistryState.
func (a *Analysis) AllReleasesYanked() bool {
	return a != nil && a.RegistryState != nil && a.RegistryState.AllReleasesYanked
}

// DormantBurst reports whether the analysed version came out in a burst across
// release lines after a long silence. See DetectDormantBurst for the parameters.
func (a *Analysis) DormantBurst(now time.Time, minSilence, maxAge time.Duration) *DormantBurst {
	if a == nil || a.Package == nil {
		return nil
	}
	return DetectDormantBurst(a.ReleaseHistory, a.Package.Version, now, minSilence, maxAge)
}

// IsDisabled returns whether the repository is disabled
func (a *Analysis) IsDisabled() bool {
	if a == nil || a.RepoState == nil {
		return false
	}
	return a.RepoState.IsDisabled
}

// IsMaintenanceOk determines if the maintenance score is sufficient
func (a *Analysis) IsMaintenanceOk() bool {
	if a.Scores == nil {
		return false
	}
	if maintainedScore, exists := a.Scores["Maintained"]; exists {
		return float64(maintainedScore.Value()) >= 3.0 // MaintLow constant value
	}
	return false
}

// ============================================================================
// Scorecard data processing methods (migrated from types.Result)
// ============================================================================

// GetCheckMap converts each Scorecard check result to a name->score map
// Returns: Map with check names as keys and score values as values
func (a *Analysis) GetCheckMap() map[string]float64 {
	if len(a.Scores) == 0 {
		return make(map[string]float64)
	}

	m := make(map[string]float64, len(a.Scores))
	for name, scoreEntity := range a.Scores {
		m[name] = float64(scoreEntity.Value())
	}
	return m
}

// GetScore gets the score for a specified check name
// Args: name - check name
// Returns: score value (0-10), -1 if not found
func (a *Analysis) GetScore(name string) float64 {
	if scoreEntity, exists := a.Scores[name]; exists {
		return float64(scoreEntity.Value())
	}
	return -1
}

// HasError returns whether the analysis encountered an error
func (a *Analysis) HasError() bool {
	return a.Error != nil || a.GitHubLookupError != nil
}

// GetErrorMessage reports failures that remain after assessment fallbacks.
func (a *Analysis) GetErrorMessage() string {
	if err := errors.Join(a.Error, a.GitHubLookupError); err != nil {
		return err.Error()
	}
	return ""
}

// HasDeprecatedRequestedVersion reports whether the requested version is marked deprecated upstream.
// Returns false if no requested version info is available.
func (a *Analysis) HasDeprecatedRequestedVersion() bool {
	if a.ReleaseInfo == nil || a.ReleaseInfo.RequestedVersion == nil {
		return false
	}
	return a.ReleaseInfo.RequestedVersion.IsDeprecated
}

// TODO
// AllCandidateVersionsDeprecated reports whether both Stable and MaxSemver versions
// are marked deprecated upstream. This avoids false positives where only a single
// channel is deprecated (e.g., temporary yank) and should be combined with inactivity
// or primary EOL signals before driving a lifecycle EOL classification.

// CreateLifecycleAssessment creates a lifecycle assessment for this analysis using the domain assessor service
// This method encapsulates the lifecycle assessment creation logic within the domain layer
// GetLifecycleResult returns the lifecycle axis assessment if present.
func (a *Analysis) GetLifecycleResult() *AssessmentResult {
	if a == nil || a.AxisResults == nil {
		return nil
	}
	return a.AxisResults[LifecycleAxis]
}

// DependencyAdvisoryAge returns the dependency advisory that decided the
// lifecycle label, or nil when the package's own data decided it. See ADR-0032.
func (a *Analysis) DependencyAdvisoryAge() *DependencyAdvisoryAge {
	if r := a.GetLifecycleResult(); r != nil {
		return r.DependencyAdvisoryAge
	}
	return nil
}

// DependencyAdvisoryAgeUnknown reports whether the lifecycle label rests on a
// dependency advisory whose OSV lookup failed, so the label might have been
// EOL-Effective.
func (a *Analysis) DependencyAdvisoryAgeUnknown() bool {
	d := a.DependencyAdvisoryAge()
	return d != nil && d.Status == DependencyAdvisoryUnknown
}

// ============================================================================
// External API convenience methods (for Go package users)
// ============================================================================

// FinalMaintenanceStatus derives a single high-level maintenance status for UI/consumers.
// Precedence: EOL (EOL-Confirmed or EOL-Effective) > EOL-Scheduled > lifecycle assessment label > Review Needed.
func (a *Analysis) FinalMaintenanceStatus() MaintenanceStatus {
	if a == nil {
		return LabelReviewNeeded
	}
	if a.EOL.IsEOL() {
		if a.EOL.ScheduledAt != nil {
			return LabelEOLEffective
		}
		return LabelEOLConfirmed
	}
	if a.EOL.IsPlannedEOL() {
		return LabelEOLScheduled
	}
	if lr := a.GetLifecycleResult(); lr != nil {
		return MaintenanceStatus(lr.Label)
	}
	return LabelReviewNeeded
}

// GetBuildHealthResult returns the build_health axis assessment if present.
func (a *Analysis) GetBuildHealthResult() *AssessmentResult {
	if a == nil || a.AxisResults == nil {
		return nil
	}
	return a.AxisResults[BuildHealthAxis]
}

// DisplayPURL returns the most user-meaningful PURL for presentation (original if available, otherwise effective).
func (a *Analysis) DisplayPURL() string {
	if a == nil {
		return ""
	}
	if a.OriginalPURL != "" {
		return a.OriginalPURL
	}
	return a.EffectivePURL
}

// IsVersionResolved reports whether EffectivePURL includes a non-empty version component.
// Uses the PURL parser to correctly handle namespaced PURLs (e.g. pkg:npm/@scope/name
// where "@" appears in the namespace, not as a version delimiter).
func (a *Analysis) IsVersionResolved() bool {
	if a == nil || a.EffectivePURL == "" {
		return false
	}
	return purl.HasVersion(a.EffectivePURL)
}

// EnsureCanonical populates CanonicalKey if empty using the OriginalPURL (preferring it) or EffectivePURL.
func (a *Analysis) EnsureCanonical() {
	if a == nil || a.CanonicalKey != "" {
		return
	}
	raw := a.OriginalPURL
	if raw == "" {
		raw = a.EffectivePURL
	}
	if raw == "" {
		return
	}
	a.CanonicalKey = purl.CanonicalKey(raw)
}

// hasRecentStableReleaseAt is HasRecentStableRelease judged at now, so the
// lifecycle assessor reads every age against one AssessmentInput.Now.
func (a *Analysis) hasRecentStableReleaseAt(days int, now time.Time) bool {
	if a.ReleaseInfo == nil || a.ReleaseInfo.StableVersion == nil {
		return false
	}
	if a.ReleaseInfo.StableVersion.PublishedAt.IsZero() {
		return false
	}
	return daysBetween(a.ReleaseInfo.StableVersion.PublishedAt, now) <= days
}

// hasRecentPrereleaseReleaseAt is HasRecentPrereleaseRelease judged at now.
func (a *Analysis) hasRecentPrereleaseReleaseAt(days int, now time.Time) bool {
	if a.ReleaseInfo == nil || a.ReleaseInfo.PreReleaseVersion == nil {
		return false
	}
	if a.ReleaseInfo.PreReleaseVersion.PublishedAt.IsZero() {
		return false
	}
	return daysBetween(a.ReleaseInfo.PreReleaseVersion.PublishedAt, now) <= days
}

// hasRecentHumanCommitAt is HasRecentHumanCommit judged at now.
func (a *Analysis) hasRecentHumanCommitAt(days int, now time.Time) bool {
	if a.RepoState == nil {
		return false
	}
	return a.daysSinceLastHumanCommitAt(now) <= days
}

// daysSinceLastHumanCommitAt is GetDaysSinceLastHumanCommit judged at now.
func (a *Analysis) daysSinceLastHumanCommitAt(now time.Time) int {
	if a.RepoState == nil || a.RepoState.LatestHumanCommit == nil {
		return 9999 // Large number if no data
	}
	return daysBetween(*a.RepoState.LatestHumanCommit, now)
}

// lastHumanCommitYearsAt is GetLastHumanCommitYears judged at now.
func (a *Analysis) lastHumanCommitYearsAt(now time.Time) float64 {
	days := a.daysSinceLastHumanCommitAt(now)
	if days == 9999 {
		return 999.0 // Large number if no data
	}
	return float64(days) / 365.0
}

// hasPublishDataAt is HasPublishData judged at now.
func (a *Analysis) hasPublishDataAt(now time.Time) bool {
	return a.daysSinceLatestPublishAt(now) != 9999
}

// daysSinceLatestPublishAt is GetDaysSinceLatestPublish judged at now.
func (a *Analysis) daysSinceLatestPublishAt(now time.Time) int {
	if a.ReleaseInfo == nil {
		return 9999
	}
	minDays := 9999
	candidates := []*VersionDetail{
		a.ReleaseInfo.StableVersion,
		a.ReleaseInfo.PreReleaseVersion,
		a.ReleaseInfo.MaxSemverVersion,
		a.ReleaseInfo.RequestedVersion,
	}
	for _, v := range candidates {
		if v != nil && !v.PublishedAt.IsZero() {
			days := daysBetween(v.PublishedAt, now)
			if days < minDays {
				minDays = days
			}
		}
	}
	return minDays
}

// daysBetween counts whole days from t to now.
func daysBetween(t, now time.Time) int { return int(now.Sub(t).Hours() / 24) }

// UnmatchedPackage records a same-named registry package that was not used for
// a GitHub URL input. RepoURL is the package's own repository link, empty when
// the package has none.
type UnmatchedPackage struct {
	PURL    string
	RepoURL string
}
