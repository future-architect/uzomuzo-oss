package cli

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/future-architect/uzomuzo-oss/internal/domain/analysis"
	"github.com/future-architect/uzomuzo-oss/internal/domain/audit"
)

// TestExistenceOnErrorEntryJSONOnly pins that an error entry (deps.dev did not
// find the package) still carries existence in JSON, and that table and CSV
// output ignore it (ADR-0042).
func TestExistenceOnErrorEntryJSONOnly(t *testing.T) {
	entry := audit.AuditEntry{PURL: "pkg:pypi/reqeusts", Verdict: audit.VerdictReview, ErrorMsg: "package not found in deps.dev: pkg:pypi/reqeusts",
		Analysis: &analysis.Analysis{Existence: &analysis.Existence{Status: analysis.ExistenceNotFound, Source: analysis.ExistenceSourcePyPI}}}
	var output bytes.Buffer
	if err := renderScanJSON(&output, []audit.AuditEntry{entry}, []audit.AuditEntry{entry}, false, nil, nil); err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Packages []struct {
			Verdict   string                     `json:"verdict"`
			Error     string                     `json:"error"`
			Existence map[string]json.RawMessage `json:"existence"`
		} `json:"packages"`
	}
	if err := json.Unmarshal(output.Bytes(), &doc); err != nil {
		t.Fatal(err)
	}
	if len(doc.Packages) != 1 {
		t.Fatalf("packages: %s", output.String())
	}
	got := doc.Packages[0]
	if got.Verdict != "review" || got.Error == "" || len(got.Existence) != 2 ||
		string(got.Existence["status"]) != `"not_found"` || string(got.Existence["source"]) != `"pypi.org"` {
		t.Fatalf("entry: %s", output.String())
	}

	var table, csv bytes.Buffer
	if err := renderScanTable(&table, []audit.AuditEntry{entry}, []audit.AuditEntry{entry}, false, nil); err != nil {
		t.Fatal(err)
	}
	if err := renderScanCSV(&csv, []audit.AuditEntry{entry}); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(table.String(), "not_found") || strings.Contains(csv.String(), "not_found") || strings.Contains(csv.String(), "existence") {
		t.Fatalf("table or CSV changed: %s / %s", table.String(), csv.String())
	}
}

// TestExistenceAbsentWhenNil pins that no existence key is written for an
// analysis without a lookup (any ecosystem other than npm or PyPI).
func TestExistenceAbsentWhenNil(t *testing.T) {
	entry := audit.AuditEntry{PURL: "pkg:maven/org.example/lib@1.0", Verdict: audit.VerdictOK, Analysis: &analysis.Analysis{}}
	var output bytes.Buffer
	if err := renderScanJSON(&output, []audit.AuditEntry{entry}, []audit.AuditEntry{entry}, false, nil, nil); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(output.String(), "existence") {
		t.Fatalf("unexpected existence: %s", output.String())
	}
}
