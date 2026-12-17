package application

import (
	"context"
	"testing"
	"time"

	"github.com/future-architect/uzomuzo-oss/internal/common"
	domain "github.com/future-architect/uzomuzo-oss/internal/domain/analysis"
	"github.com/future-architect/uzomuzo-oss/internal/domain/config"
)

// TestProcessBatchPURLsPackageAge pins that the package-age marker is
// evaluated for versionless input and for an analysis deps.dev did not find
// (ADR-0041).
func TestProcessBatchPURLsPackageAge(t *testing.T) {
	t.Parallel()
	const (
		fresh   = "pkg:npm/fresh"
		missing = "pkg:npm/missing@1.0.0"
		none    = "pkg:npm/none"
	)
	first := time.Now().UTC().Add(-3 * 24 * time.Hour)
	history := &domain.PackageHistory{Registry: domain.RegistryNpm, FirstPublished: first, VersionCount: 1}
	analyses := map[string]*domain.Analysis{
		fresh:   {OriginalPURL: fresh, Package: &domain.Package{PURL: fresh, Ecosystem: "npm"}, RepoURL: "https://github.com/example/fresh", PackageHistory: history},
		missing: {OriginalPURL: missing, Package: &domain.Package{PURL: missing, Ecosystem: "npm", Version: "1.0.0"}, PackageHistory: history, Error: common.NewResourceNotFoundError("package not found in deps.dev")},
		none:    {OriginalPURL: none, Package: &domain.Package{PURL: none, Ecosystem: "npm"}},
	}
	svc := NewAnalysisService(&fakeAnalysisSource{analyses: analyses})
	svc.cfg = config.NewConfigWithDefaults()
	factory, _ := newFakeEOLFactory(map[string]domain.EOLStatus{})
	svc.newEOLEvaluator = factory
	got, err := svc.ProcessBatchPURLs(context.Background(), []string{fresh, missing, none})
	if err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{fresh, missing} {
		p := got[k].PackageAge
		if p == nil {
			t.Fatalf("%s: PackageAge = nil", k)
		}
		if !p.FirstPublished.Equal(first) || p.Days != 3 || p.VersionCount != 1 || !p.NewPackage {
			t.Errorf("%s: PackageAge = %+v", k, *p)
		}
	}
	if p := got[fresh].PackageAge; p.SourceRepo != "https://github.com/example/fresh" {
		t.Errorf("SourceRepo = %q", p.SourceRepo)
	}
	if p := got[none].PackageAge; p != nil {
		t.Errorf("%s: PackageAge = %+v, want nil", none, p)
	}
}
