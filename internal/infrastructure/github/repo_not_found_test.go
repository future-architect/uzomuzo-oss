package github

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"os"
	"path/filepath"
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

// graphQLReply serves a response from testdata/github_graphql. "not_found" is what
// GitHub returns both for a repository that does not exist and for a private one the
// token cannot see.
func graphQLReply(t *testing.T, name string) stubReply {
	t.Helper()
	body, err := os.ReadFile(filepath.Join("testdata", "github_graphql", name+".json"))
	if err != nil {
		t.Fatalf("read GraphQL response: %v", err)
	}
	return stubReply{status: http.StatusOK, body: string(body)}
}

type stubReply struct {
	status   int
	body     string
	location string // redirect target
	hang     bool   // block until the request context ends
}

// stubGitHub answers GraphQL queries under "owner/name", github.com pages under
// "/owner/repo", and pages of any other host under "host/path". A page without an
// entry is a 404; a query without one fails.
type stubGitHub map[string]stubReply

func (s stubGitHub) RoundTrip(req *http.Request) (*http.Response, error) {
	key := req.URL.Path
	if req.URL.Host != "github.com" {
		key = req.URL.Host + key
	}
	if req.URL.Path == "/graphql" {
		var q GraphQLRequest
		if err := json.NewDecoder(req.Body).Decode(&q); err != nil {
			return nil, err
		}
		key = fmt.Sprintf("%v/%v", q.Variables["owner"], q.Variables["name"])
	}
	reply, ok := s[key]
	if !ok {
		if req.URL.Path == "/graphql" {
			return nil, fmt.Errorf("unexpected GraphQL query for %s", key)
		}
		reply = stubReply{status: http.StatusNotFound}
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

func captureLogs(t *testing.T, level slog.Level) *bytes.Buffer {
	t.Helper()
	var logs bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: level})))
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
			stub := stubGitHub{"o/gone": graphQLReply(t, "not_found")}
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
		{name: "graphql points used up", reply: graphQLReply(t, "points_used_up"), is: common.IsRateLimitError},
		{name: "timeout", reply: stubReply{hang: true}, is: common.IsTimeoutError},
		{name: "server error", reply: stubReply{status: http.StatusBadGateway}},
		{name: "http not found", reply: stubReply{status: http.StatusNotFound}},
		{name: "rate limit reported by GraphQL", reply: graphQLReply(t, "rate_limited"), is: common.IsRateLimitError},
		{name: "forbidden", reply: graphQLReply(t, "forbidden")},
		{name: "not found next to a rate limit", reply: graphQLReply(t, "not_found_and_rate_limited"), is: common.IsRateLimitError},
		{name: "not found next to another error", reply: graphQLReply(t, "not_found_and_internal")},
		{name: "not found without a path", reply: graphQLReply(t, "not_found_without_path")},
		{name: "not found with a malformed path", reply: graphQLReply(t, "not_found_malformed_path")},
		{name: "not found with an unreadable path", reply: graphQLReply(t, "not_found_unreadable_path")},
		{name: "not found with an unreadable type", reply: graphQLReply(t, "not_found_unreadable_type")},
		{name: "not found on a nested field", reply: graphQLReply(t, "not_found_nested_field")},
		{name: "not found wording without the type", reply: graphQLReply(t, "not_found_wording_only")},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			a := fetchOne(t, newStubClient("test-token", stubGitHub{"o/r": tt.reply}), &domain.Analysis{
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
	logs := captureLogs(t, slog.LevelWarn)
	c := newStubClient("test-token", stubGitHub{
		"o/gone":   graphQLReply(t, "not_found"),
		"o/found":  graphQLReply(t, "found_archived"),
		"o/broken": {status: http.StatusBadGateway},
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

// After the API answers "not found", the repository page tells whether the repository
// was renamed. Each row is one page result; the columns are what the API answers for
// the new location. "Missing" needs every source to agree.
func TestFetchRepositoryStates_RenameCheck(t *testing.T) {
	type outcome string
	const (
		read    outcome = "new repository read"
		missing outcome = "repository missing"
		failed  outcome = "lookup failed"
	)
	ok := stubReply{status: http.StatusOK}
	notFound := stubReply{status: http.StatusNotFound}
	forbidden := stubReply{status: http.StatusForbidden}
	badGateway := stubReply{status: http.StatusBadGateway}
	to := func(url string) stubReply { return stubReply{status: http.StatusMovedPermanently, location: url} }
	renamed := to("https://github.com/new-owner/new-repo")

	pages := []struct {
		name                             string
		stub                             stubGitHub
		apiFinds, apiNotFound, apiFailed outcome
	}{
		{"404", stubGitHub{"/o/gone": notFound}, missing, missing, missing},
		{"200", stubGitHub{"/o/gone": ok}, failed, failed, failed},
		{"403", stubGitHub{"/o/gone": forbidden}, failed, failed, failed},
		{"429", stubGitHub{"/o/gone": {status: http.StatusTooManyRequests}}, failed, failed, failed},
		{"5xx", stubGitHub{"/o/gone": badGateway}, failed, failed, failed},
		{"timeout", stubGitHub{"/o/gone": {hang: true}}, failed, failed, failed},
		{"redirect to a new name, 404", stubGitHub{"/o/gone": renamed, "/new-owner/new-repo": notFound}, read, missing, failed},
		{"redirect to a new name, 200", stubGitHub{"/o/gone": renamed, "/new-owner/new-repo": ok}, read, failed, failed},
		{"redirect to a new name, 403", stubGitHub{"/o/gone": renamed, "/new-owner/new-repo": forbidden}, read, failed, failed},
		{"redirect to a new name, 5xx", stubGitHub{"/o/gone": renamed, "/new-owner/new-repo": badGateway}, failed, failed, failed},
		{"redirect to a new name with .git, 404", stubGitHub{"/o/gone": to("https://github.com/new-owner/new-repo.git")}, read, missing, failed},
		{"redirect to a new name with .git, 200", stubGitHub{"/o/gone": to("https://github.com/new-owner/new-repo.git"), "/new-owner/new-repo.git": ok}, read, failed, failed},
		{"redirect to the same name, 404", stubGitHub{"/o/gone": to("https://www.github.com/O/Gone")}, missing, missing, missing},
		{"redirect to the same name, 200", stubGitHub{"/o/gone": to("https://www.github.com/O/Gone"), "www.github.com/O/Gone": ok}, failed, failed, failed},
		{"redirect to another host, 404", stubGitHub{"/o/gone": to("https://example.com/new-owner/new-repo")}, failed, failed, failed},
		{"redirect to another host, 200", stubGitHub{"/o/gone": to("https://example.com/new-owner/new-repo"), "example.com/new-owner/new-repo": ok}, failed, failed, failed},
		{"redirect to a login page, 200", stubGitHub{"/o/gone": to("https://github.com/login"), "/login": ok}, failed, failed, failed},
		{"redirect to an SSO page, 200", stubGitHub{"/o/gone": to("https://github.com/orgs/example/sso"), "/orgs/example/sso": ok}, failed, failed, failed},
		{"redirect to an SSO page, 404", stubGitHub{"/o/gone": to("https://github.com/orgs/example/sso")}, failed, failed, failed},
	}
	for _, page := range pages {
		for _, api := range []struct {
			name  string
			reply stubReply
			want  outcome
		}{
			{"API finds it", graphQLReply(t, "found_archived"), page.apiFinds},
			{"API does not find it", graphQLReply(t, "not_found"), page.apiNotFound},
			{"API fails", badGateway, page.apiFailed},
		} {
			t.Run(page.name+"/"+api.name, func(t *testing.T) {
				stub := maps.Clone(page.stub)
				stub["o/gone"] = graphQLReply(t, "not_found")
				stub["new-owner/new-repo"] = api.reply
				stub["new-owner/new-repo.git"] = graphQLReply(t, "not_found")
				stub["orgs/example"] = api.reply // what a careless reading of the SSO address asks for
				a := fetchOne(t, newStubClient("test-token", stub), &domain.Analysis{RepoURL: "https://github.com/o/gone"})

				got := missing
				switch {
				case a.Error != nil:
					got = failed
				case a.IsArchived(): // only the new repository is archived
					got = read
				}
				if got != api.want {
					t.Errorf("got %q (Error = %v), want %q", got, a.Error, api.want)
				}
				if common.IsResourceNotFoundError(a.Error) {
					t.Errorf("Error = %v is typed as not found", a.Error)
				}
			})
		}
	}
}

func TestFetchRepositoryStates_RenameCheckKeepsErrorType(t *testing.T) {
	for name, tt := range map[string]struct {
		page stubReply
		is   func(error) bool
	}{
		"timeout":    {stubReply{hang: true}, common.IsTimeoutError},
		"rate limit": {stubReply{status: http.StatusTooManyRequests}, common.IsRateLimitError},
	} {
		t.Run(name, func(t *testing.T) {
			stub := stubGitHub{"o/gone": graphQLReply(t, "not_found"), "/o/gone": tt.page}
			a := fetchOne(t, newStubClient("test-token", stub), &domain.Analysis{RepoURL: "https://github.com/o/gone"})
			if !tt.is(a.Error) {
				t.Errorf("Error = %#v has the wrong type", a.Error)
			}
		})
	}
}

// Every accepted spelling must lead to the page of the same repository.
func TestFetchRepositoryStates_RenameCheckAcceptsURLForms(t *testing.T) {
	for _, repoURL := range []string{
		"https://github.com/o/gone",
		"git@github.com:o/gone.git",
		"github.com/o/gone",
		"www.github.com/o/gone",
		"GitHub.COM/o/gone",
		"https://github.com/o/%67one",
		"github.com/o/%67one",
		"//github.com/o/gone",
		"//github.com/o/%67one",
		"//www.github.com/o/gone",
	} {
		t.Run(repoURL, func(t *testing.T) {
			stub := stubGitHub{
				"o/gone":              graphQLReply(t, "not_found"),
				"o/%67one":            graphQLReply(t, "not_found"),
				"github.com/o":        graphQLReply(t, "not_found"),
				"www.github.com/o":    graphQLReply(t, "not_found"),
				"/o/gone":             {status: http.StatusMovedPermanently, location: "https://github.com/new-owner/new-repo"},
				"/new-owner/new-repo": {status: http.StatusOK},
				"new-owner/new-repo":  graphQLReply(t, "found_archived"),
			}
			a := fetchOne(t, newStubClient("test-token", stub), &domain.Analysis{RepoURL: repoURL})
			if a.Error != nil || !a.IsArchived() {
				t.Errorf("Error = %v, IsArchived = %t, want the new repository", a.Error, a.IsArchived())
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
		{name: "letter case does not make another repository", repoURLs: []string{"https://github.com/o/r", "https://github.com/O/R"}, wantCount: 1, wantListed: 1},
		{name: "credentials, query and fragment are dropped", repoURLs: []string{"https://user:example-password@github.com/o/%72?token=example-query#example-fragment"}, wantCount: 1, wantListed: 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			logs := captureLogs(t, slog.LevelDebug)
			notFound := graphQLReply(t, "not_found")
			stub := stubGitHub{"o/found": graphQLReply(t, "found_archived"), "o/r": notFound, "O/R": notFound}
			analyses := map[string]*domain.Analysis{"found": {RepoURL: "https://github.com/o/found"}}
			for i, u := range tt.repoURLs {
				stub[fmt.Sprintf("o/r%02d", i)] = notFound
				analyses[u] = &domain.Analysis{RepoURL: u}
			}
			if err := newStubClient("test-token", stub).FetchRepositoryStates(context.Background(), analyses); err != nil {
				t.Fatalf("FetchRepositoryStates: %v", err)
			}

			if strings.Contains(logs.String(), "example-") {
				t.Errorf("logs leak parts of the original URL:\n%s", logs)
			}
			var got string
			for line := range strings.Lines(logs.String()) {
				if strings.Contains(line, "level=WARN") {
					got += line
				}
			}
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
			if !strings.Contains(got, "msg=github_repositories_not_found ") || !strings.Contains(got, "not visible to this token") {
				t.Errorf("want the event name and the explanation in:\n%s", got)
			}
		})
	}
}
