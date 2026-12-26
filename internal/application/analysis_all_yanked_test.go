package application

import (
	"context"
	"errors"
	"testing"

	"github.com/future-architect/uzomuzo-oss/internal/common"
	domain "github.com/future-architect/uzomuzo-oss/internal/domain/analysis"
	"github.com/future-architect/uzomuzo-oss/internal/domain/audit"
)

// TestAllYankedFallback pins when the registry's "every release is yanked" fact
// clears a deps.dev miss. See ADR-0022.
func TestAllYankedFallback(t *testing.T) {
	t.Parallel()
	const purl = "pkg:pypi/python-apt"
	notFound := common.NewConfirmedNotFoundError("package not found in deps.dev")
	common.MarkRegistryResolved(notFound)
	yanked := func() *domain.RegistryState {
		return &domain.RegistryState{AllReleasesYanked: true, Registry: domain.RegistryPyPI, Reason: "Unmaintained"}
	}
	notEOL := map[string]domain.EOLStatus{purl: {State: domain.EOLNotEOL}}
	const yankedReason = "All releases yanked on PyPI: Unmaintained"

	tests := []struct {
		name        string
		err         error
		state       *domain.RegistryState
		eol         map[string]domain.EOLStatus
		wantCleared bool
		wantLabel   domain.MaintenanceStatus // checked only when cleared
		wantReason  string                   // checked only when set
		wantVerdict audit.Verdict
	}{
		{name: "not found, all yanked", err: notFound, state: yanked(), eol: notEOL,
			wantCleared: true, wantLabel: domain.LabelReviewNeeded, wantReason: yankedReason, wantVerdict: audit.VerdictReview},
		{name: "not found, all yanked, no EOL evaluation", err: notFound, state: yanked(),
			wantCleared: true, wantLabel: domain.LabelReviewNeeded, wantReason: yankedReason, wantVerdict: audit.VerdictReview},
		{name: "a primary-source EOL still wins", err: notFound, state: yanked(),
			eol:         map[string]domain.EOLStatus{purl: {State: domain.EOLEndOfLife}},
			wantCleared: true, wantLabel: domain.LabelEOLConfirmed, wantVerdict: audit.VerdictReplace},

		// The registry gave no answer: 404 and a failed request both leave the state nil.
		{name: "not found, registry state unknown", err: notFound, eol: notEOL, wantVerdict: audit.VerdictReview},
		{name: "not found, some release is not yanked", err: notFound, state: &domain.RegistryState{Registry: domain.RegistryPyPI}, eol: notEOL, wantVerdict: audit.VerdictReview},

		{name: "not found, registry answer not about this package", err: common.NewConfirmedNotFoundError("package not found in deps.dev"), state: yanked(), eol: notEOL, wantVerdict: audit.VerdictReview},

		// A failed lookup stays visible even when every release is yanked.
		{name: "deps.dev may have failed instead of answering", err: common.NewResourceNotFoundError("package not found in deps.dev"), state: yanked(), eol: notEOL, wantVerdict: audit.VerdictReview},
		{name: "authentication failure", err: common.NewAuthenticationError("GitHub authentication failed", errors.New("401")), state: yanked(), eol: notEOL, wantVerdict: audit.VerdictReview},
		{name: "rate limit", err: common.NewRateLimitError("GitHub API rate limit exceeded", errors.New("429")), state: yanked(), eol: notEOL, wantVerdict: audit.VerdictReview},
		{name: "timeout", err: common.NewTimeoutError("GitHub API timeout", context.DeadlineExceeded), state: yanked(), eol: notEOL, wantVerdict: audit.VerdictReview},
		{name: "fetch failure", err: common.NewFetchError("GitHub API request failed", errors.New("502")), state: yanked(), eol: notEOL, wantVerdict: audit.VerdictReview},
		{name: "untyped failure", err: errors.New("connection reset"), state: yanked(), eol: notEOL, wantVerdict: audit.VerdictReview},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			svc := NewAnalysisService(&fakeAnalysisSource{analyses: map[string]*domain.Analysis{purl: {
				OriginalPURL:  purl,
				Package:       &domain.Package{PURL: purl, Ecosystem: "pypi"},
				Error:         tt.err,
				RegistryState: tt.state,
			}}})
			svc.newEOLEvaluator, _ = newFakeEOLFactory(tt.eol)

			results, err := svc.ProcessBatchPURLs(context.Background(), []string{purl})
			if err != nil {
				t.Fatalf("ProcessBatchPURLs: %v", err)
			}
			got := results[purl]
			if v := audit.DeriveVerdict(got); v != tt.wantVerdict {
				t.Errorf("verdict = %q, want %q", v, tt.wantVerdict)
			}
			life := got.GetLifecycleResult()
			if !tt.wantCleared {
				if !errors.Is(got.Error, tt.err) {
					t.Errorf("Error = %v, want %v", got.Error, tt.err)
				}
				if life != nil {
					t.Errorf("lifecycle = %+v, want no assessment", life)
				}
				return
			}
			if got.Error != nil {
				t.Errorf("Error = %v, want nil", got.Error)
			}
			if life == nil {
				t.Fatal("package was not assessed")
			}
			if life.Label != string(tt.wantLabel) {
				t.Errorf("label = %q, want %q", life.Label, tt.wantLabel)
			}
			if got.EOL.State != tt.eol[purl].State {
				t.Errorf("EOL state = %q, want the evaluated %q", got.EOL.State, tt.eol[purl].State)
			}
			if tt.wantReason != "" && life.Reason != tt.wantReason {
				t.Errorf("reason = %q, want %q", life.Reason, tt.wantReason)
			}
		})
	}
}
