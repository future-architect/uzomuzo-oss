package cli

import (
	"bytes"
	"testing"

	"github.com/future-architect/uzomuzo-oss/internal/domain/analysis"
	"github.com/future-architect/uzomuzo-oss/internal/domain/audit"
	domainscan "github.com/future-architect/uzomuzo-oss/internal/domain/scan"
)

func TestWriteLicenseDeniedNotice(t *testing.T) {
	mk := func(purl, expr string) audit.AuditEntry {
		return audit.AuditEntry{PURL: purl, Analysis: &analysis.Analysis{RequestedVersionLicense: analysis.ResolvedLicense{Expression: expr}}}
	}
	entries := []audit.AuditEntry{
		mk("pkg:npm/a@1.0.0", "GPL-3.0-only"),
		mk("pkg:npm/b@1.0.0", "MIT"),
		mk("pkg:npm/c@1.0.0", "AGPL-3.0-only"),
	}
	tests := []struct {
		name string
		deny []string
		want string
	}{
		{name: "denied entries are listed in order", deny: []string{"GPL-3.0-only", "AGPL-3.0-only"}, want: "license-denied: pkg:npm/a@1.0.0 (GPL-3.0-only)\nlicense-denied: pkg:npm/c@1.0.0 (AGPL-3.0-only)\n"},
		{name: "no deny list prints nothing", deny: nil, want: ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p, err := domainscan.ParseFailPolicyWithDeny("", tt.deny)
			if err != nil {
				t.Fatal(err)
			}
			var buf bytes.Buffer
			writeLicenseDeniedNotice(&buf, entries, p)
			if got := buf.String(); got != tt.want {
				t.Errorf("output = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestWriteLicenseUncheckedNotice(t *testing.T) {
	withLicense := func(expr string) audit.AuditEntry {
		return audit.AuditEntry{PURL: "pkg:npm/x", Analysis: &analysis.Analysis{RequestedVersionLicense: analysis.ResolvedLicense{Expression: expr}}}
	}
	versionless := audit.AuditEntry{PURL: "pkg:pypi/pymupdf", Analysis: &analysis.Analysis{ProjectLicense: analysis.ResolvedLicense{Expression: "AGPL-3.0"}}}
	noAnalysis := audit.AuditEntry{PURL: "pkg:npm/missing"}
	tests := []struct {
		name    string
		deny    []string
		entries []audit.AuditEntry
		want    string
	}{
		{name: "two unchecked", deny: []string{"GPL-3.0-only"}, entries: []audit.AuditEntry{versionless, withLicense("MIT"), withLicense(""), noAnalysis}, want: "license-unchecked: 2 dependencies have no version license and were not checked by --deny-licenses\n"},
		{name: "one unchecked", deny: []string{"GPL-3.0-only"}, entries: []audit.AuditEntry{versionless, withLicense("MIT")}, want: "license-unchecked: 1 dependency has no version license and was not checked by --deny-licenses\n"},
		{name: "NOASSERTION counts as checked", deny: []string{"GPL-3.0-only"}, entries: []audit.AuditEntry{withLicense("NOASSERTION")}, want: ""},
		{name: "none unchecked", deny: []string{"GPL-3.0-only"}, entries: []audit.AuditEntry{withLicense("MIT")}, want: ""},
		{name: "no deny list", deny: nil, entries: []audit.AuditEntry{versionless}, want: ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p, err := domainscan.ParseFailPolicyWithDeny("", tt.deny)
			if err != nil {
				t.Fatal(err)
			}
			var buf bytes.Buffer
			writeLicenseUncheckedNotice(&buf, tt.entries, p)
			if got := buf.String(); got != tt.want {
				t.Errorf("output = %q, want %q", got, tt.want)
			}
		})
	}
}
