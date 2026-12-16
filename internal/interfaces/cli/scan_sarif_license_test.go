package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"reflect"
	"testing"

	"github.com/future-architect/uzomuzo-oss/internal/domain/analysis"
	"github.com/future-architect/uzomuzo-oss/internal/domain/audit"
	"github.com/future-architect/uzomuzo-oss/internal/domain/depparser"
	"github.com/future-architect/uzomuzo-oss/internal/domain/scan"
)

// sarifGoldenEntries returns the fixture rendered into testdata/scan_sarif.golden.json.
func sarifGoldenEntries() []audit.AuditEntry {
	entries := []audit.AuditEntry{
		{PURL: "pkg:npm/missing@1", Verdict: audit.VerdictReview, ErrorMsg: "lookup failed"},
		sarifTestEntry("pkg:npm/archived@1", analysis.LabelStalled, audit.VerdictReplace),
		sarifTestEntry("pkg:npm/stalled@1", analysis.LabelStalled, audit.VerdictCaution),
		sarifTestEntry("pkg:npm/legacy@1", analysis.LabelLegacySafe, audit.VerdictOK),
		sarifTestEntry("pkg:npm/disabled@1", analysis.LabelActive, audit.VerdictOK),
		sarifTestEntry("pkg:npm/healthy@1", analysis.LabelActive, audit.VerdictOK),
	}
	entries[1].Analysis.RepoState = &analysis.RepoState{IsArchived: true}
	entries[1].Locations = []depparser.SourceLocation{{Line: 3}, {Line: 8}}
	entries[1].Analysis.EOL.Successor = "pkg:npm/successor"
	entries[2].Locations = []depparser.SourceLocation{{Line: 5}}
	entries[4].Analysis.RepoState = &analysis.RepoState{IsDisabled: true}
	return entries
}

// TestSARIFWithoutDenyListMatchesGolden pins that a policy built through the
// --deny-licenses path with no usable entries renders the same bytes as the
// golden file written before --deny-licenses existed: no extra rule, and no
// shifted ruleIndex.
func TestSARIFWithoutDenyListMatchesGolden(t *testing.T) {
	want, err := os.ReadFile("testdata/scan_sarif.golden.json")
	if err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct {
		name string
		deny []string
	}{
		{name: "nil deny list", deny: nil},
		{name: "blank deny items", deny: []string{"", " "}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			policy, err := scan.ParseFailPolicyWithDeny("legacy-safe,disabled", tt.deny)
			if err != nil {
				t.Fatal(err)
			}
			entries := sarifGoldenEntries()
			entries[5].Analysis.RequestedVersionLicense = analysis.ResolvedLicense{Expression: "GPL-3.0-only"}
			var buf bytes.Buffer
			if err := renderScanSARIF(&buf, entries, scanRenderOptions{Policy: policy, ArtifactURI: "./go.mod", ToolVersion: "1.2.3"}); err != nil {
				t.Fatal(err)
			}
			if buf.String() != string(want) {
				t.Fatalf("SARIF differs from golden:\n%s", buf.String())
			}
		})
	}
}

// licenseDeniedEntries covers the three ways a denied license meets the
// lifecycle result: an ok entry (no lifecycle result), a caution entry (its
// lifecycle result stays a note), and an entry also matched by --fail-on.
func licenseDeniedEntries() []audit.AuditEntry {
	withLicense := func(purl string, label analysis.MaintenanceStatus, verdict audit.Verdict, expr string) audit.AuditEntry {
		e := sarifTestEntry(purl, label, verdict)
		e.Analysis.RequestedVersionLicense = analysis.ResolvedLicense{Expression: expr}
		e.Locations = []depparser.SourceLocation{{Line: 4}}
		return e
	}
	return []audit.AuditEntry{
		withLicense("pkg:pypi/okgpl@1.0.0", analysis.LabelActive, audit.VerdictOK, "AGPL-3.0"),
		withLicense("pkg:pypi/stalledgpl@1.0.0", analysis.LabelStalled, audit.VerdictCaution, "GPL-3.0-only"),
		withLicense("pkg:pypi/legacygpl@1.0.0", analysis.LabelLegacySafe, audit.VerdictOK, "MIT AND GPL-3.0-only"),
		withLicense("pkg:pypi/choice@1.0.0", analysis.LabelActive, audit.VerdictOK, "MIT OR GPL-3.0-only"),
	}
}

func TestSARIFLicenseDenied(t *testing.T) {
	policy, err := scan.ParseFailPolicyWithDeny("legacy-safe", []string{"GPL-3.0-only", "AGPL-3.0-only"})
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	if err := renderScanSARIF(&buf, licenseDeniedEntries(), scanRenderOptions{Policy: policy, ArtifactURI: "requirements.txt", ToolVersion: "1.2.3"}); err != nil {
		t.Fatal(err)
	}
	var log sarifLog
	if err := json.Unmarshal(buf.Bytes(), &log); err != nil {
		t.Fatal(err)
	}

	t.Run("rule appended after the existing rules", func(t *testing.T) {
		rules := log.Runs[0].Tool.Driver.Rules
		base := sarifRules()
		if !reflect.DeepEqual(rules[:len(base)], base) {
			t.Fatalf("existing rules changed: %+v", rules[:len(base)])
		}
		if len(rules) != len(base)+1 || rules[len(base)].ID != "uzomuzo/license-denied" {
			t.Fatalf("rules = %+v, want existing rules plus uzomuzo/license-denied", rules)
		}
	})

	t.Run("results", func(t *testing.T) {
		type got struct{ rule, level, message string }
		var results []got
		for _, r := range log.Runs[0].Results {
			if log.Runs[0].Tool.Driver.Rules[r.RuleIndex].ID != r.RuleID {
				t.Fatalf("ruleIndex %d does not point at %s", r.RuleIndex, r.RuleID)
			}
			if len(r.Locations) != 1 || r.Locations[0].PhysicalLocation.Region == nil || r.Locations[0].PhysicalLocation.Region.StartLine != 4 {
				t.Fatalf("locations = %+v", r.Locations)
			}
			results = append(results, got{r.RuleID, r.Level, r.Message.Text})
		}
		want := []got{
			{"uzomuzo/license-denied", "error", "pkg:pypi/okgpl@1.0.0: license AGPL-3.0 is denied by --deny-licenses"},
			{"uzomuzo/stalled", "note", "pkg:pypi/stalledgpl@1.0.0: Stalled — Fixture evidence"},
			{"uzomuzo/license-denied", "error", "pkg:pypi/stalledgpl@1.0.0: license GPL-3.0-only is denied by --deny-licenses"},
			{"uzomuzo/legacy-safe", "error", "pkg:pypi/legacygpl@1.0.0: Legacy-Safe — Fixture evidence"},
			{"uzomuzo/license-denied", "error", "pkg:pypi/legacygpl@1.0.0: license MIT AND GPL-3.0-only is denied by --deny-licenses"},
		}
		if !reflect.DeepEqual(results, want) {
			t.Fatalf("results =\n%+v\nwant\n%+v", results, want)
		}
	})

	t.Run("golden", func(t *testing.T) {
		want, err := os.ReadFile("testdata/scan_sarif_license_denied.golden.json")
		if err != nil {
			t.Fatal(err)
		}
		if buf.String() != string(want) {
			t.Fatalf("SARIF differs from golden:\n%s", buf.String())
		}
	})
}

// TestSARIFLicenseDeniedFingerprintIgnoresVersion pins that the license
// result keeps one identity across version bumps, like the lifecycle result.
func TestSARIFLicenseDeniedFingerprintIgnoresVersion(t *testing.T) {
	policy, err := scan.ParseFailPolicyWithDeny("", []string{"GPL-3.0-only"})
	if err != nil {
		t.Fatal(err)
	}
	var prints []string
	for _, p := range []string{"pkg:npm/a@1.0.0", "pkg:npm/a@2.0.0"} {
		e := sarifTestEntry(p, analysis.LabelActive, audit.VerdictOK)
		e.Analysis.RequestedVersionLicense = analysis.ResolvedLicense{Expression: "GPL-3.0-only"}
		var buf bytes.Buffer
		if err := renderScanSARIF(&buf, []audit.AuditEntry{e}, scanRenderOptions{Policy: policy}); err != nil {
			t.Fatal(err)
		}
		var log sarifLog
		if err := json.Unmarshal(buf.Bytes(), &log); err != nil {
			t.Fatal(err)
		}
		if len(log.Runs[0].Results) != 1 {
			t.Fatalf("results = %+v", log.Runs[0].Results)
		}
		prints = append(prints, log.Runs[0].Results[0].PartialFingerprints["uzomuzoFinding/v1"])
	}
	if prints[0] == "" || prints[0] != prints[1] {
		t.Fatalf("fingerprints = %v", prints)
	}
}

// TestSARIFLicenseDenyMaliciousOnly pins the one exception to "the lifecycle
// result keeps its level": with only a deny list, a malicious version whose
// license is allowed is still reported as an error under uzomuzo/malicious,
// with no license-denied result.
func TestSARIFLicenseDenyMaliciousOnly(t *testing.T) {
	policy, err := scan.ParseFailPolicyWithDeny("", []string{"GPL-3.0-only"})
	if err != nil {
		t.Fatal(err)
	}
	e := sarifTestEntry("pkg:npm/example@1.0.0", analysis.LabelActive, audit.VerdictReplace)
	e.Analysis.RequestedVersionLicense = analysis.ResolvedLicense{Expression: "MIT"}
	e.Analysis.MaliciousState = &analysis.MaliciousState{Status: analysis.MaliciousStatusFlagged}
	entries := []audit.AuditEntry{e}
	if !policy.Evaluate(entries) {
		t.Fatal("policy must fail on a malicious version when a deny list is set")
	}
	var buf bytes.Buffer
	if err := renderScanSARIF(&buf, entries, scanRenderOptions{Policy: policy}); err != nil {
		t.Fatal(err)
	}
	var log sarifLog
	if err := json.Unmarshal(buf.Bytes(), &log); err != nil {
		t.Fatal(err)
	}
	type got struct{ rule, level string }
	var results []got
	for _, r := range log.Runs[0].Results {
		results = append(results, got{r.RuleID, r.Level})
	}
	if want := []got{{"uzomuzo/malicious", "error"}}; !reflect.DeepEqual(results, want) {
		t.Fatalf("results = %+v, want %+v", results, want)
	}
}
