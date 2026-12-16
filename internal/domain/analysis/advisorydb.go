package analysis

import (
	"slices"
	"strings"
	"time"
)

// UnmaintainedCooldown is how long an advisory must have been published before
// its unmaintained marker is admitted. A withdrawn advisory can be re-filed,
// and each re-file re-triggers downstream consumers that watch for a
// false-to-true transition of this fact. Nothing about a maintenance signal is
// urgent, so waiting costs little. See ADR-0025.
const UnmaintainedCooldown = 14 * 24 * time.Hour

// rustsecIDPrefix marks an advisory as curated by the RustSec advisory
// database. database_specific is source-defined, so the field is only
// trustworthy once the source is known.
const rustsecIDPrefix = "RUSTSEC-"

// InformationalUnmaintained is the database_specific.informational value that
// RustSec uses for "this crate is no longer maintained". The sibling values
// "unsound" and "notice" are different claims and are not admitted.
const InformationalUnmaintained = "unmaintained"

// AdvisoryRangeEvent is one event in an OSV affected range. Exactly one field
// is set per event, matching the OSV schema's one-key-per-event objects.
type AdvisoryRangeEvent struct {
	Introduced   string
	Fixed        string
	LastAffected string
	Limit        string
}

// AdvisoryRange is one version range of an OSV affected entry.
type AdvisoryRange struct {
	// Type is the OSV range type, e.g. "SEMVER", "ECOSYSTEM", "GIT".
	Type   string
	Events []AdvisoryRangeEvent
}

// AdvisoryAffected is one entry of an OSV advisory's affected list, reduced to
// the fields the maintenance classification reads.
type AdvisoryAffected struct {
	Ecosystem string
	Name      string
	Ranges    []AdvisoryRange
	// Versions is OSV's explicit enumeration of affected versions. A non-empty
	// list is never a package-wide claim.
	Versions []string
	// Informational carries database_specific.informational verbatim.
	Informational string
}

// AdvisoryRecord is one advisory reduced to the fields the maintenance
// classification reads. Infrastructure decodes OSV's wire shape onto this type;
// the type itself carries no serialization tags and no policy.
type AdvisoryRecord struct {
	ID      string
	Summary string
	CWEIDs  []string
	// Reference is an advisory URL a human can open to verify the fact.
	Reference string
	// Published is zero when the advisory carried no publication date or the
	// date did not parse. A zero value never satisfies the cooldown.
	Published time.Time
	// Withdrawn is true when the advisory database has retracted the advisory.
	Withdrawn bool
	// Severity is the database's reviewed rating, upper-cased (GitHub: LOW,
	// MODERATE, HIGH, CRITICAL). Empty when the record carries none.
	Severity string
	// CVSS4Score is the published CVSS v4 score when a usable vector was present.
	CVSS4Score float64
	CVSS4Known bool
	// NoSeverityEntries confirms that the by-ID record has no top-level or affected scores.
	NoSeverityEntries bool
	// Aliases are other identifiers of the same advisory (a GHSA or CVE ID).
	Aliases  []string
	Affected []AdvisoryAffected
}

// AdvisoryDBState captures maintenance facts asserted by a
// third-party advisory database (today: RustSec, reached through OSV).
//
// It is deliberately NOT part of EOLStatus: an advisory curator is not a
// primary source, and consumers may treat a primary-source EOL as authoritative
// enough to reopen a human decision. See ADR-0025 for the measurement behind
// that call.
//
// A nil *AdvisoryDBState means the databases were not asked — the ecosystem is
// not one we query, the client is unwired, the PURL was unparseable, or the
// request failed. A non-nil value always means the database answered,
// including when nothing is flagged.
type AdvisoryDBState struct {
	// Unmaintained is true when an admitted advisory marks the package or
	// its selected release as unmaintained.
	Unmaintained bool
	// AdvisoryID identifies the advisory the fact came from, empty when
	// Unmaintained is false.
	AdvisoryID string
	// Summary is the advisory's one-line summary, normalized for terminal
	// output. It is external text and may be empty.
	Summary string
	// Reference is an advisory URL where the fact can be verified.
	Reference string
	// Published is the advisory's publication date.
	Published time.Time
	// MarkerIDs lists the IDs of every admitted advisory, plus their aliases
	// when those name no other RustSec advisory, sorted and deduplicated. Nil
	// when Unmaintained is false. The assessor excludes
	// each of them when weighing vulnerabilities: a marker is filed as an
	// advisory, sometimes under several identities, but is not one.
	MarkerIDs []string
}

// ClassifyUnmaintained considers only package-wide maintenance markers.
// See ADR-0025.
func ClassifyUnmaintained(recs []AdvisoryRecord, ecosystem, name string, now time.Time) AdvisoryDBState {
	return ClassifyUnmaintainedForRelease(recs, ecosystem, name, now, nil)
}

// ClassifyUnmaintainedForRelease also admits markers whose SEMVER ranges cover
// the stable release, falling back to MaxSemver only when Stable is absent.
// A nil release leaves only package-wide markers eligible.
func ClassifyUnmaintainedForRelease(recs []AdvisoryRecord, ecosystem, name string, now time.Time, release *ReleaseInfo) AdvisoryDBState {
	var version string
	if selected := release.stableOrMax(); selected != nil {
		version = selected.Version
	}
	var best *AdvisoryRecord
	var markerIDs []string
	for i := range recs {
		rec := &recs[i]
		if !admitsUnmaintained(rec, ecosystem, name, version, now) {
			continue
		}
		markerIDs = append(markerIDs, rec.ID)
		if aliasesAreOneAdvisory(rec) {
			markerIDs = append(markerIDs, rec.Aliases...)
		}
		// Deterministic across runs: the same input set always yields the same
		// evidence, whatever order the database returned it in. Two records can
		// carry one ID and different evidence, so the ID alone is not an order.
		if best == nil || recordOrder(rec) < recordOrder(best) {
			best = rec
		}
	}
	if best == nil {
		return AdvisoryDBState{}
	}
	slices.Sort(markerIDs)
	return AdvisoryDBState{
		Unmaintained: true,
		AdvisoryID:   best.ID,
		Summary:      SanitizeExternalSummary(best.Summary),
		Reference:    best.Reference,
		Published:    best.Published,
		MarkerIDs:    slices.Compact(markerIDs),
	}
}

// aliasesAreOneAdvisory reports whether rec's aliases can be read as other
// names for rec itself.
//
// Why not trust aliases unconditionally: OSV defines an alias as the same
// advisory, but upstream sometimes merges separate advisories into one alias
// set. failure's unmaintained marker lists the unsound advisory
// RUSTSEC-2019-0036 and its CVEs and GHSAs; excluding them would stop counting
// a real vulnerability. A second RustSec ID in the set is the tell. See
// ADR-0025.
func aliasesAreOneAdvisory(rec *AdvisoryRecord) bool {
	for _, alias := range rec.Aliases {
		if alias != rec.ID && strings.HasPrefix(alias, rustsecIDPrefix) {
			return false
		}
	}
	return true
}

// recordOrder is the total order the evidence winner is chosen by: the advisory
// ID first, then the fields that would otherwise differ between two records
// sharing one ID.
func recordOrder(rec *AdvisoryRecord) string {
	return rec.ID + "\x00" + rec.Published.UTC().Format(time.RFC3339Nano) + "\x00" + rec.Summary + "\x00" + rec.Reference
}

func admitsUnmaintained(rec *AdvisoryRecord, ecosystem, name, version string, now time.Time) bool {
	if rec == nil || rec.Withdrawn {
		return false
	}
	if !strings.HasPrefix(rec.ID, rustsecIDPrefix) {
		return false
	}
	// A zero Published is a missing or unparseable date, not an aged one.
	if rec.Published.IsZero() || now.Sub(rec.Published) < UnmaintainedCooldown {
		return false
	}

	matched, whole := false, true
	for i := range rec.Affected {
		af := &rec.Affected[i]
		if !affectedMatchesPackage(af, ecosystem, name) {
			continue
		}
		// A matching range cannot resolve conflicting classifications.
		if af.Informational != InformationalUnmaintained {
			return false
		}
		matched = true
		whole = whole && coversWholePackage(af)
	}
	if !matched {
		return false
	}
	if whole {
		return true
	}
	if version == "" {
		return false
	}
	for i := range rec.Affected {
		af := &rec.Affected[i]
		if !affectedMatchesPackage(af, ecosystem, name) {
			continue
		}
		for _, r := range af.Ranges {
			if r.Type == "SEMVER" && semverRangeContains(r.Events, version, false) {
				return true
			}
		}
	}
	return false
}

// affectedMatchesPackage reports whether an affected entry names the queried
// package. Ecosystem and name are compared case-insensitively: OSV echoes the
// identifiers back as filed, and a case-variant PURL must not silently miss.
func affectedMatchesPackage(af *AdvisoryAffected, ecosystem, name string) bool {
	return strings.EqualFold(strings.TrimSpace(af.Ecosystem), strings.TrimSpace(ecosystem)) &&
		strings.EqualFold(strings.TrimSpace(af.Name), strings.TrimSpace(name))
}

// coversWholePackage reports whether an affected entry claims every version of
// the package, with no upper bound of any kind.
//
// The shape is checked as a universal over every range, and anything not
// recognized is rejected. An earlier draft checked only "introduced is zero and
// there is no fixed", which admitted ring's RUSTSEC-2025-0010 — an unmaintained
// marker bounded by `fixed: 0.17.0`, i.e. a claim about 0.16.x only. The
// resulting failure mode is a missed detection, never a false one, which is the
// standard ADR-0022 set.
func coversWholePackage(af *AdvisoryAffected) bool {
	if len(af.Versions) > 0 {
		return false
	}
	if len(af.Ranges) == 0 {
		return false
	}
	for _, r := range af.Ranges {
		if r.Type != "SEMVER" {
			return false
		}
		introduced := 0
		for _, ev := range r.Events {
			if ev == (AdvisoryRangeEvent{}) {
				// An event naming nothing this code recognizes; skipping it
				// could hide a bound.
				return false
			}
			if ev.Fixed != "" || ev.LastAffected != "" || ev.Limit != "" {
				return false
			}
			if ev.Introduced != "0" && ev.Introduced != "0.0.0-0" {
				return false
			}
			introduced++
		}
		if introduced != 1 {
			return false
		}
	}
	return true
}
