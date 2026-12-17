package analysis

import (
	"testing"
	"time"
)

func TestEvaluatePackageAge(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC)
	const repo = "https://github.com/example/demo"
	npm := func(first time.Time) *PackageHistory {
		return &PackageHistory{Registry: RegistryNpm, FirstPublished: first, VersionCount: 1}
	}
	tests := []struct {
		name    string
		history *PackageHistory
		want    *PackageAge
	}{
		{"no history", nil, nil},
		{"zero first publish", npm(time.Time{}), nil},
		{"future first publish", npm(now.Add(time.Second)), nil},
		{"published at the scan clock", npm(now), &PackageAge{FirstPublished: now, Days: 0, VersionCount: 1, SourceRepo: repo, NewPackage: true}},
		{"three days old", npm(now.Add(-3 * 24 * time.Hour)), &PackageAge{FirstPublished: now.Add(-3 * 24 * time.Hour), Days: 3, VersionCount: 1, SourceRepo: repo, NewPackage: true}},
		{"exactly 45 days", npm(now.Add(-NewPackageWindow)), &PackageAge{FirstPublished: now.Add(-NewPackageWindow), Days: 45, VersionCount: 1, SourceRepo: repo, NewPackage: true}},
		{"45 days and 1 second", npm(now.Add(-NewPackageWindow - time.Second)), &PackageAge{FirstPublished: now.Add(-NewPackageWindow - time.Second), Days: 45, VersionCount: 1, SourceRepo: repo, NewPackage: false}},
		{"pypi source", &PackageHistory{Registry: RegistryPyPI, FirstPublished: now.Add(-400 * 24 * time.Hour), VersionCount: 12},
			&PackageAge{FirstPublished: now.Add(-400 * 24 * time.Hour), Days: 400, VersionCount: 12, SourceRepo: repo, NewPackage: false}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			a := &Analysis{RepoURL: repo}
			a.ObservePackageHistory(tc.history)
			got := a.EvaluatePackageAge(now)
			if tc.want == nil {
				if got != nil {
					t.Fatalf("EvaluatePackageAge = %+v, want nil", got)
				}
				return
			}
			if got == nil {
				t.Fatalf("EvaluatePackageAge = nil, want %+v", tc.want)
			}
			if *got != *tc.want {
				t.Errorf("EvaluatePackageAge = %+v, want %+v", *got, *tc.want)
			}
		})
	}
}

func TestEvaluatePackageAge_NoRepository(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 17, 0, 0, 0, 0, time.UTC)
	a := &Analysis{}
	a.ObservePackageHistory(&PackageHistory{Registry: RegistryNpm, FirstPublished: now.Add(-time.Hour), VersionCount: 1})
	got := a.EvaluatePackageAge(now)
	if got == nil {
		t.Fatal("EvaluatePackageAge = nil")
	}
	if got.SourceRepo != "" || !got.NewPackage || got.Days != 0 {
		t.Errorf("EvaluatePackageAge = %+v, want empty SourceRepo, new, 0 days", *got)
	}
	var nilAnalysis *Analysis
	if nilAnalysis.EvaluatePackageAge(now) != nil {
		t.Error("nil receiver: want nil")
	}
}

func TestNpmPackageHistory(t *testing.T) {
	t.Parallel()
	first := time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC)
	tests := []struct {
		name        string
		publishedAt map[string]time.Time
		installable map[string]struct{}
		want        *PackageHistory
	}{
		{"no times", nil, map[string]struct{}{"1.0.0": {}}, nil},
		{"versions missing from the packument", map[string]time.Time{"1.0.0": first}, nil, nil},
		{"versions known empty", map[string]time.Time{"1.0.0": first}, map[string]struct{}{}, &PackageHistory{Registry: RegistryNpm, FirstPublished: first, VersionCount: 0}},
		{"only zero times", map[string]time.Time{"1.0.0": {}}, nil, nil},
		{
			// 0.9.0 was unpublished: its time still counts as the first publish,
			// but it is not an installable version.
			"unpublished first version",
			map[string]time.Time{"0.9.0": first, "1.0.0": first.Add(48 * time.Hour), "1.0.1": {}},
			map[string]struct{}{"1.0.0": {}},
			&PackageHistory{Registry: RegistryNpm, FirstPublished: first, VersionCount: 1},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := NpmPackageHistory(tc.publishedAt, tc.installable)
			if (got == nil) != (tc.want == nil) || (got != nil && *got != *tc.want) {
				t.Errorf("NpmPackageHistory = %+v, want %+v", got, tc.want)
			}
		})
	}
}

func TestPyPIPackageHistory(t *testing.T) {
	t.Parallel()
	first := time.Date(2026, 12, 9, 8, 0, 0, 0, time.UTC)
	tests := []struct {
		name    string
		uploads map[string]time.Time
		want    *PackageHistory
	}{
		{"no releases", nil, nil},
		{"no parseable upload time", map[string]time.Time{"0.1.0": {}}, nil},
		{"only an offset JSON cannot write", map[string]time.Time{"0.1.0": invalidOffset(t)}, nil},
		{
			"offset JSON cannot write is skipped",
			map[string]time.Time{"0.0.1": invalidOffset(t), "0.1.0": first},
			&PackageHistory{Registry: RegistryPyPI, FirstPublished: first, VersionCount: 2},
		},
		{
			"two releases with files",
			map[string]time.Time{"0.1.0": first, "0.2.0": first.Add(72 * time.Hour)},
			&PackageHistory{Registry: RegistryPyPI, FirstPublished: first, VersionCount: 2},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := PyPIPackageHistory(tc.uploads)
			if (got == nil) != (tc.want == nil) || (got != nil && *got != *tc.want) {
				t.Errorf("PyPIPackageHistory = %+v, want %+v", got, tc.want)
			}
		})
	}
}

// invalidOffset parses a time whose +24:00 offset time.Parse accepts but
// MarshalJSON rejects.
func invalidOffset(t *testing.T) time.Time {
	t.Helper()
	at, err := time.Parse(time.RFC3339, "2026-12-01T00:00:00+24:00")
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if _, err := at.MarshalJSON(); err == nil {
		t.Fatal("expected MarshalJSON to reject a +24:00 offset")
	}
	return at
}

func TestWholeDaysBetween(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		age  time.Duration
		want int
	}{
		{0, 0},
		{24*time.Hour - time.Nanosecond, 0},
		{24 * time.Hour, 1},
		{3*24*time.Hour - time.Nanosecond, 2},
	} {
		if got := wholeDaysBetween(now.Add(-tc.age), now); got != tc.want {
			t.Errorf("wholeDaysBetween(age %v) = %d, want %d", tc.age, got, tc.want)
		}
	}
}

func TestObservePackageHistory_KeepsEarliest(t *testing.T) {
	t.Parallel()
	early := &PackageHistory{Registry: RegistryPyPI, FirstPublished: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), VersionCount: 2}
	late := &PackageHistory{Registry: RegistryPyPI, FirstPublished: time.Date(2026, 2, 1, 0, 0, 0, 0, time.UTC), VersionCount: 5}
	for _, order := range [][]*PackageHistory{{early, late}, {late, early}} {
		a := &Analysis{}
		for _, h := range order {
			a.ObservePackageHistory(h)
		}
		if a.PackageHistory == nil || *a.PackageHistory != *early {
			t.Errorf("PackageHistory = %+v, want %+v", a.PackageHistory, early)
		}
	}
}

func TestObservePackageHistory_NilKeepsRecord(t *testing.T) {
	t.Parallel()
	h := &PackageHistory{Registry: RegistryNpm, FirstPublished: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), VersionCount: 3}
	a := &Analysis{}
	a.ObservePackageHistory(h)
	a.ObservePackageHistory(nil)
	if a.PackageHistory == nil || *a.PackageHistory != *h {
		t.Fatalf("PackageHistory = %+v, want %+v", a.PackageHistory, h)
	}
	h.VersionCount = 99
	if a.PackageHistory.VersionCount != 3 {
		t.Error("ObservePackageHistory kept the caller's pointer instead of a copy")
	}
	var nilAnalysis *Analysis
	nilAnalysis.ObservePackageHistory(h) // must not panic
}
