package github

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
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
	status   int
	body     string
	location string // redirect target
	hang     bool   // block until the request context ends
}

// stubGitHub answers GraphQL queries by repository name, and requests for a
// github.com page by "/owner/repo" path. A page without an entry is a 404.
type stubGitHub map[string]stubReply

func (s stubGitHub) RoundTrip(req *http.Request) (*http.Response, error) {
	reply, ok := s[req.URL.Path]
	if !ok {
		reply = stubReply{status: http.StatusNotFound}
	}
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
	header := make(http.Header)
	if reply.location != "" {
		header.Set("Location", reply.location)
	}
	return &http.Response{StatusCode: reply.status, Body: io.NopCloser(strings.NewReader(reply.body)), Request: req, Header: header}, nil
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

func captureWarnings(t *testing.T) *bytes.Buffer {
	t.Helper()
	var logs bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelWarn})))
	t.Cleanup(func() { slog.SetDefault(prev) })
	return &logs
}

func assess(t *testing.T, a *domain.Analysis) (domain.MaintenanceStatus, audit.Verdict) {
	t.Helper()
	res, err := domain.NewLifecycleAssessorService().Assess(context.Background(), domain.AssessmentInput{Analysis: a, Scores: a.Scores, EOL: a.EOL, Now: time.Now()})
	if err != nil {
		t.Fatalf("Assess: %v", err)
	}
	a.AxisResults = map[domain.AssessmentAxis]*domain.AssessmentResult{domain.LifecycleAxis: res}
	return domain.MaintenanceStatus(res.Label), audit.DeriveVerdict(a)
}

// A repository GitHub cannot find must leave the analysis exactly as a run
// without a token does, so the token never weakens a verdict.
func TestFetchRepositoryStates_NotFoundMatchesNoToken(t *testing.T) {
	const repoURL = "https://github.com/o/gone"
	tests := []struct {
		name        string
		analysis    func() *domain.Analysis
		wantLabel   domain.MaintenanceStatus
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
			wantLabel:   domain.LabelEOLEffective,
			wantVerdict: audit.VerdictReplace,
		},
		{
			name: "end of life reported by the registry",
			analysis: func() *domain.Analysis {
				return &domain.Analysis{RepoURL: repoURL, EOL: domain.EOLStatus{State: domain.EOLEndOfLife}}
			},
			wantLabel:   domain.LabelEOLConfirmed,
			wantVerdict: audit.VerdictReplace,
		},
		{
			name: "archived according to Scorecard",
			analysis: func() *domain.Analysis {
				return &domain.Analysis{RepoURL: repoURL, RepoState: &domain.RepoState{IsArchived: true}}
			},
			wantLabel:   domain.LabelStalled,
			wantVerdict: audit.VerdictReplace,
		},
		{
			name: "package missing from deps.dev keeps its error",
			analysis: func() *domain.Analysis {
				return &domain.Analysis{RepoURL: repoURL, Repository: &domain.Repository{URL: repoURL}, Error: common.NewResourceNotFoundError("package not found in deps.dev")}
			},
			wantLabel:   domain.LabelReviewNeeded,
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
			for token, a := range map[string]*domain.Analysis{"without": without, "with": with} {
				label, verdict := assess(t, a)
				if label != tt.wantLabel || verdict != tt.wantVerdict {
					t.Errorf("%s token: %q / %q, want %q / %q", token, label, verdict, tt.wantLabel, tt.wantVerdict)
				}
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
		{name: "rate limit reported by GraphQL", reply: stubReply{status: http.StatusOK, body: `{"errors":[{"type":"RATE_LIMITED","message":"API rate limit exceeded"}]}`}, is: common.IsRateLimitError},
		{name: "forbidden", reply: stubReply{status: http.StatusOK, body: `{"data":{"repository":null},"errors":[{"type":"FORBIDDEN","path":["repository"],"message":"Resource protected by organization SAML enforcement."}]}`}},
		{name: "not found next to another error", reply: stubReply{status: http.StatusOK, body: `{"data":{"repository":null},"errors":[{"type":"NOT_FOUND","path":["repository"],"message":"Could not resolve to a Repository"},{"type":"RATE_LIMITED","message":"API rate limit exceeded"}]}`}, is: common.IsRateLimitError},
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
	logs := captureWarnings(t)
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

// GitHub's API said "not found", and the repository page decides whether the
// repository was renamed. Only a missing page confirms the answer.
func TestFetchRepositoryStates_RenameCheck(t *testing.T) {
	const newURL = "https://github.com/new-owner/found"
	found := stubReply{status: http.StatusOK, body: foundBody}
	notFound := stubReply{status: http.StatusOK, body: notFoundBody}
	redirect := stubReply{status: http.StatusMovedPermanently, location: newURL}
	page := stubReply{status: http.StatusOK}
	failed := func(err error) bool { return err != nil && !common.IsResourceNotFoundError(err) }
	none := func(err error) bool { return err == nil }

	tests := []struct {
		name         string
		repoURL      string
		stub         stubGitHub
		wantErr      func(error) bool
		wantArchived bool // foundBody is archived: proves the new repository was read
	}{
		{name: "page missing", stub: stubGitHub{}, wantErr: none},
		{name: "renamed", stub: stubGitHub{"/o/gone": redirect, "/new-owner/found": page, "found": found}, wantErr: none, wantArchived: true},
		{name: "renamed, ssh form of the URL", repoURL: "git@github.com:o/gone.git", stub: stubGitHub{"/o/gone": redirect, "/new-owner/found": page, "found": found}, wantErr: none, wantArchived: true},
		{name: "renamed, then missing", stub: stubGitHub{"/o/gone": redirect, "/new-owner/found": page, "found": notFound}, wantErr: none},
		{name: "renamed, then the API fails", stub: stubGitHub{"/o/gone": redirect, "/new-owner/found": page, "found": {status: http.StatusBadGateway}}, wantErr: failed},
		{name: "page times out", stub: stubGitHub{"/o/gone": {hang: true}}, wantErr: common.IsTimeoutError},
		{name: "page server error", stub: stubGitHub{"/o/gone": {status: http.StatusBadGateway}}, wantErr: failed},
		{name: "page rate limited", stub: stubGitHub{"/o/gone": {status: http.StatusTooManyRequests}}, wantErr: common.IsRateLimitError},
		{name: "page forbidden", stub: stubGitHub{"/o/gone": {status: http.StatusForbidden}}, wantErr: failed},
		{name: "page exists although the API found nothing", stub: stubGitHub{"/o/gone": page}, wantErr: failed},
		{name: "redirected to a page that is no repository", stub: stubGitHub{"/o/gone": {status: http.StatusFound, location: "https://github.com/login"}, "/login": page}, wantErr: failed},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tt.stub["gone"] = notFound
			repoURL := tt.repoURL
			if repoURL == "" {
				repoURL = "https://github.com/o/gone"
			}
			a := fetchOne(t, newStubClient("test-token", tt.stub), &domain.Analysis{RepoURL: repoURL})
			if !tt.wantErr(a.Error) {
				t.Errorf("Error = %v is not the expected outcome", a.Error)
			}
			if a.IsArchived() != tt.wantArchived {
				t.Errorf("IsArchived = %t, want %t", a.IsArchived(), tt.wantArchived)
			}
		})
	}
}

func TestFetchRepositoryStates_NotFoundWarning(t *testing.T) {
	repoURLs := func(n int) []string {
		urls := make([]string, n)
		for i := range urls {
			urls[i] = fmt.Sprintf("https://github.com/o/r%02d", i)
		}
		return urls
	}
	tests := []struct {
		name       string
		repoURLs   []string
		wantCount  int // 0: no warning
		wantListed int
	}{
		{name: "none", repoURLs: nil},
		{name: "ten are all listed", repoURLs: repoURLs(10), wantCount: 10, wantListed: 10},
		{name: "eleventh is only counted", repoURLs: repoURLs(11), wantCount: 11, wantListed: 10},
		{name: "spellings of one repository count once", repoURLs: []string{"https://github.com/o/r", "github.com/o/r", "git@github.com:o/r.git"}, wantCount: 1, wantListed: 1},
		{name: "credentials, query and fragment are dropped", repoURLs: []string{"https://user:example-password@github.com/o/%72?token=example-query#example-fragment"}, wantCount: 1, wantListed: 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			logs := captureWarnings(t)
			stub := stubGitHub{"found": {status: http.StatusOK, body: foundBody}, "r": {status: http.StatusOK, body: notFoundBody}}
			analyses := map[string]*domain.Analysis{"found": {RepoURL: "https://github.com/o/found"}}
			for i, u := range tt.repoURLs {
				stub[fmt.Sprintf("r%02d", i)] = stub["r"]
				analyses[u] = &domain.Analysis{RepoURL: u}
			}
			if err := newStubClient("test-token", stub).FetchRepositoryStates(context.Background(), analyses); err != nil {
				t.Fatalf("FetchRepositoryStates: %v", err)
			}

			got := logs.String()
			if tt.wantCount == 0 {
				if got != "" {
					t.Errorf("unexpected warning:\n%s", got)
				}
				return
			}
			if !strings.Contains(got, fmt.Sprintf(" count=%d ", tt.wantCount)) {
				t.Errorf("want count=%d in:\n%s", tt.wantCount, got)
			}
			if listed := strings.Count(got, "https://github.com/o/r"); listed != tt.wantListed {
				t.Errorf("listed %d repositories, want %d:\n%s", listed, tt.wantListed, got)
			}
			if strings.Contains(got, "example-") {
				t.Errorf("warning leaks parts of the original URL:\n%s", got)
			}
		})
	}
}
