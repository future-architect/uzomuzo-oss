package analysis

import (
	"slices"
	"strings"
)

// PartitionMaintenanceNotices separates unscored RustSec notices from a Cargo
// release's advisories. The two evidence maps contain only successful zero-v3
// detail lookups with matching active OSV answers from their respective passes.
func PartitionMaintenanceNotices(crate string, state *AdvisoryDBState, entries []Advisory, direct, transitive map[string]AdvisoryRecord) (kept, moved []Advisory) {
	// Resolve mirrors within this release before splitting, independent of list order.
	type mirrorKey struct{ dependency, id string }
	mirrors := make(map[mirrorKey]string)
	eligible := make([]bool, len(entries))
	for i, a := range entries {
		if !strings.HasPrefix(a.ID, rustsecIDPrefix) {
			continue
		}
		rec, ok := noticeEvidence(a, crate, state, direct, transitive)
		eligible[i] = ok
		unambiguous := ok && aliasesAreOneAdvisory(&rec)
		for _, alias := range rec.Aliases {
			if !strings.HasPrefix(alias, "GHSA-") {
				continue
			}
			key := mirrorKey{a.DependencyName, alias}
			previous, seen := mirrors[key]
			if !unambiguous || (seen && previous != a.ID) {
				mirrors[key] = "" // Ambiguous even if another candidate appears later.
			} else {
				mirrors[key] = a.ID
			}
		}
	}
	for i, a := range entries {
		if strings.HasPrefix(a.ID, "GHSA-") {
			if owner := mirrors[mirrorKey{a.DependencyName, a.ID}]; owner != "" {
				rec, ok := noticeEvidence(a, crate, state, direct, transitive)
				eligible[i] = ok && !slices.ContainsFunc(rec.Aliases, func(id string) bool {
					return strings.HasPrefix(id, rustsecIDPrefix) && id != owner
				})
			}
		}
		if !eligible[i] {
			kept = append(kept, a)
			continue
		}
		if a.Relation == "" {
			a.Relation = AdvisoryRelationDirect
		}
		moved = append(moved, a)
	}
	return kept, moved
}

func noticeEvidence(a Advisory, crate string, state *AdvisoryDBState, direct, transitive map[string]AdvisoryRecord) (AdvisoryRecord, bool) {
	target := crate
	records := direct
	switch a.Relation {
	case "", AdvisoryRelationDirect:
		if a.DependencyName != "" {
			return AdvisoryRecord{}, false
		}
		if !matchesMaintenanceMark(state, a.ID) {
			return direct[a.ID], false
		}
	case AdvisoryRelationTransitive:
		name, version, ok := strings.Cut(a.DependencyName, "@")
		if !ok || name == "" || version == "" || strings.Contains(version, "@") {
			return AdvisoryRecord{}, false
		}
		target, records = name, transitive
	default:
		return AdvisoryRecord{}, false
	}
	rec := records[a.ID]
	if crate == "" || !strings.EqualFold(rec.ID, a.ID) || rec.Withdrawn || !rec.NoSeverityEntries || rec.CVSS4Known || a.CVSS3Score != 0 || a.CVSS4Known || a.CVSS4LookupFailed {
		return rec, false
	}
	// A mirror may omit RustSec's classification. Its listed RustSec owner
	// must independently supply that classification for the same target.
	mirror := strings.HasPrefix(a.ID, "GHSA-")
	matched := false
	for i := range rec.Affected {
		af := &rec.Affected[i]
		if !affectedMatchesPackage(af, "crates.io", target) {
			continue
		}
		if af.Informational != InformationalUnmaintained && (!mirror || af.Informational != "") {
			return rec, false
		}
		matched = true
	}
	return rec, matched || (mirror && len(rec.Affected) == 0)
}

func matchesMaintenanceMark(state *AdvisoryDBState, id string) bool {
	if state == nil || !state.Unmaintained || id == "" {
		return false
	}
	return strings.EqualFold(id, state.AdvisoryID) || slices.ContainsFunc(state.MarkerIDs, func(marker string) bool { return strings.EqualFold(marker, id) })
}
