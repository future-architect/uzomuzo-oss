// Package uzomuzo re-exports key domain types for external use.
// This provides access to the rich domain model without requiring
// knowledge of internal package structure.
package uzomuzo

// Re-export domain types & constants for external use.
// This file intentionally contains ONLY aliases and constant passthroughs – no logic –
// to keep the public surface stable while allowing internal iterative changes.
//
// DDD Note: The domain model lives in internal/domain. We expose a curated façade here
// without leaking internal package paths to callers.

import (
	"time"

	domain "github.com/future-architect/uzomuzo-oss/internal/domain/analysis"
)

// =============================
// Type Aliases (public façade)
// =============================

// Analysis represents the complete security analysis result (aggregate root).
type Analysis = domain.Analysis

// Package represents a software package with its ecosystem & version info.
type Package = domain.Package

// ScoreEntity represents a single Scorecard check result.
type ScoreEntity = domain.ScoreEntity

// AssessmentResult represents a single axis assessment result (currently lifecycle axis is implemented).
type AssessmentResult = domain.AssessmentResult

// Signal records a single data point evaluated during lifecycle assessment.
type Signal = domain.Signal

// SignalRole classifies how a signal contributed to the assessment decision.
type SignalRole = domain.SignalRole

// Signal role values.
const (
	SignalUsed   SignalRole = domain.SignalUsed
	SignalAbsent SignalRole = domain.SignalAbsent
)

// Well-known signal names for lifecycle assessment interpretation.
const (
	SignalEOLSource           = domain.SignalEOLSource
	SignalEOLScheduledDate    = domain.SignalEOLScheduledDate
	SignalRepoArchived        = domain.SignalRepoArchived
	SignalRepoDisabled        = domain.SignalRepoDisabled
	SignalMaintainedScore     = domain.SignalMaintainedScore
	SignalLastHumanCommit     = domain.SignalLastHumanCommit
	SignalRecentStableRelease = domain.SignalRecentStableRelease
	SignalRecentPreRelease    = domain.SignalRecentPreRelease
	SignalAdvisoryCount       = domain.SignalAdvisoryCount
	SignalMaxAdvisorySeverity = domain.SignalMaxAdvisorySeverity
	SignalDaysSinceRelease    = domain.SignalDaysSinceRelease
	SignalEcosystemDelivery   = domain.SignalEcosystemDelivery
	SignalAllReleasesYanked   = domain.SignalAllReleasesYanked

	// SignalAdvisoryDBUnmaintained carries the advisory ID that marked the
	// package or its selected release unmaintained (see AdvisoryDBState).
	SignalAdvisoryDBUnmaintained = domain.SignalAdvisoryDBUnmaintained

	// SignalDormantReleaseBurst lists the releases published together across
	// release lines after a long silence; SignalDaysSilentBeforeRelease is that
	// silence in days; SignalVersionRemoved marks a version the registry no
	// longer serves (see ADR-0026).
	SignalDormantReleaseBurst     = domain.SignalDormantReleaseBurst
	SignalDaysSilentBeforeRelease = domain.SignalDaysSilentBeforeRelease
	SignalVersionRemoved          = domain.SignalVersionRemoved
)

// RepoState contains repository activity & archive/disable flags.
type RepoState = domain.RepoState

// RegistryState contains package-level facts asserted by the package registry,
// such as "every published release is yanked" (see ADR-0022).
type RegistryState = domain.RegistryState

// AdvisoryDBState reports RustSec maintenance markers for the whole crate or
// for a range covering Stable, falling back to MaxSemver when Stable is absent.
// Nil means the lookup did not run or failed. See ADR-0025 and ADR-0041.
type AdvisoryDBState = domain.AdvisoryDBState

// MaliciousState is the result of checking a package against OSV malicious advisories.
type MaliciousState = domain.MaliciousState

// MaliciousStatus distinguishes a completed malicious check from a failed lookup.
type MaliciousStatus = domain.MaliciousStatus

// MaliciousScope identifies whether an advisory covers one version or a whole package.
type MaliciousScope = domain.MaliciousScope

const (
	// MaliciousStatusClean means the OSV check found no matching advisory.
	MaliciousStatusClean = domain.MaliciousStatusClean
	// MaliciousStatusFlagged means an advisory covers the package or version.
	MaliciousStatusFlagged = domain.MaliciousStatusFlagged
	// MaliciousStatusLookupFailed means the OSV check did not complete.
	MaliciousStatusLookupFailed = domain.MaliciousStatusLookupFailed
	// MaliciousScopeVersion means the advisory covers the requested version.
	MaliciousScopeVersion = domain.MaliciousScopeVersion
	// MaliciousScopePackage means the advisory covers every version.
	MaliciousScopePackage = domain.MaliciousScopePackage
)

// DependencyAdvisoryAge names the dependency advisory that decided a dormant
// package whose HIGH advisories are all in dependencies (ADR-0032); see
// AssessmentResult.DependencyAdvisoryAge.
type DependencyAdvisoryAge = domain.DependencyAdvisoryAge

// DependencyAdvisoryAgeStatus says why that advisory does or does not make the
// package EOL-Effective.
type DependencyAdvisoryAgeStatus = domain.DependencyAdvisoryAgeStatus

// AdvisoryRecordLookup is the outcome of looking an advisory up in OSV
// (Advisory.RecordLookup).
type AdvisoryRecordLookup = domain.AdvisoryRecordLookup

const (
	// DependencyAdvisoryAged means an aged advisory made the package EOL-Effective.
	DependencyAdvisoryAged = domain.DependencyAdvisoryAged
	// DependencyAdvisoryUnknown means the OSV lookup failed; the package might have been EOL-Effective.
	DependencyAdvisoryUnknown = domain.DependencyAdvisoryUnknown
	// DependencyAdvisoryNotAged means the advisory is too recent; EligibleOn is the day it counts.
	DependencyAdvisoryNotAged = domain.DependencyAdvisoryNotAged
	// DependencyAdvisoryRatedBelowHigh means HIGH by CVSS score but rated lower by the advisory database.
	DependencyAdvisoryRatedBelowHigh = domain.DependencyAdvisoryRatedBelowHigh
	// DependencyAdvisoryRatingUnrecognized means the advisory database gives a rating this tool does not know.
	DependencyAdvisoryRatingUnrecognized = domain.DependencyAdvisoryRatingUnrecognized
	// DependencyAdvisoryUndated means OSV has no record or no publication date.
	DependencyAdvisoryUndated = domain.DependencyAdvisoryUndated
	// DependencyAdvisoryWithdrawn means the advisory database withdrew the advisory.
	DependencyAdvisoryWithdrawn = domain.DependencyAdvisoryWithdrawn
	// DependencyAdvisoryNotChecked means no OSV lookup was made.
	DependencyAdvisoryNotChecked = domain.DependencyAdvisoryNotChecked

	// AdvisoryRecordNotLookedUp (the zero value) means no publication-date or
	// reviewed-severity lookup result was recorded. A retained deps.dev-404
	// advisory may still have been checked for withdrawal. See ADR-0036.
	AdvisoryRecordNotLookedUp = domain.AdvisoryRecordNotLookedUp
	// AdvisoryRecordFound means OSV returned the record.
	AdvisoryRecordFound = domain.AdvisoryRecordFound
	// AdvisoryRecordNotFound means OSV has no record for the ID.
	AdvisoryRecordNotFound = domain.AdvisoryRecordNotFound
	// AdvisoryRecordWithdrawn means OSV returned the record marked withdrawn.
	AdvisoryRecordWithdrawn = domain.AdvisoryRecordWithdrawn
	// AdvisoryRecordLookupFailed means the lookup failed or ran out of time.
	AdvisoryRecordLookupFailed = domain.AdvisoryRecordLookupFailed

	// SignalTransitiveAdvisoryCount is the number of dependency advisories;
	// SignalAgedDependencyAdvisory names the aged one that decided (ADR-0032).
	SignalTransitiveAdvisoryCount = domain.SignalTransitiveAdvisoryCount
	SignalAgedDependencyAdvisory  = domain.SignalAgedDependencyAdvisory
)

// ReleaseHistory is the registry's publish time for every version of a
// package, including removed ones (npm only; see ADR-0026). Nil means the
// lookup did not run or failed.
type ReleaseHistory = domain.ReleaseHistory

// DormantBurst describes a release that came out after a long silence, on one
// release line or several (see ADR-0026 and ADR-0028).
type DormantBurst = domain.DormantBurst

// DormantRelease marks an analysed version that followed a long silence. It is
// carried next to the lifecycle label (see ADR-0028).
type DormantRelease = domain.DormantRelease

// DormantReleaseKind names the rule behind a DormantRelease.
type DormantReleaseKind = domain.DormantReleaseKind

// DormantRelease kinds.
const (
	// DormantReleaseBurstAcrossLines is a burst across release lines (ADR-0026).
	DormantReleaseBurstAcrossLines = domain.DormantReleaseBurstAcrossLines
	// DormantReleaseFresh is a recent return from silence on any line (ADR-0028).
	DormantReleaseFresh = domain.DormantReleaseFresh
)

// ReleaseAge marks an analysed version published within the young-release
// window, or one with no trustworthy publish time (see ADR-0031).
type ReleaseAge = domain.ReleaseAge

// ReleaseAgeStatus names the state of a ReleaseAge.
type ReleaseAgeStatus = domain.ReleaseAgeStatus

// ReleaseAgeSource names where a young version's publish time came from.
type ReleaseAgeSource = domain.ReleaseAgeSource

// PackageHistory is a registry's package-level publish record (npm and PyPI
// only; see ADR-0042). Nil means the lookup did not run, failed, or found no
// package.
type PackageHistory = domain.PackageHistory

// PackageAge records when a package was first published and whether it is
// still within NewPackageWindow (see ADR-0042).
type PackageAge = domain.PackageAge

// NewPackageWindow is how long after its first publish a package is marked as
// new (see ADR-0042).
const NewPackageWindow = domain.NewPackageWindow

// Existence records whether the public npm or PyPI registry has the package
// (see ADR-0043). Nil means no lookup was sent: another ecosystem, a
// namespaced PyPI PURL, an unwired client, a scan cancelled before the
// request, or GitHub URL input that did not resolve to an npm or PyPI package.
type Existence = domain.Existence

// ExistenceStatus names what the registry answered.
type ExistenceStatus = domain.ExistenceStatus

// Existence statuses and sources.
const (
	// ExistenceFound means the registry returned the package.
	ExistenceFound = domain.ExistenceFound
	// ExistenceNotFound means the registry answered HTTP 404, or every
	// version of the npm package was unpublished.
	ExistenceNotFound = domain.ExistenceNotFound
	// ExistenceUnknown means the lookup gave no clear answer, such as a
	// failure other than 404 or a response from another host or package.
	ExistenceUnknown = domain.ExistenceUnknown
	// ExistenceSourceNpm is the npm public registry.
	ExistenceSourceNpm = domain.ExistenceSourceNpm
	// ExistenceSourcePyPI is the Python Package Index.
	ExistenceSourcePyPI = domain.ExistenceSourcePyPI
)

// DependentsObservation records a measured dependents count and its scope (ADR-0033).
type DependentsObservation = domain.DependentsObservation

// DependentsSource identifies the provider of a dependents observation.
type DependentsSource = domain.DependentsSource

// Dependents observation providers.
const (
	DependentsSourceDepsDev   = domain.DependentsSourceDepsDev
	DependentsSourceRubyGems  = domain.DependentsSourceRubyGems
	DependentsSourcePackagist = domain.DependentsSourcePackagist
)

// ReleaseAge statuses and sources.
const (
	// ReleaseAgeYoung means the version was published within the window.
	ReleaseAgeYoung = domain.ReleaseAgeYoung
	// ReleaseAgeUnknown means no trustworthy publish time was available.
	ReleaseAgeUnknown = domain.ReleaseAgeUnknown
	// ReleaseAgeSourceNpm is the npm packument's time[version].
	ReleaseAgeSourceNpm = domain.ReleaseAgeSourceNpm
	// ReleaseAgeSourcePyPI is the earliest file upload in a PyPI response.
	ReleaseAgeSourcePyPI = domain.ReleaseAgeSourcePyPI
	// ReleaseAgeSourceDepsDev is deps.dev's requested-version release time.
	ReleaseAgeSourceDepsDev = domain.ReleaseAgeSourceDepsDev
)

// Registry names recorded in RegistryState.Registry.
const (
	RegistryPyPI   = domain.RegistryPyPI
	RegistryCrates = domain.RegistryCrates
	RegistryNpm    = domain.RegistryNpm
)

// ReleaseInfo contains prioritized release channel/version metadata.
type ReleaseInfo = domain.ReleaseInfo

// VersionDetail represents a specific release channel version.
// MaintenanceNotices holds Cargo maintenance notices excluded from Advisories.
type VersionDetail = domain.VersionDetail

// Advisory represents a security advisory affecting a version.
type Advisory = domain.Advisory

// Repository represents a code repository being analyzed.
type Repository = domain.Repository

// PackageLinks holds canonical project links.
type PackageLinks = domain.PackageLinks

// CommitStats represents commit statistics (total, bot, user counts and ratios).
type CommitStats = domain.CommitStats

// ResolvedLicense represents normalized license information.
type ResolvedLicense = domain.ResolvedLicense

// NewScoreEntity creates a new ScoreEntity with the given name, value, maxValue, and reason.
var NewScoreEntity = domain.NewScoreEntity

// EOLStatus aggregates primary-source EOL evaluation + evidences.
type EOLStatus = domain.EOLStatus

// EOLEvidence captures a single EOL evidence item.
type EOLEvidence = domain.EOLEvidence

// MaintenanceStatus enumerates maintenance status labels.
type MaintenanceStatus = domain.MaintenanceStatus

// EOLState enumerates the primary-source EOL decision state.
type EOLState = domain.EOLState

// =============================
// Maintenance Status Labels (constants)
// =============================
const (
	LabelActive       MaintenanceStatus = domain.LabelActive
	LabelStalled      MaintenanceStatus = domain.LabelStalled
	LabelLegacySafe   MaintenanceStatus = domain.LabelLegacySafe
	LabelEOLConfirmed MaintenanceStatus = domain.LabelEOLConfirmed
	LabelEOLEffective MaintenanceStatus = domain.LabelEOLEffective
	LabelEOLScheduled MaintenanceStatus = domain.LabelEOLScheduled
	LabelReviewNeeded MaintenanceStatus = domain.LabelReviewNeeded
)

// =============================
// Build Integrity Labels (constants)
// =============================

// BuildIntegrityLabel represents the build integrity assessment outcome.
type BuildIntegrityLabel = domain.BuildIntegrityLabel

const (
	BuildLabelHardened BuildIntegrityLabel = domain.BuildLabelHardened
	BuildLabelModerate BuildIntegrityLabel = domain.BuildLabelModerate
	BuildLabelWeak     BuildIntegrityLabel = domain.BuildLabelWeak
	BuildLabelUngraded BuildIntegrityLabel = domain.BuildLabelUngraded
)

// =============================
// EOL States (constants)
// =============================
const (
	EOLUnknown   EOLState = domain.EOLUnknown
	EOLNotEOL    EOLState = domain.EOLNotEOL
	EOLEndOfLife EOLState = domain.EOLEndOfLife
	EOLScheduled EOLState = domain.EOLScheduled
)

// =============================
// Helper Accessors
// =============================

// FinalMaintenanceStatus returns the final single maintenance status (wrapper over Analysis.FinalMaintenanceStatus).
// Prefer this over directly inspecting LifecycleAssessment/EOL for simple UI decisions.
func FinalMaintenanceStatus(a *Analysis) MaintenanceStatus { return a.FinalMaintenanceStatus() }

// LifecycleSummary provides a consolidated snapshot combining lifecycle assessment + primary-source EOL.
// This decouples callers from internal domain structs while giving richer context.
type LifecycleSummary struct {
	FinalLabel        MaintenanceStatus // priority-ordered final status (EOL-Confirmed/EOL-Effective > EOL-Scheduled > lifecycle-derived status > Review Needed)
	MaintenanceStatus MaintenanceStatus // raw maintenance status label (may be empty)
	LifecycleReason   string            // rationale for lifecycle assessment
	EOLState          string            // raw EOL state (Unknown / NotEOL / EOL / Planned)
	EOLHumanState     string            // human-friendly EOL state label
	Successor         string            // successor project reference (when available)
	ScheduledAt       *time.Time        // scheduled EOL date (for scheduled state)
	EOLEvidences      []EOLEvidence     // evidence list (may be empty)
	EOLReason         string            // catalog human judgment reason (English)
	EOLReasonJa       string            // catalog human judgment reason Japanese (if available)
}

// BuildLifecycleSummary constructs a LifecycleSummary from an Analysis.
// Safe for nil input.
func BuildLifecycleSummary(a *Analysis) LifecycleSummary {
	if a == nil {
		return LifecycleSummary{FinalLabel: LabelReviewNeeded, EOLState: string(EOLUnknown), EOLHumanState: "Unknown"}
	}
	ls := LifecycleSummary{FinalLabel: a.FinalMaintenanceStatus(), EOLState: string(a.EOL.State), EOLHumanState: a.EOL.HumanState(), Successor: a.EOL.Successor, ScheduledAt: a.EOL.ScheduledAt}
	ls.EOLReason = a.EOL.Reason
	ls.EOLReasonJa = a.EOL.ReasonJa
	if a.EOL.Evidences != nil {
		ls.EOLEvidences = make([]EOLEvidence, len(a.EOL.Evidences))
		copy(ls.EOLEvidences, a.EOL.Evidences)
	}
	if lr := a.GetLifecycleResult(); lr != nil {
		ls.MaintenanceStatus = domain.MaintenanceStatus(lr.Label)
		ls.LifecycleReason = lr.Reason
	}
	return ls
}
