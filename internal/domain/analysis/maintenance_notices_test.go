package analysis

import (
	"slices"
	"testing"
	"time"
)

const rustNotice = "RUSTSEC-2022-0054"
const mirrorNotice = "GHSA-rc23-xxgq-x27g"

func noticeRecord() AdvisoryRecord {
	return AdvisoryRecord{ID: rustNotice, Aliases: []string{mirrorNotice}, NoSeverityEntries: true,
		Affected: []AdvisoryAffected{{Name: "wee_alloc", Ecosystem: "crates.io", Informational: "unmaintained"}}}
}

func noticeEntry(id, relation string) Advisory {
	a := Advisory{ID: id, Relation: relation}
	if relation == AdvisoryRelationTransitive {
		a.DependencyName = "wee_alloc@0.4.5"
	}
	return a
}

func noticeMark() *AdvisoryDBState {
	return &AdvisoryDBState{Unmaintained: true, AdvisoryID: rustNotice, MarkerIDs: []string{mirrorNotice}}
}

// TestPartitionMaintenanceNotices checks score, identity and classification guards.
func TestPartitionMaintenanceNotices(t *testing.T) {
	t.Parallel()
	for _, rel := range []string{"", AdvisoryRelationDirect, AdvisoryRelationTransitive} {
		for _, tc := range []struct {
			name string
			edit func(*Advisory, *AdvisoryRecord)
			move bool
		}{
			{"eligible", nil, true},
			{"fresh", func(_ *Advisory, r *AdvisoryRecord) { r.Published = unmaintainedNow }, true},
			{"v3", func(a *Advisory, _ *AdvisoryRecord) { a.CVSS3Score = 9.8 }, false},
			{"v4", func(a *Advisory, _ *AdvisoryRecord) { a.CVSS4Score = 8; a.CVSS4Known = true }, false},
			{"v4 zero", func(a *Advisory, _ *AdvisoryRecord) { a.CVSS4Known = true }, false},
			{"failed", func(a *Advisory, _ *AdvisoryRecord) { a.CVSS4LookupFailed = true }, false},
			{"withdrawn", func(_ *Advisory, r *AdvisoryRecord) { r.Withdrawn = true }, false},
			{"mismatched ID", func(_ *Advisory, r *AdvisoryRecord) { r.ID = "RUSTSEC-other" }, false},
			{"unsound", func(_ *Advisory, r *AdvisoryRecord) { r.Affected[0].Informational = "unsound" }, false},
			{"notice", func(_ *Advisory, r *AdvisoryRecord) { r.Affected[0].Informational = "notice" }, false},
			{"no affected entries", func(_ *Advisory, r *AdvisoryRecord) { r.Affected = nil }, false},
			{"no classification", func(a *Advisory, r *AdvisoryRecord) { a.Title = "unmaintained"; r.Affected[0].Informational = "" }, false},
			{"wrong ecosystem", func(_ *Advisory, r *AdvisoryRecord) { r.Affected[0].Ecosystem = "npm" }, false},
			{"wrong crate", func(_ *Advisory, r *AdvisoryRecord) { r.Affected[0].Name = "another" }, false},
			{"conflict", func(_ *Advisory, r *AdvisoryRecord) {
				r.Affected = append(r.Affected, AdvisoryAffected{Name: "wee_alloc", Ecosystem: "crates.io", Informational: "unsound"})
			}, false},
			{"other package", func(_ *Advisory, r *AdvisoryRecord) {
				r.Affected = append(r.Affected, AdvisoryAffected{Name: "other", Ecosystem: "crates.io", Informational: "unsound"})
			}, true},
		} {
			t.Run("relation="+rel+"/"+tc.name, func(t *testing.T) {
				t.Parallel()
				a, r := noticeEntry(rustNotice, rel), noticeRecord()
				if tc.edit != nil {
					tc.edit(&a, &r)
				}
				facts := map[string]AdvisoryRecord{a.ID: r}
				input := []Advisory{{ID: "first"}, a, {ID: "last"}}
				kept, moved := PartitionMaintenanceNotices("wee_alloc", noticeMark(), input, facts, facts)
				if tc.move {
					if !slices.Equal(kept, []Advisory{{ID: "first"}, {ID: "last"}}) || input[1] != a {
						t.Fatalf("kept=%v input=%v", kept, input)
					}
					if a.Relation == "" {
						a.Relation = AdvisoryRelationDirect
					}
					if !slices.Equal(moved, []Advisory{a}) {
						t.Fatalf("moved=%v", moved)
					}
				} else if !slices.Equal(input, kept) || len(moved) != 0 {
					t.Fatalf("kept=%v moved=%v", kept, moved)
				}
			})
		}
	}
}

// TestMaintenanceNoticeMarkBoundary checks the complete own-marker decision through assessment.
func TestMaintenanceNoticeMarkBoundary(t *testing.T) {
	t.Parallel()
	const id = "RUSTSEC-2020-0144"
	const residual = "Unmaintained, unpatched vulnerabilities"
	const marked = "Flagged unmaintained by RUSTSEC-2020-0144"
	now := unmaintainedNow
	old := now.AddDate(-3, 0, 0)
	cutoff := now.Add(-14 * 24 * time.Hour)
	for _, relation := range []string{"", AdvisoryRelationDirect} {
		for _, tc := range []struct {
			name       string
			published  time.Time
			kind       string
			keep, move int
			label      MaintenanceStatus
			reason     string
		}{
			{"before", cutoff.Add(time.Nanosecond), "range", 1, 0, LabelEOLEffective, residual},
			{"at", cutoff, "range", 0, 1, LabelStalled, marked},
			{"whole before", cutoff.Add(time.Nanosecond), "whole", 1, 0, LabelEOLEffective, residual},
			{"whole at", cutoff, "whole", 0, 1, LabelStalled, marked},
			{"empty answer", old, "empty", 1, 0, LabelEOLEffective, residual},
			{"missing date", time.Time{}, "range", 1, 0, LabelEOLEffective, residual},
			{"invalid range", old, "bad", 1, 0, LabelEOLEffective, residual},
			{"versions only", old, "versions", 1, 0, LabelEOLEffective, residual},
			{"query failed", old, "failed", 1, 0, LabelEOLEffective, residual},
		} {
			t.Run("relation="+relation+"/"+tc.name, func(t *testing.T) {
				t.Parallel()
				vd := &VersionDetail{Version: "0.10.0", PublishedAt: old, Advisories: []Advisory{{ID: id, Relation: relation}}}
				a := &Analysis{ReleaseInfo: &ReleaseInfo{StableVersion: vd}, RepoState: &RepoState{LatestHumanCommit: &old, DaysSinceLastCommit: 1000, CommitStats: &CommitStats{}}}
				af := AdvisoryAffected{Name: "lzw", Ecosystem: "crates.io", Informational: "unmaintained"}
				facts := map[string]AdvisoryRecord{id: {ID: id, NoSeverityEntries: true, Affected: []AdvisoryAffected{af}}}
				af.Ranges = []AdvisoryRange{{Type: "SEMVER", Events: []AdvisoryRangeEvent{{Introduced: "0"}, {Fixed: "0.10.1-0"}}}}
				switch tc.kind {
				case "whole":
					af.Ranges[0].Events = af.Ranges[0].Events[:1]
				case "bad":
					af.Ranges[0].Events[1].Fixed = "invalid"
				case "versions":
					af.Ranges = nil
					af.Versions = []string{vd.Version}
				}
				records := []AdvisoryRecord{{ID: id, Published: tc.published, Affected: []AdvisoryAffected{af}}}
				if tc.kind == "empty" {
					records = nil
				}
				if tc.kind != "failed" {
					state := ClassifyUnmaintainedForRelease(records, "crates.io", "lzw", now, a.ReleaseInfo)
					a.AdvisoryDBState = &state
				}
				kept, moved := PartitionMaintenanceNotices("lzw", a.AdvisoryDBState, vd.Advisories, facts, nil)
				vd.Advisories = kept
				got, err := NewLifecycleAssessorService().Assess(t.Context(), AssessmentInput{Analysis: a, Now: now})
				if err != nil || got == nil {
					t.Fatalf("assessment=%v err=%v", got, err)
				}
				if len(kept) != tc.keep || len(moved) != tc.move || got.Label != string(tc.label) || got.Reason != tc.reason {
					t.Fatalf("kept=%v moved=%v label=%s reason=%q", kept, moved, got.Label, got.Reason)
				}
			})
		}
	}
}

// TestMaintenanceNoticeMirrors requires independent evidence for each listed identity.
func TestMaintenanceNoticeMirrors(t *testing.T) {
	t.Parallel()
	for _, rel := range []string{AdvisoryRelationDirect, AdvisoryRelationTransitive} {
		for _, tc := range []struct {
			name     string
			edit     func(*Advisory, *AdvisoryRecord)
			eligible bool
		}{
			{"absent severity", nil, true}, {"null severity", nil, true}, {"empty severity", nil, true},
			{"nested null", nil, true}, {"nested empty", nil, true},
			{"v3", func(a *Advisory, _ *AdvisoryRecord) { a.CVSS3Score = 9.8 }, false},
			{"v4", func(a *Advisory, _ *AdvisoryRecord) { a.CVSS4Known = true; a.CVSS4Score = 9.8 }, false},
			{"known zero", func(a *Advisory, _ *AdvisoryRecord) { a.CVSS4Known = true }, false},
			{"failed lookup", func(a *Advisory, _ *AdvisoryRecord) { a.CVSS4LookupFailed = true }, false},
			{"missing detail", func(_ *Advisory, r *AdvisoryRecord) { *r = AdvisoryRecord{} }, false},
			{"duplicate severity", nil, false}, {"variant severity", nil, false}, {"wrong type", nil, false}, {"invalid element", nil, false},
			{"two v4", nil, false}, {"malformed v4", nil, false}, {"only v3", nil, false},
			{"affected v3", nil, false}, {"affected cvss", nil, false}, {"malformed affected severity", nil, false},
			{"duplicate nested", nil, false}, {"variant nested", nil, false}, {"cvss array", nil, false},
		} {
			for _, id := range []string{rustNotice, mirrorNotice} {
				t.Run(rel+"/"+tc.name+"/"+id, func(t *testing.T) {
					t.Parallel()
					other := rustNotice
					if id == rustNotice {
						other = mirrorNotice
					}
					a, b := noticeEntry(id, rel), noticeEntry(other, rel)
					facts := map[string]AdvisoryRecord{rustNotice: noticeRecord(), mirrorNotice: {ID: mirrorNotice, NoSeverityEntries: true, Aliases: []string{rustNotice}}}
					r := facts[id]
					if tc.edit != nil {
						tc.edit(&a, &r)
					} else {
						r.NoSeverityEntries = tc.eligible
					}
					facts[id] = r
					if id == rustNotice {
						kept, moved := PartitionMaintenanceNotices("wee_alloc", noticeMark(), []Advisory{a}, facts, facts)
						if (len(moved) == 1) != tc.eligible || len(kept)+len(moved) != 1 {
							t.Fatalf("single entry: kept=%v moved=%v", kept, moved)
						}
					}
					kept, moved := PartitionMaintenanceNotices("wee_alloc", noticeMark(), []Advisory{a, b}, facts, facts)
					switch {
					case tc.eligible:
						if len(kept) != 0 || !slices.Equal(moved, []Advisory{a, b}) {
							t.Fatalf("kept=%v moved=%v", kept, moved)
						}
					case id == rustNotice:
						if !slices.Equal(kept, []Advisory{a, b}) || len(moved) != 0 {
							t.Fatalf("kept=%v moved=%v", kept, moved)
						}
					default:
						if !slices.Equal(kept, []Advisory{a}) || !slices.Equal(moved, []Advisory{b}) {
							t.Fatalf("kept=%v moved=%v", kept, moved)
						}
					}
				})
			}
		}
	}
}

// TestMaintenanceNoticeMirrorClassification checks what a GHSA may omit about the affected crate.
func TestMaintenanceNoticeMirrorClassification(t *testing.T) {
	t.Parallel()
	for _, rel := range []string{AdvisoryRelationDirect, AdvisoryRelationTransitive} {
		rust, mirror := noticeEntry(rustNotice, rel), noticeEntry(mirrorNotice, rel)
		for _, tc := range []struct {
			name, crate, informational string
			kept, moved                []Advisory
		}{
			{"omitted", "wee_alloc", "", nil, []Advisory{rust, mirror}},
			{"unsound", "wee_alloc", "unsound", []Advisory{mirror}, []Advisory{rust}},
			{"other crate", "other", "", []Advisory{mirror}, []Advisory{rust}},
		} {
			t.Run(rel+"/"+tc.name, func(t *testing.T) {
				t.Parallel()
				facts := map[string]AdvisoryRecord{
					rustNotice: noticeRecord(),
					mirrorNotice: {
						ID: mirrorNotice, NoSeverityEntries: true, Aliases: []string{rustNotice},
						Affected: []AdvisoryAffected{{Ecosystem: "crates.io", Name: tc.crate, Informational: tc.informational}},
					},
				}
				kept, moved := PartitionMaintenanceNotices("wee_alloc", noticeMark(), []Advisory{rust, mirror}, facts, facts)
				if !slices.Equal(kept, tc.kept) || !slices.Equal(moved, tc.moved) {
					t.Fatalf("kept=%v moved=%v, want kept=%v moved=%v", kept, moved, tc.kept, tc.moved)
				}
			})
		}
	}
}

// TestMaintenanceNoticeIdentity keeps aliases local to the release, relation and dependency.
func TestMaintenanceNoticeIdentity(t *testing.T) {
	t.Parallel()
	rust := noticeEntry(rustNotice, AdvisoryRelationDirect)
	mirror := noticeEntry(mirrorNotice, AdvisoryRelationDirect)
	dep := noticeEntry(rustNotice, AdvisoryRelationTransitive)
	depAlias := noticeEntry(mirrorNotice, AdvisoryRelationTransitive)
	otherVersion := depAlias
	otherVersion.DependencyName = "wee_alloc@0.4.4"
	otherCrate := depAlias
	otherCrate.DependencyName = "other@0.4.5"
	badDep := dep
	badDep.DependencyName = "wee_alloc"
	second := noticeEntry("RUSTSEC-other", AdvisoryRelationDirect)
	mark := noticeMark()
	mark.MarkerIDs = append(mark.MarkerIDs, second.ID)
	for _, tc := range []struct {
		name                 string
		state                *AdvisoryDBState
		entries, kept, moved []Advisory
	}{
		{"evidence only", flagged(rustNotice, ""), []Advisory{rust}, nil, []Advisory{rust}},
		{"second marker", &AdvisoryDBState{Unmaintained: true, AdvisoryID: second.ID, MarkerIDs: []string{"rustsec-2022-0054"}}, []Advisory{rust}, nil, []Advisory{rust}},
		{"unrelated", flagged(second.ID, ""), []Advisory{rust}, []Advisory{rust}, nil},
		{"unmarked", nil, []Advisory{rust, depAlias}, []Advisory{rust, depAlias}, nil},
		{"different relation", mark, []Advisory{rust, depAlias}, []Advisory{depAlias}, []Advisory{rust}},
		{"other version", nil, []Advisory{dep, otherVersion}, []Advisory{otherVersion}, []Advisory{dep}},
		{"other crate", nil, []Advisory{dep, otherCrate}, []Advisory{otherCrate}, []Advisory{dep}},
		{"malformed dependency", nil, []Advisory{badDep}, []Advisory{badDep}, nil},
		{"mirror alone", mark, []Advisory{mirror}, []Advisory{mirror}, nil},
		{"competing owners", mark, []Advisory{rust, second, mirror}, []Advisory{mirror}, []Advisory{rust, second}},
		{"unmarked competitor", noticeMark(), []Advisory{second, rust, mirror}, []Advisory{second, mirror}, []Advisory{rust}},
		{"mixed RustSec aliases", mark, []Advisory{rust, mirror}, []Advisory{mirror}, []Advisory{rust}},
		{"conflicting mirror", mark, []Advisory{mirror, rust}, []Advisory{mirror}, []Advisory{rust}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			r, s := noticeRecord(), noticeRecord()
			s.ID = second.ID
			g := AdvisoryRecord{ID: mirrorNotice, NoSeverityEntries: true, Aliases: []string{rustNotice}}
			if tc.name == "mixed RustSec aliases" {
				r.Aliases = append(r.Aliases, "RUSTSEC-2019-0036", "CVE-2019-25010")
			}
			if tc.name == "conflicting mirror" {
				g.Aliases = append(g.Aliases, second.ID)
			}
			facts := map[string]AdvisoryRecord{r.ID: r, g.ID: g, s.ID: s}
			kept, moved := PartitionMaintenanceNotices("wee_alloc", tc.state, tc.entries, facts, facts)
			if !slices.Equal(kept, tc.kept) || !slices.Equal(moved, tc.moved) {
				t.Fatalf("kept=%v moved=%v", kept, moved)
			}
		})
	}
}
