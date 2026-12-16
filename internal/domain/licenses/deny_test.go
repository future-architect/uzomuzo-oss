package licenses

import (
	"strings"
	"testing"
)

func TestDenySet_Denies(t *testing.T) {
	gplAgpl := []string{"GPL-3.0-only", "AGPL-3.0-only"}
	tests := []struct {
		name string
		deny []string
		expr string
		want bool
	}{
		{"OR with permissive operand passes", gplAgpl, "MIT OR GPL-3.0-only", false},
		{"OR with all operands denied fails", gplAgpl, "GPL-3.0-only OR AGPL-3.0-only", true},
		{"AND with one denied operand fails", gplAgpl, "MIT AND GPL-3.0-only", true},
		{"deprecated GPL-3.0 maps to GPL-3.0-only", gplAgpl, "GPL-3.0", true},
		{"WITH exception compares by base", gplAgpl, "GPL-3.0-only WITH Classpath-exception-2.0", true},
		{"or-later not denied when only -only listed", gplAgpl, "GPL-3.0+", false},
		{"or-later suffix denied when -or-later listed", []string{"GPL-3.0-or-later"}, "GPL-3.0+", true},
		{"explicit -or-later denied when listed", []string{"GPL-3.0-or-later"}, "GPL-3.0-or-later", true},
		{"explicit -or-later not denied by -only", gplAgpl, "GPL-3.0-or-later", false},
		{"empty expression", gplAgpl, "", false},
		{"LicenseRef is never denied", gplAgpl, "LicenseRef-Commercial", false},
		{"free text name is never denied", gplAgpl, "Artifex Commercial License", false},
		{"LGPL is not matched by GPL entry", gplAgpl, "LGPL-3.0-only", false},
		{"OR with unknown leaf passes", gplAgpl, "GPL-3.0-only OR LicenseRef-Commercial", false},
		{"AND with unknown leaf fails", gplAgpl, "GPL-3.0-only AND LicenseRef-Commercial", true},
		{"nested AND over OR with denied AND operand", gplAgpl, "(MIT OR GPL-3.0-only) AND AGPL-3.0-only", true},
		{"nested AND over OR all passing", gplAgpl, "(MIT OR GPL-3.0-only) AND Apache-2.0", false},
		{"old name in deny list matches -only", []string{"GPL-3.0"}, "GPL-3.0-only", true},
		{"old name in deny list does not match or-later", []string{"GPL-3.0"}, "GPL-3.0-or-later", false},
		{"deprecated AGPL-3.0 maps to -only", gplAgpl, "AGPL-3.0", true},
		{"deprecated with-exception id maps to base", []string{"GPL-2.0-only"}, "GPL-2.0-with-classpath-exception", true},
		{"NOASSERTION is never denied", gplAgpl, "NOASSERTION", false},
		{"Apache-2.0+ does not match plain Apache-2.0", []string{"Apache-2.0"}, "Apache-2.0+", false},
		{"Apache-2.0+ matches Apache-2.0+ entry", []string{"Apache-2.0+"}, "Apache-2.0+", true},
		{"empty deny set denies nothing", nil, "GPL-3.0-only", false},
		{"eCos-2.0 maps to GPL-2.0-or-later", []string{"GPL-2.0-or-later"}, "eCos-2.0", true},
		{"wxWindows maps to LGPL-2.0-or-later", []string{"LGPL-2.0-or-later"}, "wxWindows", true},
		{"GPL-3.0-with-GCC-exception maps to GPL-3.0-only", []string{"GPL-3.0-only"}, "GPL-3.0-with-GCC-exception", true},
		{"lower-case leaf is denied", gplAgpl, "gpl-3.0-only", true},
		{"alias leaf is denied", gplAgpl, "GNU General Public License v3", true},
		{"deny entry GPL-3.0+ matches GPL-3.0-or-later", []string{"GPL-3.0+"}, "GPL-3.0-or-later", true},
		{"nested OR with permissive operand passes", gplAgpl, "MIT OR (GPL-3.0-only OR AGPL-3.0-only)", false},
		{"nested OR all denied fails", gplAgpl, "GPL-3.0-only OR (AGPL-3.0-only OR GPL-3.0)", true},
		{"dep -or-later+ keys as -or-later", []string{"GPL-3.0-or-later"}, "GPL-3.0-or-later+", true},
		{"dep -only+ keys as -or-later", []string{"GPL-3.0-or-later"}, "GPL-3.0-only+", true},
		{"deny entry -or-later+ matches -or-later", []string{"GPL-3.0-or-later+"}, "GPL-3.0-or-later", true},
		{"deny entry -or-later+ does not match -only", []string{"GPL-3.0-or-later+"}, "GPL-3.0-only", false},
		{"NOASSERTION choice in OR is not denied", gplAgpl, "GPL-3.0-only OR NOASSERTION", false},
		{"NOASSERTION part in AND does not save it", gplAgpl, "GPL-3.0-only AND NOASSERTION", true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d, err := NewDenySet(tt.deny)
			if err != nil {
				t.Fatalf("NewDenySet(%v) error = %v", tt.deny, err)
			}
			if got := d.Denies(ParseExpression(tt.expr)); got != tt.want {
				t.Errorf("Denies(%q) = %v, want %v", tt.expr, got, tt.want)
			}
		})
	}
}

func TestDenySet_NewDenySetErrors(t *testing.T) {
	tests := []struct {
		name    string
		ids     []string
		wantErr bool
		wantSub string
	}{
		{"compound expression", []string{"MIT OR GPL-3.0-only"}, true, `"MIT OR GPL-3.0-only" must be a single SPDX license ID`},
		{"WITH clause", []string{"GPL-2.0-only WITH Classpath-exception-2.0"}, true, `"GPL-2.0-only WITH Classpath-exception-2.0" must be a single SPDX license ID`},
		{"NOASSERTION", []string{"NOASSERTION"}, true, `"NOASSERTION" is not an SPDX license ID`},
		{"not an SPDX id", []string{"not a license"}, true, `"not a license" is not an SPDX license ID`},
		{"family name gets a hint", []string{"GPL"}, true, `"GPL" is not an SPDX license ID (license family names are not supported; list exact IDs such as GPL-3.0-only)`},
		{"two parenthesized IDs", []string{"(MIT) (GPL-3.0-only)"}, true, `"(MIT) (GPL-3.0-only)" must be a single SPDX license ID`},
		{"parenthesized single ID", []string{"(MIT)"}, true, `"(MIT)" must be a single SPDX license ID`},
		{"trailing OR", []string{"GPL-3.0-only OR"}, true, `"GPL-3.0-only OR" must be a single SPDX license ID`},
		{"trailing WITH", []string{"GPL-3.0-only WITH"}, true, `"GPL-3.0-only WITH" must be a single SPDX license ID`},
		{"trailing parenthesized comment", []string{"GPL-3.0-only (comment)"}, true, `"GPL-3.0-only (comment)" must be a single SPDX license ID`},
		{"stray closing paren", []string{"GPL-3.0-only) MIT"}, true, `"GPL-3.0-only) MIT" must be a single SPDX license ID`},
		{"two IDs separated by space", []string{"GPL-3.0-only MIT"}, true, `"GPL-3.0-only MIT" is not an SPDX license ID`},
		{"common name mapped to an SPDX ID", []string{"MIT License"}, true, `"MIT License" is not an SPDX license ID (did you mean MIT?)`},
		{"spaced version", []string{"Apache 2.0"}, true, `"Apache 2.0" is not an SPDX license ID (did you mean Apache-2.0?)`},
		{"doubled plus", []string{"Apache-2.0++"}, true, `"Apache-2.0++" is not an SPDX license ID`},
		{"bad entry named after a good one", []string{"MIT", "GPL-3.0-only OR"}, true, `"GPL-3.0-only OR"`},
		{"or-later suffix accepted", []string{"GPL-3.0+"}, false, ""},
		{"lower-case ID accepted", []string{"gpl-3.0-only"}, false, ""},
		{"deprecated ID accepted", []string{"GPL-3.0"}, false, ""},
		{"deprecated ID with exception accepted", []string{"GPL-2.0-with-classpath-exception"}, false, ""},
		{"deprecated eCos ID accepted", []string{"eCos-2.0"}, false, ""},
		{"empty items skipped", []string{"GPL-3.0-only", ""}, false, ""},
		{"whitespace items skipped", []string{" ", "GPL-3.0-only"}, false, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := NewDenySet(tt.ids)
			if (err != nil) != tt.wantErr {
				t.Fatalf("NewDenySet(%v) error = %v, wantErr %v", tt.ids, err, tt.wantErr)
			}
			if err != nil && !strings.Contains(err.Error(), tt.wantSub) {
				t.Errorf("error %q does not contain %q", err.Error(), tt.wantSub)
			}
		})
	}
}

func TestDenySet_IsEmpty(t *testing.T) {
	var zero DenySet
	fromNil, err := NewDenySet(nil)
	if err != nil {
		t.Fatalf("NewDenySet(nil) error = %v", err)
	}
	onlyBlank, err := NewDenySet([]string{"", " "})
	if err != nil {
		t.Fatalf("NewDenySet(blank) error = %v", err)
	}
	filled, err := NewDenySet([]string{"MIT"})
	if err != nil {
		t.Fatalf("NewDenySet(MIT) error = %v", err)
	}
	tests := []struct {
		name string
		set  DenySet
		want bool
	}{
		{"zero value", zero, true},
		{"from nil", fromNil, true},
		{"only blank items", onlyBlank, true},
		{"populated", filled, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.set.IsEmpty(); got != tt.want {
				t.Errorf("IsEmpty() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestNewDenySet_AcceptsEverySPDXID(t *testing.T) {
	for _, meta := range spdxCanonical {
		entries := []string{meta.ID}
		if !strings.HasSuffix(meta.ID, "+") {
			entries = append(entries, meta.ID+"+")
		}
		for _, entry := range entries {
			if _, err := NewDenySet([]string{entry}); err != nil {
				t.Errorf("NewDenySet(%q) error = %v", entry, err)
			}
		}
	}
}
