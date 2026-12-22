package integration

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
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
	const notFound = `{"type":"NOT_FOUND","path":["repository"],"message":"Could not resolve to a Repository"}`
	tests := []struct {
		name          string
		errors        string
		wantRateLimit bool
	}{
		{name: "not found", errors: notFound},
		{name: "rate limited", errors: `{"type":"RATE_LIMITED","message":"API rate limit exceeded"}`, wantRateLimit: true},
		{name: "not found and rate limited", errors: notFound + `,{"type":"RATE_LIMITED","message":"API rate limit exceeded"}`, wantRateLimit: true},
		{name: "not found and internal error", errors: notFound + `,{"type":"INTERNAL","message":"Something went wrong"}`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				_, _ = fmt.Fprintf(w, `{"data":{"repository":null},"errors":[%s]}`, tt.errors)
			}))
			t.Cleanup(srv.Close)
			cfg := &config.Config{GitHub: config.GetDefaultGitHub()}
			cfg.GitHub.Token = "test-token"
			cfg.GitHub.Timeout = 5 * time.Second
			cfg.GitHub.BaseURL = srv.URL
			dd := &entryPathDepsDevClient{stableVersion: "1.0.0"}

			_, err := NewIntegrationService(github.NewClient(cfg), dd).AnalyzeFromGitHubURL(context.Background(), "https://github.com/example-owner/example-repo")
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
