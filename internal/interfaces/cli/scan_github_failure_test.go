package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"testing"

	"github.com/future-architect/uzomuzo-oss/internal/application"
	scanapp "github.com/future-architect/uzomuzo-oss/internal/application/scan"
	"github.com/future-architect/uzomuzo-oss/internal/common"
	"github.com/future-architect/uzomuzo-oss/internal/domain/analysis"
	"github.com/future-architect/uzomuzo-oss/internal/domain/config"
	"github.com/future-architect/uzomuzo-oss/internal/domain/scan"
)

// Both PURLs share one lookup so batch cancellation cannot change the error.
type unauthorizedGitHub struct{}

func (unauthorizedGitHub) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.URL.Path != "/graphql" {
		return nil, fmt.Errorf("unexpected request to %s", r.URL)
	}
	return &http.Response{StatusCode: http.StatusUnauthorized, Body: io.NopCloser(strings.NewReader(`{"message":"Bad credentials"}`)), Request: r}, nil
}

func TestScanJSONGitHubFailure(t *testing.T) {
	const (
		repo    = "https://github.com/example/repo"
		unknown = "pkg:golang/github.com/example/repo"
		known   = "pkg:golang/github.com/example/repo/v2"
	)
	for _, tc := range []struct {
		name, key, failOn, verdict, lifecycle, reason string
		archived, yanked                              bool
	}{
		{name: "unlisted", key: unknown, failOn: "review-needed", verdict: "review", lifecycle: "Review Needed", reason: "Insufficient data for assessment"},
		{name: "archived", key: unknown, archived: true, failOn: "stalled", verdict: "replace", lifecycle: "Stalled", reason: "Repository archived/disabled but not declared end-of-life"},
		{name: "all yanked", key: "pkg:pypi/example", yanked: true, failOn: "review-needed", verdict: "review", lifecycle: "Review Needed", reason: "All releases yanked on PyPI"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			miss := common.NewConfirmedNotFoundError("package not found in deps.dev")
			a := &analysis.Analysis{OriginalPURL: tc.key, RepoURL: repo, Repository: &analysis.Repository{URL: repo}, Error: miss}
			if tc.archived {
				a.RepoState = &analysis.RepoState{IsArchived: true}
			}
			if tc.yanked {
				common.MarkRegistryResolved(miss)
				a.RegistryState = &analysis.RegistryState{Registry: analysis.RegistryPyPI, AllReleasesYanked: true}
			}
			cfg := &config.Config{GitHub: config.GetDefaultGitHub()}
			cfg.GitHub.Token = "invalid"
			client := application.NewAnalysisServiceFromConfig(cfg).GitHubClient()
			client.SetTransport(unauthorizedGitHub{})
			source := &jsonBatchInputSource{client: client, inputs: map[string]*analysis.Analysis{
				tc.key: a,
				known:  {OriginalPURL: known, RepoURL: repo},
			}}
			svc, err := scanapp.NewService(application.NewAnalysisService(source))
			if err != nil {
				t.Fatal(err)
			}
			policy, err := scan.ParseFailPolicy(tc.failOn)
			if err != nil {
				t.Fatal(err)
			}
			stdout := capturePipe(t, &os.Stdout)
			runErr := runScanDirect(t.Context(), svc, []string{tc.key, known}, ScanOptions{Format: FormatJSON}, policy, scanapp.ActionsConfig{})
			var output enrichedJSONOutput
			if err := json.Unmarshal(stdout.finish(t), &output); err != nil {
				t.Fatal(err)
			}
			if !errors.Is(runErr, ErrScanFailPolicy) {
				t.Errorf("--fail-on %s returned %v, want ErrScanFailPolicy", tc.failOn, runErr)
			}
			if len(output.Entries) != 2 {
				t.Fatalf("got %d entries, want 2", len(output.Entries))
			}
			entries := make(map[string]enrichedJSONEntry, len(output.Entries))
			for _, e := range output.Entries {
				entries[e.PURL] = e
				if !strings.Contains(e.Error, "GitHub authentication failed") || strings.Contains(e.Error, "deps.dev") {
					t.Errorf("%s error = %q, want GitHub authentication failure only", e.PURL, e.Error)
				}
			}
			if e := entries[tc.key]; e.Verdict != tc.verdict || e.Lifecycle != tc.lifecycle || e.Reason != tc.reason {
				t.Errorf("%s got %s / %s / %q, want %s / %s / %q", tc.key, e.Verdict, e.Lifecycle, e.Reason, tc.verdict, tc.lifecycle, tc.reason)
			}
			if e := entries[known]; e.Verdict != "review" || e.Lifecycle != "Review Needed" || e.Reason != "" {
				t.Errorf("known package got %s / %s / %q", e.Verdict, e.Lifecycle, e.Reason)
			}
		})
	}
}
