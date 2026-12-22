package integration

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/future-architect/uzomuzo-oss/internal/common"
	"github.com/future-architect/uzomuzo-oss/internal/domain/config"
	"github.com/future-architect/uzomuzo-oss/internal/infrastructure/github"
)

// A GitHub URL whose repository lookup was rate limited, or came back "not
// found" next to another error, must fail. Guessing a package from the
// repository's language or name could hide the failure behind a clean verdict.
func TestAnalyzeFromGitHubURL_UnresolvedRepositoryDoesNotGuessPackage(t *testing.T) {
	tests := []struct {
		response      string // file in the github package's testdata/github_graphql
		wantRateLimit bool
	}{
		{response: "not_found"},
		{response: "rate_limited", wantRateLimit: true},
		{response: "not_found_and_rate_limited", wantRateLimit: true},
		{response: "not_found_and_internal"},
		{response: "not_found_without_path"},
		{response: "not_found_without_path_and_internal"},
	}
	for _, tt := range tests {
		t.Run(tt.response, func(t *testing.T) {
			body, err := os.ReadFile(filepath.Join("..", "github", "testdata", "github_graphql", tt.response+".json"))
			if err != nil {
				t.Fatalf("read GraphQL response: %v", err)
			}
			// BaseURL also covers the REST language lookup, the first step of a guess.
			var otherPaths []string
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/graphql" {
					otherPaths = append(otherPaths, r.URL.Path)
					http.NotFound(w, r)
					return
				}
				_, _ = w.Write(body)
			}))
			t.Cleanup(srv.Close)
			cfg := &config.Config{GitHub: config.GetDefaultGitHub()}
			cfg.GitHub.Token = "test-token"
			cfg.GitHub.Timeout = 5 * time.Second
			cfg.GitHub.BaseURL = srv.URL
			dd := &entryPathDepsDevClient{stableVersion: "1.0.0"}

			_, err = NewIntegrationService(github.NewClient(cfg), dd).AnalyzeFromGitHubURL(context.Background(), "https://github.com/example-owner/example-repo")
			if err == nil {
				t.Error("error = nil, want the GitHub failure")
			}
			if got := common.IsRateLimitError(err); got != tt.wantRateLimit {
				t.Errorf("IsRateLimitError(%v) = %t, want %t", err, got, tt.wantRateLimit)
			}
			if len(otherPaths) != 0 {
				t.Errorf("requests besides GraphQL: %v, want none", otherPaths)
			}
			if len(dd.releasesFor) != 0 {
				t.Errorf("guessed packages %v, want none", dd.releasesFor)
			}
		})
	}
}

// Errors on fields below the repository still allow the fallback: the repository exists.
func TestAnalyzeFromGitHubURL_NestedNotFoundStillGuessesPackage(t *testing.T) {
	body, err := os.ReadFile(filepath.Join("..", "github", "testdata", "github_graphql", "not_found_nested_field.json"))
	if err != nil {
		t.Fatalf("read GraphQL response: %v", err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/repos/example-owner/example-repo/languages" {
			_, _ = w.Write([]byte(`{"Python":100}`))
			return
		}
		_, _ = w.Write(body)
	}))
	t.Cleanup(srv.Close)
	cfg := &config.Config{GitHub: config.GetDefaultGitHub()}
	cfg.GitHub.Token = "test-token"
	cfg.GitHub.Timeout = 5 * time.Second
	cfg.GitHub.BaseURL = srv.URL
	dd := &entryPathDepsDevClient{stableVersion: "1.0.0", repoURL: "https://github.com/example-owner/example-repo"}

	if _, err := NewIntegrationService(github.NewClient(cfg), dd).AnalyzeFromGitHubURL(context.Background(), "https://github.com/example-owner/example-repo"); err != nil {
		t.Fatalf("AnalyzeFromGitHubURL: %v", err)
	}
	if want := []string{"pkg:pypi/example-repo"}; !slices.Equal(dd.releasesFor, want) {
		t.Errorf("packages asked for = %v, want %v", dd.releasesFor, want)
	}
}
