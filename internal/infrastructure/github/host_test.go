package github

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"

	domain "github.com/future-architect/uzomuzo-oss/internal/domain/analysis"
	"github.com/future-architect/uzomuzo-oss/internal/domain/config"
	"github.com/future-architect/uzomuzo-oss/internal/infrastructure/httpclient"
)

type countingTransport struct {
	calls   int
	queried []string // "owner/name" of each GraphQL query
}

func (t *countingTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	t.calls++
	if req.URL.Path == "/graphql" {
		var q GraphQLRequest
		if err := json.NewDecoder(req.Body).Decode(&q); err != nil {
			return nil, err
		}
		t.queried = append(t.queried, fmt.Sprintf("%v/%v", q.Variables["owner"], q.Variables["name"]))
	}
	return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader("ok")), Request: req, Header: make(http.Header)}, nil
}

func TestFetchRepositoryStatesFiltersByGitHubHost(t *testing.T) {
	tests := []struct {
		name      string
		repoURL   string
		wantFetch bool
	}{
		{"https", "https://github.com/o/r", true},
		{"git plus https", "git+https://github.com/o/r.git", true},
		{"scp", "git@github.com:o/r.git", true},
		{"ssh", "ssh://git@github.com/o/r", true},
		{"port", "https://github.com:443/o/r", true},
		{"www", "https://www.github.com/o/r", true},
		{"scheme-less github", "github.com/o/r", true},
		{"scheme-less www", "www.github.com/o/r", true},
		{"protocol-relative", "//github.com/o/r", true},
		{"protocol-relative other host", "//example.com/o/r", false},
		{"scheme-less mixed case", "GitHub.COM/o/r", true},
		{"gitlab", "gitlab.com/o/r", false},
		{"golang vanity", "golang.org/x/net", false},
		{"bare owner repo", "o/r", false},
		{"https gitlab", "https://gitlab.com/o/r", false},
		{"decoy prefix", "https://notgithub.com/o/r", false},
		{"decoy suffix", "https://github.com.evil.example/o/r", false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			cfg := &config.Config{GitHub: config.GetDefaultGitHub()}
			cfg.GitHub.Token = "test-token"
			transport := &countingTransport{}
			c := NewClient(cfg)
			c.httpClient = httpclient.NewClient(&http.Client{Transport: transport}, httpclient.DefaultRetryConfig())
			_ = c.FetchRepositoryStates(context.Background(), map[string]*domain.Analysis{
				"repo": {RepoURL: tc.repoURL},
			})
			if fetched := transport.calls > 0; fetched != tc.wantFetch {
				t.Fatalf("FetchRepositoryStates(%q) made %d requests, want fetch %t", tc.repoURL, transport.calls, tc.wantFetch)
			}
			var want []string
			if tc.wantFetch {
				want = []string{"o/r"}
			}
			if !slices.Equal(transport.queried, want) {
				t.Errorf("queried repositories = %v, want %v", transport.queried, want)
			}
		})
	}
}

func TestNormalizeRepoURLRequiresGitHubHost(t *testing.T) {
	transport := &countingTransport{}
	c := &Client{httpClient: httpclient.NewClient(&http.Client{Transport: transport}, httpclient.DefaultRetryConfig())}
	tests := []struct {
		input     string
		wantCalls int
		want      string
		wantErr   bool
	}{
		{"https://notgithub.com/o/r", 0, "", true},
		{"https://github.com.evil.example/o/r", 0, "", true},
		{"https://github.com/o/r", 1, "https://github.com/o/r", false},
	}
	for _, tc := range tests {
		before := transport.calls
		finalURL, _, err := c.normalizeRepoURL(context.Background(), tc.input)
		got := ""
		if finalURL != nil {
			got = finalURL.String()
		}
		if (err != nil) != tc.wantErr {
			t.Errorf("normalizeRepoURL(%q) error = %v, want error %t", tc.input, err, tc.wantErr)
		}
		if calls := transport.calls - before; calls != tc.wantCalls {
			t.Errorf("normalizeRepoURL(%q) made %d requests, want %d", tc.input, calls, tc.wantCalls)
		}
		if got != tc.want {
			t.Errorf("normalizeRepoURL(%q) = %q, want %q", tc.input, got, tc.want)
		}
	}
}
