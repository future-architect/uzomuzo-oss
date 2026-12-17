package cli

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/future-architect/uzomuzo-oss/internal/domain/analysis"
	"github.com/future-architect/uzomuzo-oss/internal/domain/audit"
)

// TestPackageAgeJSONOnly pins the package_age JSON object, including the
// always-present empty source_repo, and that table and CSV output ignore it.
func TestPackageAgeJSONOnly(t *testing.T) {
	first := time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC)
	entry := audit.AuditEntry{PURL: "pkg:npm/argent-cloud", Verdict: audit.VerdictOK, Analysis: &analysis.Analysis{
		PackageAge: &analysis.PackageAge{FirstPublished: first, Days: 3, VersionCount: 1, NewPackage: true},
	}}
	var output bytes.Buffer
	if err := renderScanJSON(&output, []audit.AuditEntry{entry}, []audit.AuditEntry{entry}, false, nil, nil); err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Packages []struct {
			PackageAge map[string]json.RawMessage `json:"package_age"`
		} `json:"packages"`
	}
	if err := json.Unmarshal(output.Bytes(), &doc); err != nil {
		t.Fatal(err)
	}
	if len(doc.Packages) != 1 {
		t.Fatalf("packages: %s", output.String())
	}
	got := doc.Packages[0].PackageAge
	want := map[string]string{
		"first_published": `"2026-12-14T10:00:00Z"`,
		"days":            "3",
		"version_count":   "1",
		"source_repo":     `""`,
		"new_package":     "true",
	}
	if len(got) != len(want) {
		t.Fatalf("package_age: %s", output.String())
	}
	for k, v := range want {
		if string(got[k]) != v {
			t.Errorf("package_age.%s = %s, want %s", k, got[k], v)
		}
	}

	var table, csv bytes.Buffer
	if err := renderScanTable(&table, []audit.AuditEntry{entry}, []audit.AuditEntry{entry}, false, nil); err != nil {
		t.Fatal(err)
	}
	if err := renderScanCSV(&csv, []audit.AuditEntry{entry}); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(table.String(), "package_age") || strings.Contains(csv.String(), "package_age") {
		t.Fatalf("table or CSV changed: %s / %s", table.String(), csv.String())
	}
}

// TestPackageAgeOnErrorEntry pins that an entry deps.dev did not find still
// carries package_age, the usual state of a just-registered name.
func TestPackageAgeOnErrorEntry(t *testing.T) {
	first := time.Date(2026, 12, 17, 9, 0, 0, 0, time.UTC)
	entry := audit.AuditEntry{PURL: "pkg:npm/brand-new", Verdict: audit.VerdictReview, ErrorMsg: "package not found in deps.dev: pkg:npm/brand-new",
		Analysis: &analysis.Analysis{PackageAge: &analysis.PackageAge{FirstPublished: first, VersionCount: 1, NewPackage: true}}}
	var output bytes.Buffer
	if err := renderScanJSON(&output, []audit.AuditEntry{entry}, []audit.AuditEntry{entry}, false, nil, nil); err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Packages []struct {
			Error      string `json:"error"`
			PackageAge *struct {
				NewPackage bool `json:"new_package"`
			} `json:"package_age"`
		} `json:"packages"`
	}
	if err := json.Unmarshal(output.Bytes(), &doc); err != nil {
		t.Fatal(err)
	}
	if len(doc.Packages) != 1 || doc.Packages[0].Error == "" || doc.Packages[0].PackageAge == nil || !doc.Packages[0].PackageAge.NewPackage {
		t.Fatalf("error entry: %s", output.String())
	}
}

// TestPackageAgeAbsentWhenNil pins that no package_age key is written when
// the marker was not evaluated.
func TestPackageAgeAbsentWhenNil(t *testing.T) {
	entry := audit.AuditEntry{PURL: "pkg:npm/sample@1.0.0", Verdict: audit.VerdictOK, Analysis: &analysis.Analysis{}}
	var output bytes.Buffer
	if err := renderScanJSON(&output, []audit.AuditEntry{entry}, []audit.AuditEntry{entry}, false, nil, nil); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(output.String(), "package_age") {
		t.Fatalf("unexpected package_age: %s", output.String())
	}
}
