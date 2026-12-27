package pypi

import (
	"archive/zip"
	"bytes"
	"slices"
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

// FuzzParseNamespaceModules checks that any set of file names in a wheel gives
// sorted, dotted, importable names no deeper than maxModuleDepth.
func FuzzParseNamespaceModules(f *testing.F) {
	for _, seed := range []string{
		"google/protobuf/__init__.py\ngoogle/protobuf/json_format.py\ngoogle/_upb/_message.abi3.so",
		"google/cloud/tasks/__init__.py\ngoogle/cloud/version.py",
		"ns/plugin.py\ntests/helper.py",
		"/__init__.py\n//a.py\n../x/y.py\na b/c.py",
		strings.Repeat("a/", 5000) + "b.py",
		strings.Repeat("a/", 5000) + "__init__.py\na/__init__.py",
	} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, names string) {
		var buf bytes.Buffer
		w := zip.NewWriter(&buf)
		for _, name := range strings.Split(names, "\n") {
			if _, err := w.Create(name); err != nil {
				t.Skip()
			}
		}
		if err := w.Close(); err != nil {
			t.Skip()
		}
		r, err := zip.NewReader(bytes.NewReader(buf.Bytes()), int64(buf.Len()))
		if err != nil {
			t.Skip()
		}
		got := parseNamespaceModules(r)
		if !slices.IsSorted(got) {
			t.Fatalf("not sorted: %q", got)
		}
		for _, name := range got {
			parts := strings.Split(name, ".")
			if len(parts) < 2 || len(parts) > maxModuleDepth || slices.ContainsFunc(parts, func(p string) bool { return !isPyIdentifierSafe(p) }) {
				t.Fatalf("bad module name %q from %q", name, names)
			}
		}
	})
}
