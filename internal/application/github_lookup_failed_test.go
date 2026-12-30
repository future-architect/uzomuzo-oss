package application

import (
	"context"
	"testing"

	"github.com/future-architect/uzomuzo-oss/internal/common"
	domain "github.com/future-architect/uzomuzo-oss/internal/domain/analysis"
	"github.com/future-architect/uzomuzo-oss/internal/domain/audit"
)

func TestRegistryEOLKeepsGitHubFailure(t *testing.T) {
	const key = "pkg:pypi/example"
	for _, tc := range []struct {
		state   domain.EOLState
		label   domain.MaintenanceStatus
		verdict audit.Verdict
	}{
		{domain.EOLEndOfLife, domain.LabelEOLConfirmed, audit.VerdictReplace},
		{domain.EOLScheduled, domain.LabelEOLScheduled, audit.VerdictCaution},
	} {
		t.Run(string(tc.state), func(t *testing.T) {
			failure := common.NewFetchError("GitHub API request failed", context.Canceled)
			svc := NewAnalysisService(&fakeAnalysisSource{analyses: map[string]*domain.Analysis{key: {
				OriginalPURL:      key,
				Error:             common.NewConfirmedNotFoundError("package not found in deps.dev"),
				GitHubLookupError: failure,
			}}})
			svc.newEOLEvaluator, _ = newFakeEOLFactory(map[string]domain.EOLStatus{key: {State: tc.state}})
			results, err := svc.ProcessBatchPURLs(t.Context(), []string{key})
			if err != nil {
				t.Fatal(err)
			}
			got := results[key]
			if got == nil || got.GetLifecycleResult() == nil {
				t.Fatal("missing lifecycle assessment")
			}
			if v, label := audit.DeriveVerdict(got), got.GetLifecycleResult().Label; v != tc.verdict || label != string(tc.label) {
				t.Errorf("got %s / %s, want %s / %s", v, label, tc.verdict, tc.label)
			}
			if !got.HasError() || got.GetErrorMessage() != failure.Error() {
				t.Errorf("error = %q, want %q", got.GetErrorMessage(), failure)
			}
		})
	}
}
