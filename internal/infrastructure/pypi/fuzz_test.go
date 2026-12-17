package pypi

import (
	"strings"
	"testing"
	"time"
)

// FuzzEarlierUpload checks that earlierUpload never panics, keeps current for
// an invalid time (including one that cannot be written as JSON), and otherwise returns the earlier of the two times, treating
// a zero current value as unset.
func FuzzEarlierUpload(f *testing.F) {
	for _, seed := range []string{
		"",
		"not-a-time",
		"2026-10-21T00:00:00Z",
		"2026-10-21T19:22:08.353431Z",
		"2026-10-21T09:00:00+09:00",
		"2026-10-21T00:00:00",
		"0001-01-01T00:00:00Z",
		"2026-10-21T00:00:00+24:00",
	} {
		f.Add(seed, int64(0))
		f.Add(seed, time.Date(2026, 10, 21, 1, 0, 0, 0, time.UTC).UnixNano())
	}
	f.Fuzz(func(t *testing.T, raw string, currentNanos int64) {
		var current time.Time
		if currentNanos != 0 {
			current = time.Unix(0, currentNanos).UTC()
		}
		got := earlierUpload(current, raw)
		at, err := time.Parse(time.RFC3339Nano, raw)
		if err == nil {
			_, err = at.MarshalJSON()
		}
		switch {
		case err != nil:
			if !got.Equal(current) {
				t.Fatalf("invalid %q changed current %v to %v", raw, current, got)
			}
		case current.IsZero() || at.Before(current):
			if !got.Equal(at) {
				t.Fatalf("earlierUpload(%v, %q) = %v, want %v", current, raw, got, at)
			}
		default:
			if !got.Equal(current) {
				t.Fatalf("earlierUpload(%v, %q) = %v, want current", current, raw, got)
			}
		}
	})
}

// FuzzNormalizeGitHub fuzzes PyPI GitHub URL normalization: it must not panic,
// and a nonempty result must be https://github.com/<owner>/<repo>.
func FuzzNormalizeGitHub(f *testing.F) {
	seeds := []string{
		"https://github.com/o/r",
		"git+https://www.github.com/o/r.git",
		"git://github.com/o/r/tree/main",
		"github.com/o/r",
		"//github.com/o/r",
		"https://github.com:443/o/r",
		"https://github.com/o/r%2Fx",
		"https://github.com/o/r%zz",
		"https://notgithub.com/o/r",
		"https://github.com.evil.example/o/r",
		"//notgithub.com/o/r",
		"github.com/o/r?next=https://example.com",
		"notgithub.com/o/r?next=https://github.com/o/r",
		"https://github.com",
		"",
	}
	for _, s := range seeds {
		f.Add(s)
	}

	f.Fuzz(func(t *testing.T, input string) {
		got := normalizeGitHub(input)
		if got == "" {
			return
		}
		rest, ok := strings.CutPrefix(got, "https://github.com/")
		if !ok {
			t.Fatalf("normalizeGitHub(%q) = %q, want https://github.com/ prefix", input, got)
		}
		parts := strings.Split(rest, "/")
		if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
			t.Fatalf("normalizeGitHub(%q) = %q, want exactly owner/repo", input, got)
		}
	})
}
