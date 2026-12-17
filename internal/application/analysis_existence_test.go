package application

import (
	"context"
	"testing"

	"github.com/future-architect/uzomuzo-oss/internal/common"
	domain "github.com/future-architect/uzomuzo-oss/internal/domain/analysis"
	"github.com/future-architect/uzomuzo-oss/internal/domain/config"
)

// TestProcessBatchPURLsKeepsExistence pins that the assessment pipeline keeps
// the registry existence fact on a deps.dev miss, both when the error stays
// and when a registry EOL result clears it (ADR-0042).
func TestProcessBatchPURLsKeepsExistence(t *testing.T) {
	t.Parallel()
	const (
		missing  = "pkg:pypi/reqeusts"
		resolved = "pkg:pypi/inactive"
	)
	notFound := func() error { return common.NewResourceNotFoundError("package not found in deps.dev") }
	analyses := map[string]*domain.Analysis{
		missing:  {OriginalPURL: missing, Package: &domain.Package{PURL: missing, Ecosystem: "pypi"}, Error: notFound(), Existence: &domain.Existence{Status: domain.ExistenceNotFound, Source: domain.ExistenceSourcePyPI}},
		resolved: {OriginalPURL: resolved, Package: &domain.Package{PURL: resolved, Ecosystem: "pypi"}, Error: notFound(), Existence: &domain.Existence{Status: domain.ExistenceFound, Source: domain.ExistenceSourcePyPI}},
	}
	svc := NewAnalysisService(&fakeAnalysisSource{analyses: analyses})
	svc.cfg = config.NewConfigWithDefaults()
	factory, _ := newFakeEOLFactory(map[string]domain.EOLStatus{resolved: {State: domain.EOLEndOfLife}})
	svc.newEOLEvaluator = factory
	got, err := svc.ProcessBatchPURLs(context.Background(), []string{missing, resolved})
	if err != nil {
		t.Fatal(err)
	}
	if a := got[missing]; a.Error == nil || a.Existence == nil || a.Existence.Status != domain.ExistenceNotFound {
		t.Errorf("%s: Error = %v, Existence = %+v", missing, a.Error, a.Existence)
	}
	if a := got[resolved]; a.Error != nil || a.Existence == nil || a.Existence.Status != domain.ExistenceFound {
		t.Errorf("%s: Error = %v, Existence = %+v, want the error cleared and existence kept", resolved, a.Error, a.Existence)
	}
}
