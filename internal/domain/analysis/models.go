// Package analysis defines the core domain models and value objects
package analysis

import (
	"slices"
	"strings"
	"time"
)

// ResolvedLicense represents normalized license information used at project
// level (Analysis.ProjectLicense) and requested-version level
// (Analysis.RequestedVersionLicense). The data model is documented in
// docs/adr/0019-license-expression-of-truth.md.
//
// Fields:
//   - Expression: canonical SPDX expression string, or "" / "NOASSERTION".
//     Expression == "" means uzomuzo could not parse / recognize any SPDX
//     content; Expression == "NOASSERTION" preserves the SPDX 2.3 §A.1.5
//     sentinel emitted by upstream. Compound expressions (AND / OR / WITH /
//     +) survive in this single string — never split across slice entries.
//   - Source: provenance (see license_sources.go constants).
//   - Raw: upstream-original string verbatim. NEVER overwritten by the
//     normalizer; preserved for audit trail and SBOM `name` fallback when
//     Expression is empty (per CycloneDX 1.6 / SPDX 2.3 LicenseRef path).
//
// Zero value (all empty) means no license detected.
type ResolvedLicense struct {
	Expression string
	Source     string
	Raw        string
}

// IsZero reports whether this license carries no information at all —
// neither a recognized SPDX expression nor an upstream original to fall back
// on. A zero ResolvedLicense means we did not detect ANY project / version
// license data.
func (r ResolvedLicense) IsZero() bool {
	return r.Expression == "" && r.Source == "" && r.Raw == ""
}

// IsNonStandard reports whether the upstream provided license information,
// but it could not be mapped to a canonical SPDX expression (non-SPDX /
// ambiguous / proprietary wording). It intentionally excludes the pure zero
// case (no data) and any successfully recognized SPDX expression
// (including "NOASSERTION").
//
// Detection rules:
//   - NOT IsZero (we have some data)
//   - Expression is empty (normalization could not produce SPDX)
//   - Source is one of the known non-standard / raw indicators:
//   - LicenseSourceDepsDevProjectNonStandard
//   - LicenseSourceGitHubProjectNonStandard
//   - LicenseSourceDepsDevVersionRaw
//   - LicenseSourceGitHubVersionRaw (reserved / future)
//   - LicenseSourceMavenPOMNonStandard
//   - LicenseSourceClearlyDefinedNonStandard
//
// Notes:
//   - A promoted or fallback SPDX (derived-from-version / project-fallback)
//     is NEVER non-standard.
//   - "NOASSERTION" is a recognized SPDX value, not a non-standard one.
func (r ResolvedLicense) IsNonStandard() bool {
	if r.IsZero() {
		return false
	}
	if r.Expression != "" { // any recognized SPDX (including "NOASSERTION") => standard
		return false
	}
	switch r.Source {
	case LicenseSourceDepsDevProjectNonStandard,
		LicenseSourceGitHubProjectNonStandard,
		LicenseSourceDepsDevVersionRaw,
		LicenseSourceGitHubVersionRaw,
		LicenseSourceMavenPOMNonStandard,
		LicenseSourceClearlyDefinedNonStandard:
		return true
	default:
		return false
	}
}

// IsUsableSPDX reports whether Expression carries an SPDX value that downstream
// consumers can act on (policy checks, compliance reports, leaf inspection) —
// excluding the SPDX 2.3 §A.1.5 "NOASSERTION" sentinel, which is *recognized*
// (not non-standard) but conveys "upstream refused to assert" rather than a
// real license. Use this instead of inlining `Expression != "" && Expression
// != "NOASSERTION"`: the predicate is a property of ResolvedLicense and must
// stay aligned with `IsZero` / `IsNonStandard` (per ADR-0019).
//
// Compound expressions like `"MIT OR Apache-2.0"` return true; single-leaf
// canonical SPDX returns true; `""` and `"NOASSERTION"` return false.
func (r ResolvedLicense) IsUsableSPDX() bool {
	return r.Expression != "" && r.Expression != "NOASSERTION"
}

// Repository represents a code repository being analyzed
type Repository struct {
	URL         string
	Owner       string
	Name        string
	StarsCount  int
	ForksCount  int
	Language    string
	Description string
	LastCommit  time.Time
	// DefaultBranch is the canonical default branch name (e.g. main, master) fetched via GitHub GraphQL.
	// It enables downstream fetchers (README, go.mod, etc.) to avoid guessing common branch names.
	DefaultBranch string
	// Summary is a short, UI-ready, normalized one-line description (≤200 runes).
	// Per-source provenance:
	//   - GitHub repos:      GraphQL repository.description (already short).
	//   - deps.dev Project:  project.description (repo-level, short).
	//   - PyPI packages:     info.summary from PyPI JSON API (overrides above for ecosystem=pypi).
	// Empty when no source provided a usable value. Description (above) is preserved unchanged
	// for consumers that want the raw upstream value; see NormalizeSummary for the rules.
	Summary string
	// Topics holds GitHub repository topics (already-lowercased tags) returned by the
	// repositoryTopics GraphQL connection (capped at 20). Sentinel values:
	//   - nil       : not fetched (no GitHub token, non-GitHub host, or fetch failed)
	//   - []string{}: fetched successfully, repository has zero topics configured
	//   - non-empty : fetched topics in GitHub-returned order, deduplicated
	Topics []string
}

// Package represents a package being analyzed
type Package struct {
	PURL      string
	Ecosystem string
	Version   string
}

// PackageLinks groups package-level (version-agnostic) canonical links.
// Zero values are ignored by consumers.
type PackageLinks struct {
	HomepageURL string // canonical project homepage
	RegistryURL string // official registry landing page for the package (no version)
}

// ReleaseInfo represents release information for a repository
type ReleaseInfo struct {
	StableVersion     *VersionDetail
	PreReleaseVersion *VersionDetail
	MaxSemverVersion  *VersionDetail
	RequestedVersion  *VersionDetail
}

// VersionDetail represents details of a specific version
type VersionDetail struct {
	Version      string
	PublishedAt  time.Time
	IsPrerelease bool
	// IsDeprecated indicates the upstream has deprecated / retracted / yanked this specific version.
	// Propagated from deps.dev API Version.IsDeprecated.
	//
	// Consumed as a fallback EOL signal by eolevaluator's applyDepsDevDeprecated rule
	// for ecosystems without authoritative ecosystem-specific rules (golang, gem, pub,
	// conan). For ecosystems with authoritative rules (npm, NuGet, Packagist,
	// Maven, PyPI, cargo, hex), this field remains informational and the ecosystem-specific
	// rule's verdict takes precedence via short-circuiting in the rule chain.
	IsDeprecated bool
	// RegistryURL points to the registry page specific to this version (flattened from former VersionLinks)
	RegistryURL string
	// Advisories lists security advisories (GHSA / CVE / OSV / other) affecting this version.
	// We collect all advisoryKeys (no prefix filtering) to avoid missing important data.
	Advisories []Advisory
	// MaintenanceNotices lists unscored RustSec maintenance notices and their
	// mirrors separately from Advisories, preserving each entry's provenance.
	MaintenanceNotices []Advisory
}

// Advisory represents a single security advisory reference.
// Source is a normalized identifier (GHSA, CVE, OSV, OTHER).
type Advisory struct {
	ID     string
	Source string
	URL    string
	// Title is the advisory summary (e.g., "SQL Injection in foo"). Empty if not fetched.
	Title string
	// CVSS3Score is the CVSS v3 base score (0.0–10.0). Zero means unknown/not fetched.
	CVSS3Score float64
	// CVSS4Score is the published CVSS v4 score used when CVSS3Score is absent. See ADR-0037.
	CVSS4Score float64
	// CVSS4Known distinguishes a valid v4 zero (NONE) from an absent score.
	CVSS4Known bool
	// CVSS4LookupFailed records a failed or over-budget OSV v4 lookup.
	CVSS4LookupFailed bool
	// Severity is the effective CVSS band: NONE/LOW/MEDIUM/HIGH/CRITICAL. Empty means unknown.
	Severity string
	// Relation indicates whether this advisory affects the package directly or via a transitive dependency.
	// Values: "DIRECT", "TRANSITIVE", or "" (unknown/legacy — treated as direct).
	Relation string
	// DependencyName identifies the transitive dependency this advisory originates from.
	// Format: "name@version" (e.g., "qs@6.5.5"). Empty for direct advisories.
	DependencyName string
	// Published is the OSV publication date recorded for a dependency advisory
	// with successful deps.dev detail and a known HIGH effective score. Zero means
	// no publication-date fact was recorded; a retained deps.dev-404 advisory
	// may have been checked for withdrawal. See ADR-0036.
	Published time.Time
	// ReviewedSeverity is the advisory database's reviewed rating (OSV
	// database_specific.severity, e.g. GitHub's MODERATE), upper-cased. Empty
	// when no reviewed rating was recorded, including after a withdrawal-only
	// check of a retained deps.dev-404 advisory. See ADR-0036.
	ReviewedSeverity string
	// RecordLookup records the OSV age-fact lookup outcome for a dependency
	// advisory with successful deps.dev detail and a known HIGH effective score.
	// Zero means no publication-date or reviewed-severity lookup result was
	// recorded; a retained deps.dev-404 advisory may still have been checked
	// for withdrawal. See ADR-0036.
	RecordLookup AdvisoryRecordLookup
}

// AdvisoryRecordLookup is the outcome of looking an advisory up by ID in OSV.
type AdvisoryRecordLookup string

// AdvisoryRecordLookup values. The zero value means no publication-date or
// reviewed-severity lookup result was recorded, including after a check of a
// retained deps.dev-404 advisory. See ADR-0036.
const (
	AdvisoryRecordNotLookedUp  AdvisoryRecordLookup = ""
	AdvisoryRecordFound        AdvisoryRecordLookup = "found"
	AdvisoryRecordNotFound     AdvisoryRecordLookup = "not_found"
	AdvisoryRecordWithdrawn    AdvisoryRecordLookup = "withdrawn"
	AdvisoryRecordLookupFailed AdvisoryRecordLookup = "lookup_failed"
)

// EffectiveSeverityScore selects the v3 score when present, otherwise v4.
func (a Advisory) EffectiveSeverityScore() (float64, bool) {
	if a.CVSS3Score > 0 {
		return a.CVSS3Score, true
	}
	return a.CVSS4Score, a.CVSS4Known
}

// IsKnownHighSeverity reports whether the effective score reaches threshold.
func (a Advisory) IsKnownHighSeverity(threshold float64) bool {
	score, known := a.EffectiveSeverityScore()
	return known && score >= threshold
}

// Advisory Relation constants.
const (
	AdvisoryRelationDirect     = "DIRECT"
	AdvisoryRelationTransitive = "TRANSITIVE"
)

// DirectAdvisories returns advisories that affect the package directly (Relation is DIRECT or empty).
func (vd *VersionDetail) DirectAdvisories() []Advisory {
	var result []Advisory
	for _, a := range vd.Advisories {
		if a.Relation == AdvisoryRelationDirect || a.Relation == "" {
			result = append(result, a)
		}
	}
	return result
}

// TransitiveAdvisories returns advisories that affect transitive dependencies.
func (vd *VersionDetail) TransitiveAdvisories() []Advisory {
	var result []Advisory
	for _, a := range vd.Advisories {
		if a.Relation == AdvisoryRelationTransitive {
			result = append(result, a)
		}
	}
	return result
}

// DirectAdvisoryCount returns the count of direct advisories.
func (vd *VersionDetail) DirectAdvisoryCount() int {
	count := 0
	for _, a := range vd.Advisories {
		if a.Relation == AdvisoryRelationDirect || a.Relation == "" {
			count++
		}
	}
	return count
}

// TransitiveAdvisoryCount returns the count of transitive advisories.
func (vd *VersionDetail) TransitiveAdvisoryCount() int {
	count := 0
	for _, a := range vd.Advisories {
		if a.Relation == AdvisoryRelationTransitive {
			count++
		}
	}
	return count
}

// MaxTransitiveCVSS3 returns the highest CVSS3 score among transitive advisories, or 0 if none.
func (vd *VersionDetail) MaxTransitiveCVSS3() float64 {
	var max float64
	for _, a := range vd.Advisories {
		if a.Relation == AdvisoryRelationTransitive && a.CVSS3Score > max {
			max = a.CVSS3Score
		}
	}
	return max
}

// SeverityFromCVSS3 maps a CVSS v3 base score to a severity label per the CVSS v3 specification.
// Returns empty string for zero (unknown/not fetched).
func SeverityFromCVSS3(score float64) string {
	switch {
	case score <= 0:
		return ""
	case score <= 3.9:
		return "LOW"
	case score <= 6.9:
		return "MEDIUM"
	case score <= 8.9:
		return "HIGH"
	default:
		return "CRITICAL"
	}
}

// SeverityFromScore maps a known v3 or v4 score to its shared numeric band.
func SeverityFromScore(score float64, known bool) string {
	if !known {
		return ""
	}
	if score == 0 {
		return "NONE"
	}
	return SeverityFromCVSS3(score)
}

// MaxCVSS3 returns the highest CVSS3 score among advisories, or 0 if none have severity data.
func (vd *VersionDetail) MaxCVSS3() float64 {
	var max float64
	for _, a := range vd.Advisories {
		if a.CVSS3Score > max {
			max = a.CVSS3Score
		}
	}
	return max
}

// MaxCVSS4 returns the maximum v4 fallback score, including a known zero.
func (vd *VersionDetail) MaxCVSS4() (float64, bool) {
	var max float64
	known := false
	for _, a := range vd.Advisories {
		if a.CVSS3Score <= 0 && a.CVSS4Known && (!known || a.CVSS4Score > max) {
			max, known = a.CVSS4Score, true
		}
	}
	return max, known
}

// MaxEffectiveSeverityScore returns the highest effective score and its presence.
func (vd *VersionDetail) MaxEffectiveSeverityScore() (float64, bool) {
	var max float64
	known := false
	for _, a := range vd.Advisories {
		if score, ok := a.EffectiveSeverityScore(); ok && (!known || score > max) {
			max, known = score, true
		}
	}
	return max, known
}

// MaxTransitiveEffectiveSeverityScore returns the highest dependency score.
func (vd *VersionDetail) MaxTransitiveEffectiveSeverityScore() (float64, bool) {
	var max float64
	known := false
	for _, a := range vd.Advisories {
		if a.Relation != AdvisoryRelationTransitive {
			continue
		}
		if score, ok := a.EffectiveSeverityScore(); ok && (!known || score > max) {
			max, known = score, true
		}
	}
	return max, known
}

// MaxTransitiveCVSS4 returns the maximum v4 fallback score in dependencies.
func (vd *VersionDetail) MaxTransitiveCVSS4() (float64, bool) {
	var max float64
	known := false
	for _, a := range vd.Advisories {
		if a.Relation == AdvisoryRelationTransitive && a.CVSS3Score <= 0 && a.CVSS4Known && (!known || a.CVSS4Score > max) {
			max, known = a.CVSS4Score, true
		}
	}
	return max, known
}

// HighSeverityAdvisoryCount returns the count with an effective score at or above threshold.
func (vd *VersionDetail) HighSeverityAdvisoryCount(threshold float64) int {
	count := 0
	for _, a := range vd.Advisories {
		if a.IsKnownHighSeverity(threshold) {
			count++
		}
	}
	return count
}

// ExcludingAdvisories returns a copy of vd holding only the advisories whose ID
// is not in ids (compared case-insensitively). Returns vd unchanged when ids is
// empty, and never mutates the receiver.
func (vd *VersionDetail) ExcludingAdvisories(ids []string) *VersionDetail {
	if vd == nil || len(ids) == 0 || len(vd.Advisories) == 0 {
		return vd
	}
	kept := make([]Advisory, 0, len(vd.Advisories))
	for _, a := range vd.Advisories {
		if slices.ContainsFunc(ids, func(id string) bool { return id != "" && strings.EqualFold(a.ID, id) }) {
			continue
		}
		kept = append(kept, a)
	}
	out := *vd
	out.Advisories = kept
	return &out
}

// DirectOnly returns a copy of vd holding only the advisories against the
// package itself (Relation DIRECT or empty). Returns nil for a nil receiver and
// never mutates the receiver. See ADR-0032.
func (vd *VersionDetail) DirectOnly() *VersionDetail {
	if vd == nil {
		return nil
	}
	out := *vd
	out.Advisories = vd.DirectAdvisories()
	return &out
}

// UnknownSeverityAdvisoryCount returns the count with no known v3 or v4 score.
func (vd *VersionDetail) UnknownSeverityAdvisoryCount() int {
	count := 0
	for _, a := range vd.Advisories {
		if _, known := a.EffectiveSeverityScore(); !known {
			count++
		}
	}
	return count
}

// CountCVSS4LookupFailures counts analyses with a failed v4 fallback lookup.
// See ADR-0037.
func CountCVSS4LookupFailures(analyses map[string]*Analysis) int {
	count := 0
	for _, a := range analyses {
		if a == nil || a.ReleaseInfo == nil {
			continue
		}
		failed := false
		for _, vd := range []*VersionDetail{a.ReleaseInfo.StableVersion, a.ReleaseInfo.MaxSemverVersion} {
			if vd == nil {
				continue
			}
			for _, adv := range vd.Advisories {
				if adv.CVSS4LookupFailed {
					failed = true
					break
				}
			}
		}
		if failed {
			count++
		}
	}
	return count
}

// LatestVersionDetail returns the highest-priority VersionDetail per priority order:
// Stable > MaxSemver > PreRelease > Requested. Returns nil if no version exists.
func (ri *ReleaseInfo) LatestVersionDetail() *VersionDetail {
	if ri == nil {
		return nil
	}
	if ri.StableVersion != nil {
		return ri.StableVersion
	}
	if ri.MaxSemverVersion != nil {
		return ri.MaxSemverVersion
	}
	if ri.PreReleaseVersion != nil {
		return ri.PreReleaseVersion
	}
	if ri.RequestedVersion != nil {
		return ri.RequestedVersion
	}
	return nil
}

// LatestAdvisories returns (count, advisories) for the "latest" version per priority order:
// Stable > MaxSemver > PreRelease > Requested. If Stable exists it is always chosen even if zero length.
func (ri *ReleaseInfo) LatestAdvisories() (int, []Advisory) {
	vd := ri.LatestVersionDetail()
	if vd == nil {
		return 0, nil
	}
	return len(vd.Advisories), vd.Advisories
}

// CommitStats represents commit statistics
type CommitStats struct {
	Total       int
	BotCommits  int
	UserCommits int
	BotRatio    float64
	UserRatio   float64
}

// Registry names recorded in RegistryState.Registry.
const (
	// RegistryPyPI identifies pypi.org.
	RegistryPyPI = "PyPI"
	// RegistryCrates identifies crates.io.
	RegistryCrates = "crates.io"
	// RegistryHex identifies hex.pm.
	RegistryHex = "hex.pm"
)

// RegistryState captures package-level facts asserted by the package registry
// itself, as opposed to RepoState which describes the source repository host.
// The two can disagree: a repository may be actively developed while the
// registry has withdrawn every published release (e.g. conda on PyPI).
//
// A nil pointer means the facts were not obtained — the ecosystem is not one we
// ask, the client is unwired, the PURL was unparseable or carried a namespace,
// the package was not found, or the request failed. A non-nil value always means
// the registry answered, including when nothing is yanked.
type RegistryState struct {
	// AllReleasesYanked is true when the registry reports that every published
	// release of the package is yanked. It is a distribution-withdrawal signal
	// ("do not install this from here"), not end-of-life. See ADR-0022.
	AllReleasesYanked bool
	// Registry names the asserting registry: RegistryPyPI or RegistryCrates.
	Registry string
	// Reason is the registry-provided yank reason, normalized to a single line.
	// Empty when the registry does not carry one: crates.io never does, and
	// PyPI's yanked_reason may be null.
	Reason string
	// Reference is a registry UI URL where the fact can be verified.
	Reference string
}

// RepoState represents repository state information
type RepoState struct {
	LatestHumanCommit   *time.Time
	DaysSinceLastCommit int
	CommitStats         *CommitStats
	// IsArchived indicates the repository owner explicitly archived the repository.
	// Archived repos are intentionally put into read-only maintenance mode; code remains visible
	// but pushes, issues, and pull requests are typically disabled. This is a strong signal that
	// active development has ceased, yet the state is owner-driven and not inherently a policy / risk action.
	IsArchived bool
	// IsDisabled indicates GitHub (the platform) has disabled the repository (e.g. ToS / abuse / DMCA / policy action).
	// This is a platform-enforced state and is a higher severity signal than IsArchived: the project should be
	// treated as unusable or high-risk for new dependencies until reinstated. Users cannot self-mark this state.
	IsDisabled bool
	// IsFork flags that the repository is a fork (helpful for judging maintenance independence and original activity).
	IsFork bool
	// ForkSource is the immediate fork parent repository in "owner/repo" format (GitHub GraphQL parent.nameWithOwner).
	// Empty when IsFork is false, or when the fork's parent is private/inaccessible, or when GitHub data is unavailable.
	// Useful for LLM-based health assessment to suggest evaluating the upstream project instead of the fork.
	ForkSource string
}
