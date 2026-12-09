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
