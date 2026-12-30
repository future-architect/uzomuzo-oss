package integration

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/future-architect/uzomuzo-oss/internal/common"
	"github.com/future-architect/uzomuzo-oss/internal/domain/config"
	"github.com/future-architect/uzomuzo-oss/internal/infrastructure/depsdev"
	"github.com/future-architect/uzomuzo-oss/internal/infrastructure/github"
)

// localGitHub answers requests by full URL. Any other request fails the test, so a
// regression cannot reach the network.
type localGitHub struct {
	t       *testing.T
	replies map[string][]byte
}

func (g localGitHub) RoundTrip(req *http.Request) (*http.Response, error) {
	body, ok := g.replies[req.URL.String()]
	if !ok {
		g.t.Errorf("unexpected request: %s %s", req.Method, req.URL)
		return nil, fmt.Errorf("unexpected request: %s", req.URL)
	}
	return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(bytes.NewReader(body)), Request: req, Header: make(http.Header)}, nil
}

// analyzeExampleRepo analyzes a GitHub URL input against replies, a map from URL to a
// file under the github package's testdata.
func analyzeExampleRepo(t *testing.T, dd *entryPathDepsDevClient, replies map[string]string) error {
	t.Helper()
	local := localGitHub{t: t, replies: make(map[string][]byte, len(replies))}
	for url, file := range replies {
		body, err := os.ReadFile(filepath.Join("..", "github", "testdata", file))
		if err != nil {
			t.Fatalf("read response: %v", err)
		}
		local.replies[url] = body
	}
	cfg := &config.Config{GitHub: config.GetDefaultGitHub()}
	cfg.GitHub.Token = "test-token"
	cfg.GitHub.BaseURL = "https://api.example.com"
	cfg.GitHub.MaxRetries = 0
	client := github.NewClient(cfg)
	client.SetTransport(local)
	_, err := NewIntegrationService(client, dd).AnalyzeFromGitHubURL(context.Background(), "https://github.com/example-owner/example-repo")
	return err
}

// A GitHub URL must fail when GraphQL reports a rate limit, when a NOT_FOUND error names
// the repository or its path decodes to an empty or nil slice, or when a message contains
// "Could not resolve to a Repository" or "NOT_FOUND", ignoring case. Guessing a package
// from the repository's language or name could hide the failure behind a clean verdict.
func TestAnalyzeFromGitHubURL_UnresolvedRepositoryDoesNotGuessPackage(t *testing.T) {
	tests := []struct {
		response      string
		wantRateLimit bool
	}{
		{response: "not_found"},
		{response: "rate_limited", wantRateLimit: true},
		{response: "not_found_and_rate_limited", wantRateLimit: true},
		{response: "not_found_and_internal"},
		{response: "not_found_without_path"},
		{response: "not_found_without_path_and_internal"},
		{response: "not_found_wording_only"},
		{response: "not_found_malformed_path"},
		{response: "not_found_unreadable_path"},
		{response: "not_found_unreadable_type"},
	}
	for _, tt := range tests {
		t.Run(tt.response, func(t *testing.T) {
			dd := &entryPathDepsDevClient{stableVersion: "1.0.0"}
			err := analyzeExampleRepo(t, dd, map[string]string{
				"https://api.example.com/graphql": "github_graphql/" + tt.response + ".json",
			})
			if err == nil {
				t.Error("error = nil, want the GitHub failure")
			}
			if got := common.IsRateLimitError(err); got != tt.wantRateLimit {
				t.Errorf("IsRateLimitError(%v) = %t, want %t", err, got, tt.wantRateLimit)
			}
			if len(dd.releasesFor) != 0 {
				t.Errorf("guessed packages %v, want none", dd.releasesFor)
			}
		})
	}
}

// Other errors, such as one on a nested field, still allow the fallback.
func TestAnalyzeFromGitHubURL_OtherGraphQLErrorsStillGuessPackage(t *testing.T) {
	for _, response := range []string{"not_found_nested_field", "internal_error"} {
		t.Run(response, func(t *testing.T) {
			dd := &entryPathDepsDevClient{stableVersion: "1.0.0", repoURL: "https://github.com/example-owner/example-repo"}
			err := analyzeExampleRepo(t, dd, map[string]string{
				"https://api.example.com/graphql":                                    "github_graphql/" + response + ".json",
				"https://api.example.com/repos/example-owner/example-repo/languages": "github_rest/languages_python.json",
			})
			if err != nil {
				t.Fatalf("AnalyzeFromGitHubURL: %v", err)
			}
			if want := []string{"pkg:pypi/example-repo"}; !slices.Equal(dd.releasesFor, want) {
				t.Errorf("packages asked for = %v, want %v", dd.releasesFor, want)
			}
		})
	}
}

func TestGitHubURLFallbackKeepsLookupFailureWithScorecard(t *testing.T) {
	const repo = "https://github.com/example-owner/example-repo"
	const key = "pkg:golang/github.com/example-owner/example-repo"
	dd := &identityDepsDevClient{details: map[string]*depsdev.BatchResult{
		key: {PURL: key, NotFound: true, RepoURL: repo, Project: &depsdev.Project{
			Scorecard: depsdev.ScorecardData{Checks: []depsdev.ScorecardCheckSet{
				{Name: "Maintained", Reason: "project is archived"},
			}},
		}},
	}}
	body, err := os.ReadFile(filepath.Join("..", "github", "testdata", "github_graphql", "rate_limited.json"))
	if err != nil {
		t.Fatal(err)
	}
	cfg := &config.Config{GitHub: config.GetDefaultGitHub()}
	cfg.GitHub.Token = "test-token"
	cfg.GitHub.MaxRetries = 0
	client := github.NewClient(cfg)
	client.SetTransport(localGitHub{t: t, replies: map[string][]byte{cfg.GitHub.BaseURL + "/graphql": body}})
	got, err := NewIntegrationService(client, dd).fetchAndValidateGitHubAnalysis(t.Context(), key, key, repo)
	if err != nil {
		t.Fatal(err)
	}
	if got.Error != nil || got.OriginalPURL != repo || !got.IsArchived() {
		t.Fatalf("expected archived repository fallback, got %q, archived=%t, err=%v", got.OriginalPURL, got.IsArchived(), got.Error)
	}
	if !strings.Contains(got.GetErrorMessage(), "GitHub API rate limit exceeded") {
		t.Errorf("missing GitHub rate limit failure: %q", got.GetErrorMessage())
	}
}
