package cli

import (
	"bytes"
	"encoding/csv"
	"encoding/json"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/future-architect/uzomuzo-oss/internal/domain/analysis"
	"github.com/future-architect/uzomuzo-oss/internal/domain/audit"
	"github.com/future-architect/uzomuzo-oss/internal/domain/depparser"
)

func scanNotices() []analysis.Advisory {
	return []analysis.Advisory{
		{ID: "RUSTSEC-2022-0054", Relation: analysis.AdvisoryRelationDirect, Title: "Unmaintained"},
		{ID: "GHSA-rc23-xxgq-x27g", Relation: analysis.AdvisoryRelationDirect},
		{ID: "RUSTSEC-2024-0370", Relation: analysis.AdvisoryRelationTransitive, DependencyName: "proc-macro-error@1.0.4"},
		{ID: "RUSTSEC-2020-0144", Relation: analysis.AdvisoryRelationTransitive, DependencyName: "lzw@0.10.0"},
	}
}

// TestScanMaintenanceNoticeJSON checks the complete wire shape and selected release.
func TestScanMaintenanceNoticeJSON(t *testing.T) {
	t.Parallel()
	notices := scanNotices()
	want := []map[string]any{
		{"id": "RUSTSEC-2022-0054", "relation": "DIRECT", "via": ""},
		{"id": "GHSA-rc23-xxgq-x27g", "relation": "DIRECT", "via": ""},
		{"id": "RUSTSEC-2024-0370", "relation": "TRANSITIVE", "via": "proc-macro-error@1.0.4"},
		{"id": "RUSTSEC-2020-0144", "relation": "TRANSITIVE", "via": "lzw@0.10.0"},
	}
	stable := &analysis.VersionDetail{Version: "0.4.5", MaintenanceNotices: notices, Advisories: []analysis.Advisory{{ID: "GHSA-real", CVSS3Score: 7.5}}}
	maxVersion := &analysis.VersionDetail{Version: "0.5.0", MaintenanceNotices: notices[2:3]}
	for _, tc := range []struct {
		name        string
		a           *analysis.Analysis
		want        []map[string]any
		hasAdvisory bool
	}{
		{"no analysis", nil, want[:0], false},
		{"no release", &analysis.Analysis{}, want[:0], false},
		{"no detail", &analysis.Analysis{ReleaseInfo: &analysis.ReleaseInfo{}}, want[:0], false},
		{"zero", &analysis.Analysis{ReleaseInfo: &analysis.ReleaseInfo{StableVersion: &analysis.VersionDetail{}}}, want[:0], false},
		{"direct", &analysis.Analysis{ReleaseInfo: &analysis.ReleaseInfo{StableVersion: &analysis.VersionDetail{MaintenanceNotices: notices[:1]}}}, want[:1], false},
		{"transitive max", &analysis.Analysis{ReleaseInfo: &analysis.ReleaseInfo{MaxSemverVersion: maxVersion}}, want[2:3], false},
		{"mixed stable", &analysis.Analysis{ReleaseInfo: &analysis.ReleaseInfo{StableVersion: stable, MaxSemverVersion: maxVersion}}, want, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			entries := []audit.AuditEntry{{PURL: "pkg:cargo/wee_alloc@0.4.5", Analysis: tc.a, Relation: depparser.RelationTransitive, ViaParents: []string{"parent"}}}
			var buf bytes.Buffer
			if err := renderScanJSON(&buf, entries, entries, false, nil, nil); err != nil {
				t.Fatal(err)
			}
			var out struct {
				Packages []map[string]json.RawMessage `json:"packages"`
			}
			if err := json.Unmarshal(buf.Bytes(), &out); err != nil {
				t.Fatal(err)
			}
			if len(out.Packages) != 1 {
				t.Fatalf("packages = %d", len(out.Packages))
			}
			pkg := out.Packages[0]
			var got []map[string]any
			if err := json.Unmarshal(pkg["maintenance_notices"], &got); err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Errorf("notices = %#v, want %#v", got, tc.want)
			}
			fields := map[string]string{"advisory_count": "", "direct_advisory_count": "", "transitive_advisory_count": "", "max_cvss3_score": "", "max_advisory_severity": ""}
			if tc.hasAdvisory {
				fields["advisory_count"], fields["direct_advisory_count"] = "1", "1"
				fields["max_cvss3_score"], fields["max_advisory_severity"] = "7.5", `"HIGH"`
			}
			for key, value := range fields {
				if string(pkg[key]) != value {
					t.Errorf("%s = %s, want %q", key, pkg[key], value)
				}
			}
		})
	}
}

// TestScanMaintenanceNoticeCSV checks both layouts and reuse of the row buffer.
func TestScanMaintenanceNoticeCSV(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name  string
		width int
	}{
		{"without relation", 23}, {"with relation", 25},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			notices := scanNotices()
			entries := []audit.AuditEntry{
				{Analysis: &analysis.Analysis{ReleaseInfo: &analysis.ReleaseInfo{
					StableVersion:    &analysis.VersionDetail{MaintenanceNotices: notices, Advisories: []analysis.Advisory{{ID: "GHSA-real", CVSS3Score: 7.5}}},
					MaxSemverVersion: &analysis.VersionDetail{MaintenanceNotices: notices[:1]},
				}}},
				{Analysis: &analysis.Analysis{ReleaseInfo: &analysis.ReleaseInfo{StableVersion: &analysis.VersionDetail{}}}},
				{Analysis: &analysis.Analysis{ReleaseInfo: &analysis.ReleaseInfo{MaxSemverVersion: &analysis.VersionDetail{MaintenanceNotices: notices[2:3]}}}},
				{Analysis: &analysis.Analysis{ReleaseInfo: &analysis.ReleaseInfo{}}},
				{},
			}
			if tc.width == 25 {
				entries[0].Relation = depparser.RelationDirect
			}
			var buf bytes.Buffer
			if err := renderScanCSV(&buf, entries); err != nil {
				t.Fatal(err)
			}
			rows, err := csv.NewReader(&buf).ReadAll()
			if err != nil {
				t.Fatal(err)
			}
			if len(rows) != len(entries)+1 {
				t.Fatalf("rows = %v", rows)
			}
			header := rows[0]
			if len(header) != tc.width || header[tc.width-1] != "maintenance_notice_count" {
				t.Fatalf("header = %v", header)
			}
			advisories := slices.Index(header, "advisory_count")
			if advisories < 0 {
				t.Fatal("missing advisory_count")
			}
			for i, want := range []struct{ count, real string }{{"4", "1"}, {"0", "0"}, {"1", "0"}, {"", ""}, {"", ""}} {
				row := rows[i+1]
				if row[tc.width-1] != want.count || row[advisories] != want.real {
					t.Errorf("row %d = %v, want %+v", i, row, want)
				}
			}
		})
	}
}

// TestMaintenanceNoticeSignals separates the notice line from release advisories.
func TestMaintenanceNoticeSignals(t *testing.T) {
	t.Parallel()
	notices := scanNotices()
	for _, tc := range []struct {
		name            string
		items           []analysis.Advisory
		signal, maxOnly bool
		line            string
	}{
		{"empty", nil, false, false, ""},
		{"signals only", nil, true, false, ""},
		{"direct", notices[:1], false, false, "RUSTSEC-2022-0054"},
		{"transitive", notices[2:3], false, true, "RUSTSEC-2024-0370 (via proc-macro-error@1.0.4)"},
		{"mixed", notices, true, false, "RUSTSEC-2022-0054, GHSA-rc23-xxgq-x27g, RUSTSEC-2024-0370 (via proc-macro-error@1.0.4), RUSTSEC-2020-0144 (via lzw@0.10.0)"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			vd := &analysis.VersionDetail{Version: "0.4.5", MaintenanceNotices: tc.items, Advisories: []analysis.Advisory{{ID: "GHSA-real"}}}
			ri := &analysis.ReleaseInfo{StableVersion: vd, MaxSemverVersion: &analysis.VersionDetail{Version: "0.5.0", MaintenanceNotices: notices[3:]}}
			if tc.maxOnly {
				ri.StableVersion, ri.MaxSemverVersion = nil, vd
			}
			a := &analysis.Analysis{ReleaseInfo: ri}
			if tc.signal {
				a.AxisResults = map[analysis.AssessmentAxis]*analysis.AssessmentResult{analysis.LifecycleAxis: {Signals: []analysis.Signal{{Name: analysis.SignalAdvisoryCount, Value: "1"}}}}
			}
			entry := &audit.AuditEntry{PURL: "pkg:cargo/wee_alloc@0.4.5", Analysis: a}
			var buf bytes.Buffer
			ctx := newBoxContext(&buf, entry, defaultBarWidth)
			if err := writeBoxSignals(ctx); err != nil {
				t.Fatal(err)
			}
			signals := buf.String()
			if strings.Contains(signals, "├─ Signals ") != (tc.signal || tc.line != "") || strings.Contains(signals, "│ Advisories: 1\n") != tc.signal {
				t.Errorf("signals = %q", signals)
			}
			var lines []string
			for line := range strings.Lines(signals) {
				if strings.Contains(line, "Maintenance notices:") {
					lines = append(lines, line)
				}
			}
			if tc.line == "" && len(lines) != 0 || tc.line != "" && !slices.Equal(lines, []string{"│ Maintenance notices: " + tc.line + "\n"}) {
				t.Errorf("notice lines = %q", lines)
			}
			buf.Reset()
			if err := writeBoxReleases(ctx); err != nil {
				t.Fatal(err)
			}
			if !tc.maxOnly && !strings.Contains(buf.String(), "GHSA-real") {
				t.Errorf("missing release advisory: %s", buf.String())
			}
			for _, n := range notices {
				if strings.Contains(buf.String(), n.ID) {
					t.Errorf("notice in Releases: %s", buf.String())
				}
			}
		})
	}
}

// TestMaintenanceNoticesLeaveSARIFUnchanged compares the full report for a fixed label.
func TestMaintenanceNoticesLeaveSARIFUnchanged(t *testing.T) {
	t.Parallel()
	entry := sarifTestEntry("pkg:cargo/wee_alloc@0.4.5", analysis.LabelStalled, audit.VerdictCaution)
	vd := &analysis.VersionDetail{Version: "0.4.5"}
	entry.Analysis.ReleaseInfo = &analysis.ReleaseInfo{StableVersion: vd}
	render := func() string {
		t.Helper()
		var buf bytes.Buffer
		if err := renderScanSARIF(&buf, []audit.AuditEntry{entry}, scanRenderOptions{}); err != nil {
			t.Fatal(err)
		}
		return buf.String()
	}
	before := render()
	vd.MaintenanceNotices = scanNotices()
	if after := render(); after != before || !strings.Contains(after, entry.PURL) {
		t.Errorf("unexpected SARIF report: %s", after)
	}
}
