package github

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/future-architect/uzomuzo-oss/internal/common"
	domain "github.com/future-architect/uzomuzo-oss/internal/domain/analysis"
	"github.com/future-architect/uzomuzo-oss/internal/domain/audit"
	"github.com/future-architect/uzomuzo-oss/internal/domain/config"
	"github.com/future-architect/uzomuzo-oss/internal/infrastructure/httpclient"
)

const (
	// notFoundBody is what GitHub returns both for a repository that does not
	// exist and for a private one the token cannot see.
	notFoundBody = `{"data":{"repository":null,"rateLimit":{"cost":1,"remaining":4999,"resetAt":"2030-01-01T00:00:00Z"}},"errors":[{"type":"NOT_FOUND","path":["repository"],"message":"Could not resolve to a Repository with the name 'o/gone'."}]}`
	foundBody    = `{"data":{"repository":{"isArchived":true,"stargazerCount":7},"rateLimit":{"cost":1,"remaining":4999,"resetAt":"2030-01-01T00:00:00Z"}}}`
)

type stubReply struct {
	status int
	body   string
	hang   bool // block until the request context ends
}

// stubGitHub answers GraphQL queries by repository name and echoes every other
// request, so the redirect lookup on github.com never reaches the network.
type stubGitHub map[string]stubReply

func (s stubGitHub) RoundTrip(req *http.Request) (*http.Response, error) {
	reply := stubReply{status: http.StatusNotFound}
	if req.URL.Path == "/graphql" {
		var q GraphQLRequest
		if err := json.NewDecoder(req.Body).Decode(&q); err != nil {
			return nil, err
		}
		name, _ := q.Variables["name"].(string)
		reply = s[name]
	}
	if reply.hang {
		<-req.Context().Done()
		return nil, req.Context().Err()
	}
	return &http.Response{StatusCode: reply.status, Body: io.NopCloser(strings.NewReader(reply.body)), Request: req, Header: make(http.Header)}, nil
}

func newStubClient(token string, stub stubGitHub) *Client {
	cfg := &config.Config{GitHub: config.GetDefaultGitHub()}
	cfg.GitHub.Token = token
	cfg.GitHub.Timeout = 200 * time.Millisecond
	c := NewClient(cfg)
	c.httpClient = httpclient.NewClient(&http.Client{Transport: stub}, httpclient.RetryConfig{RetryOn5xx: true})
	return c
}

func fetchOne(t *testing.T, c *Client, a *domain.Analysis) *domain.Analysis {
	t.Helper()
	if err := c.FetchRepositoryStates(context.Background(), map[string]*domain.Analysis{"pkg": a}); err != nil {
		t.Fatalf("FetchRepositoryStates: %v", err)
	}
	return a
}

func verdictOf(t *testing.T, a *domain.Analysis) audit.Verdict {
	t.Helper()
	res, err := domain.NewLifecycleAssessorService().Assess(context.Background(), domain.AssessmentInput{Analysis: a, Scores: a.Scores, EOL: a.EOL, Now: time.Now()})
	if err != nil {
		t.Fatalf("Assess: %v", err)
	}
	a.AxisResults = map[domain.AssessmentAxis]*domain.AssessmentResult{domain.LifecycleAxis: res}
	return audit.DeriveVerdict(a)
}

// A repository GitHub cannot find must leave the analysis exactly as a run
// without a token does, so the token never weakens a verdict.
func TestFetchRepositoryStates_NotFoundMatchesNoToken(t *testing.T) {
	const repoURL = "https://github.com/o/gone"
	tests := []struct {
		name        string
		analysis    func() *domain.Analysis
		wantVerdict audit.Verdict
	}{
		{
			name: "old release with an unpatched advisory",
			analysis: func() *domain.Analysis {
				return &domain.Analysis{
					RepoURL:    repoURL,
					Repository: &domain.Repository{URL: repoURL},
					ReleaseInfo: &domain.ReleaseInfo{StableVersion: &domain.VersionDetail{
						Version:     "6.6.6",
						PublishedAt: time.Date(2015, 1, 1, 0, 0, 0, 0, time.UTC),
						Advisories:  []domain.Advisory{{ID: "GHSA-test", CVSS3Score: 9.8}},
					}},
				}
			},
			wantVerdict: audit.VerdictReplace,
		},
		{
			name: "end of life reported by the registry",
			analysis: func() *domain.Analysis {
				return &domain.Analysis{RepoURL: repoURL, EOL: domain.EOLStatus{State: domain.EOLEndOfLife}}
			},
			wantVerdict: audit.VerdictReplace,
		},
		{
			name: "archived according to Scorecard",
			analysis: func() *domain.Analysis {
				return &domain.Analysis{RepoURL: repoURL, RepoState: &domain.RepoState{IsArchived: true}}
			},
			wantVerdict: audit.VerdictReplace,
		},
		{
			name: "package missing from deps.dev keeps its error",
			analysis: func() *domain.Analysis {
				return &domain.Analysis{RepoURL: repoURL, Error: common.NewResourceNotFoundError("package not found in deps.dev")}
			},
			wantVerdict: audit.VerdictReview,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			stub := stubGitHub{"gone": {status: http.StatusOK, body: notFoundBody}}
			without := fetchOne(t, newStubClient("", stub), tt.analysis())
			with := fetchOne(t, newStubClient("test-token", stub), tt.analysis())
			if !reflect.DeepEqual(with, without) {
				t.Errorf("analysis differs\nwith token:    %+v\nwithout token: %+v", with, without)
			}
			if got := verdictOf(t, without); got != tt.wantVerdict {
				t.Errorf("verdict without token = %q, want %q", got, tt.wantVerdict)
			}
			if got := verdictOf(t, with); got != tt.wantVerdict {
				t.Errorf("verdict with token = %q, want %q", got, tt.wantVerdict)
			}
		})
	}
}

func TestFetchRepositoryStates_LookupFailuresStayErrors(t *testing.T) {
	tests := []struct {
		name  string
		reply stubReply
		is    func(error) bool // nil: a plain fetch error
	}{
		{name: "bad token", reply: stubReply{status: http.StatusUnauthorized}, is: common.IsAuthenticationError},
		{name: "http rate limit", reply: stubReply{status: http.StatusTooManyRequests}},
		{name: "graphql points used up", reply: stubReply{status: http.StatusOK, body: `{"data":{"rateLimit":{"remaining":0}}}`}, is: common.IsRateLimitError},
		{name: "timeout", reply: stubReply{hang: true}, is: common.IsTimeoutError},
		{name: "server error", reply: stubReply{status: http.StatusBadGateway}},
		{name: "http not found", reply: stubReply{status: http.StatusNotFound}},
		{name: "forbidden", reply: stubReply{status: http.StatusOK, body: `{"data":{"repository":null},"errors":[{"type":"FORBIDDEN","path":["repository"],"message":"Resource protected by organization SAML enforcement."}]}`}},
		{name: "not found next to another error", reply: stubReply{status: http.StatusOK, body: `{"data":{"repository":null},"errors":[{"type":"NOT_FOUND","path":["repository"],"message":"Could not resolve to a Repository"},{"type":"RATE_LIMITED","message":"API rate limit exceeded"}]}`}},
		{name: "not found on a nested field", reply: stubReply{status: http.StatusOK, body: `{"data":{"repository":{"parent":null}},"errors":[{"type":"NOT_FOUND","path":["repository","parent"],"message":"Could not resolve to a node"}]}`}},
		{name: "not found wording without the type", reply: stubReply{status: http.StatusOK, body: `{"data":{"repository":null},"errors":[{"type":"INTERNAL","path":["repository"],"message":"Could not resolve to a Repository right now"}]}`}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			a := fetchOne(t, newStubClient("test-token", stubGitHub{"r": tt.reply}), &domain.Analysis{
				RepoURL: "https://github.com/o/r",
				EOL:     domain.EOLStatus{State: domain.EOLEndOfLife},
			})
			if a.Error == nil {
				t.Fatal("Error = nil, want the lookup failure")
			}
			if common.IsResourceNotFoundError(a.Error) {
				t.Errorf("Error = %v is typed as not found", a.Error)
			}
			if tt.is != nil && !tt.is(a.Error) {
				t.Errorf("Error = %#v has the wrong type", a.Error)
			}
			if got := audit.DeriveVerdict(a); got != audit.VerdictReview {
				t.Errorf("verdict = %q, want %q", got, audit.VerdictReview)
			}
		})
	}
}

func TestFetchRepositoryStates_NotFoundDoesNotAffectOtherRepos(t *testing.T) {
	var logs bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelWarn})))
	t.Cleanup(func() { slog.SetDefault(prev) })

	c := newStubClient("test-token", stubGitHub{
		"gone":   {status: http.StatusOK, body: notFoundBody},
		"found":  {status: http.StatusOK, body: foundBody},
		"broken": {status: http.StatusBadGateway},
	})
	analyses := map[string]*domain.Analysis{}
	for _, name := range []string{"gone", "found", "broken"} {
		analyses[name] = &domain.Analysis{RepoURL: "https://github.com/o/" + name}
	}
	if err := c.FetchRepositoryStates(context.Background(), analyses); err != nil {
		t.Fatalf("FetchRepositoryStates: %v", err)
	}

	if err := analyses["gone"].Error; err != nil {
		t.Errorf("gone: Error = %v, want nil", err)
	}
	if err := analyses["broken"].Error; err == nil {
		t.Error("broken: Error = nil, want the server error")
	}
	found := analyses["found"]
	if found.Error != nil {
		t.Errorf("found: Error = %v, want nil", found.Error)
	}
	if !found.IsArchived() {
		t.Error("found: IsArchived = false, want true")
	}
	if found.Repository == nil || found.Repository.StarsCount != 7 {
		t.Errorf("found: Repository = %+v, want 7 stars", found.Repository)
	}

	// The reader must be able to tell that this repository was not checked.
	if got := logs.String(); !strings.Contains(got, "https://github.com/o/gone") || strings.Contains(got, "https://github.com/o/found") {
		t.Errorf("warning must name only the repository GitHub could not find, got:\n%s", got)
	}
}
