package pypi

import "testing"

func TestSameProject(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, requested, returned string
		want                      bool
	}{
		{"case", "flask", "Flask", true},
		{"dot vs hyphen", "zope-interface", "zope.interface", true},
		{"underscore vs hyphen with case", "a_b", "A-B", true},
		{"mixed separator runs", "a--b", "a_.b", true},
		{"different names", "requests", "urllib3", false},
		{"empty returned", "requests", "", false},
		{"whitespace only returned", "requests", "  ", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := SameProject(tc.requested, tc.returned); got != tc.want {
				t.Errorf("SameProject(%q, %q) = %v, want %v", tc.requested, tc.returned, got, tc.want)
			}
		})
	}
}
