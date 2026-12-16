package scan

import (
	"reflect"
	"strings"
	"testing"

	"github.com/future-architect/uzomuzo-oss/internal/domain/analysis"
	"github.com/future-architect/uzomuzo-oss/internal/domain/audit"
)

func licenseEntry(expr string) *audit.AuditEntry {
	return &audit.AuditEntry{
		PURL:     "pkg:npm/example@1.0.0",
		Analysis: &analysis.Analysis{RequestedVersionLicense: analysis.ResolvedLicense{Expression: expr}},
	}
}

func TestFailPolicyLicenseDenied_Matches(t *testing.T) {
	tests := []struct {
		name  string
		raw   string
		deny  []string
		entry *audit.AuditEntry
		want  []Trigger
	}{
		{name: "deprecated AGPL-3.0 id is denied by AGPL-3.0-only", deny: []string{"AGPL-3.0-only"}, entry: licenseEntry("AGPL-3.0"), want: []Trigger{FailLicenseDenied}},
		{name: "OR expression with an allowed choice is not denied", deny: []string{"GPL-3.0-only"}, entry: licenseEntry("MIT OR GPL-3.0-only"), want: nil},
		{name: "empty expression is not denied", deny: []string{"GPL-3.0-only"}, entry: licenseEntry(""), want: nil},
		{
			name: "malicious entry also matches malicious",
			deny: []string{"GPL-3.0-only"},
			entry: &audit.AuditEntry{Analysis: &analysis.Analysis{
				MaliciousState:          &analysis.MaliciousState{Status: analysis.MaliciousStatusFlagged},
				RequestedVersionLicense: analysis.ResolvedLicense{Expression: "GPL-3.0-only"},
			}},
			want: []Trigger{FailMalicious, FailLicenseDenied},
		},
		{
			name: "blank-only deny list sets no gate, not even malicious",
			deny: []string{"", " "},
			entry: &audit.AuditEntry{Analysis: &analysis.Analysis{
				MaliciousState:          &analysis.MaliciousState{Status: analysis.MaliciousStatusFlagged},
				RequestedVersionLicense: analysis.ResolvedLicense{Expression: "GPL-3.0-only"},
			}},
			want: nil,
		},
		{name: "fail-on stalled with deny still denies license", raw: "stalled", deny: []string{"GPL-3.0-only"}, entry: licenseEntry("GPL-3.0-only"), want: []Trigger{FailLicenseDenied}},
		{name: "no deny list never matches license-denied", entry: licenseEntry("GPL-3.0-only"), want: nil},
		{
			name: "denied project license with empty version license is not matched",
			deny: []string{"AGPL-3.0-only"},
			entry: &audit.AuditEntry{Analysis: &analysis.Analysis{
				ProjectLicense: analysis.ResolvedLicense{Expression: "AGPL-3.0"},
			}},
			want: nil,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p, err := ParseFailPolicyWithDeny(tt.raw, tt.deny)
			if err != nil {
				t.Fatalf("ParseFailPolicyWithDeny: %v", err)
			}
			if got := p.Matches(tt.entry); !reflect.DeepEqual(got, tt.want) {
				t.Errorf("Matches = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestFailPolicyLicenseDenied_FailOnStalledCombined(t *testing.T) {
	p, err := ParseFailPolicyWithDeny("stalled", []string{"GPL-3.0-only"})
	if err != nil {
		t.Fatal(err)
	}
	e := licenseEntry("GPL-3.0-only")
	e.Analysis.AxisResults = map[analysis.AssessmentAxis]*analysis.AssessmentResult{
		analysis.LifecycleAxis: {Label: string(analysis.LabelStalled)},
	}
	got := p.Matches(e)
	want := []Trigger{FailLicenseDenied, FailStalled}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("Matches = %v, want %v", got, want)
	}
	if !p.Evaluate([]audit.AuditEntry{*e}) {
		t.Error("Evaluate = false, want true")
	}
}

func TestParseFailPolicyWithDeny_IsEmpty(t *testing.T) {
	tests := []struct {
		name        string
		raw         string
		deny        []string
		want        bool
		wantDenyLic bool
	}{
		{name: "nil deny", deny: nil, want: true, wantDenyLic: false},
		{name: "blank items only", deny: []string{" ", ""}, want: true, wantDenyLic: false},
		{name: "one denied id", deny: []string{"GPL-3.0-only"}, want: false, wantDenyLic: true},
		{name: "fail-on without deny", raw: "stalled", deny: nil, want: false, wantDenyLic: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p, err := ParseFailPolicyWithDeny(tt.raw, tt.deny)
			if err != nil {
				t.Fatal(err)
			}
			if got := p.IsEmpty(); got != tt.want {
				t.Errorf("IsEmpty = %v, want %v", got, tt.want)
			}
			if got := p.DeniesLicenses(); got != tt.wantDenyLic {
				t.Errorf("DeniesLicenses = %v, want %v", got, tt.wantDenyLic)
			}
		})
	}
}

func TestParseFailPolicyWithDeny_InvalidEntry(t *testing.T) {
	_, err := ParseFailPolicyWithDeny("", []string{"not a license"})
	if err == nil {
		t.Fatal("expected error")
	}
	for _, s := range []string{"--deny-licenses", "not a license"} {
		if !strings.Contains(err.Error(), s) {
			t.Errorf("error %q does not contain %q", err, s)
		}
	}
}

func TestParseFailPolicy_LicenseDeniedIsNotAFailOnLabel(t *testing.T) {
	if _, err := ParseFailPolicy("license-denied"); err == nil {
		t.Fatal("--fail-on license-denied must stay invalid")
	}
	for _, l := range ValidFailLabels() {
		if l == string(FailLicenseDenied) {
			t.Errorf("ValidFailLabels must not list %q", l)
		}
	}
}

// TestParseFailPolicy_InvalidLabelError pins the error text for a bad
// --fail-on label, which ADR-0040 keeps the same as before --deny-licenses.
func TestParseFailPolicy_InvalidLabelError(t *testing.T) {
	_, err := ParseFailPolicy("stalled,bogus")
	if err == nil {
		t.Fatal("ParseFailPolicy(stalled,bogus) error = nil")
	}
	want := `invalid --fail-on label "bogus"; valid labels: ` + strings.Join(ValidFailLabels(), ", ")
	if err.Error() != want {
		t.Fatalf("error = %q, want %q", err.Error(), want)
	}
}
