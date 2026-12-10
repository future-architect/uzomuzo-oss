package hex

import (
	"context"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	"github.com/Masterminds/semver/v3"
)

func TestClient(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/packages/cowlib" {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte(`{"meta":{"links":{"Docs":"https://ninenines.eu/docs","Github":"https://github.com/ninenines/cowlib"}},
			"retirements":{"2.7.1":{"reason":"invalid","message":"bad .app"}}}`))
	}))
	defer srv.Close()
	c := NewClient()
	c.SetBaseURL(srv.URL)
	ctx := context.Background()

	if got, err := c.GetRepoURL(ctx, "CowLib"); err != nil || got != "https://github.com/ninenines/cowlib" {
		t.Fatalf("GetRepoURL = %q, %v", got, err)
	}
	if r, err := c.GetRetirement(ctx, "cowlib", "2.7.1"); err != nil || r == nil || r.Reason != "invalid" {
		t.Fatalf("retired release: %+v, %v", r, err)
	}
	if r, err := c.GetRetirement(ctx, "cowlib", "2.21.0"); err != nil || r != nil {
		t.Fatalf("live release: %+v, %v", r, err)
	}
	if got, err := c.GetRepoURL(ctx, "missing"); err != nil || got != "" {
		t.Fatalf("404: %q, %v", got, err)
	}
}

func TestGetRepoURL_LabelChoice(t *testing.T) {
	tests := []struct {
		name  string
		links string
		want  string
	}{
		{"sponsor label sorts before GitHub", `{"Funding":"https://github.com/sponsors/essen","GitHub":"https://github.com/ninenines/cowlib"}`, "https://github.com/ninenines/cowlib"},
		{"changelog blob link sorts before GitHub", `{"Changelog":"https://github.com/other/fork/blob/main/CHANGELOG.md","GitHub":"https://github.com/elixir-plug/plug"}`, "https://github.com/elixir-plug/plug"},
		{"only a blob link, trimmed to owner/repo", `{"Changelog":"https://github.com/elixir-plug/plug/blob/main/CHANGELOG.md"}`, "https://github.com/elixir-plug/plug"},
		{"only a sponsor link", `{"Sponsor":"https://github.com/sponsors/essen"}`, ""},
		{"only a GitHub user page", `{"Author":"https://github.com/users/essen/projects"}`, ""},
		{"only a marketplace page", `{"CI":"https://github.com/marketplace/actions/setup-beam"}`, ""},
		{"GitHub page owner in mixed case", `{"Sponsor":"https://github.com/Sponsors/essen"}`, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_, _ = w.Write([]byte(`{"meta":{"links":` + tt.links + `}}`))
			}))
			defer srv.Close()
			c := NewClient()
			c.SetBaseURL(srv.URL)
			got, err := c.GetRepoURL(context.Background(), "pkg")
			if err != nil {
				t.Fatalf("GetRepoURL error: %v", err)
			}
			if got != tt.want {
				t.Errorf("GetRepoURL = %q, want %q", got, tt.want)
			}
		})
	}
}

// TestGithubRepoURL_RejectsGitHubPages pins every GitHub site path that
// githubRepoURL refuses to take as an owner.
func TestGithubRepoURL_RejectsGitHubPages(t *testing.T) {
	for _, owner := range []string{"sponsors", "orgs", "users", "apps", "marketplace", "topics", "features", "collections",
		"advisories", "settings", "about", "enterprise", "login"} {
		t.Run(owner, func(t *testing.T) {
			if got := githubRepoURL("https://github.com/" + owner + "/x"); got != "" {
				t.Errorf("githubRepoURL(%q) = %q, want empty", owner, got)
			}
		})
	}
	if got := githubRepoURL("https://github.com/elixir-plug/plug/tree/main"); got != "https://github.com/elixir-plug/plug" {
		t.Errorf("githubRepoURL(repo tree link) = %q", got)
	}
}

func TestGetStableAdvisories(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"latest_stable_version":"1.5.0","security_advisories":[
			{"id":"EEF-CVE-2026-1","aliases":["CVE-2026-1","GHSA-aaaa"],"cvss_score":8.2,"affected":[">= 1.0.0 and < 2.0.0"]},
			{"id":"GHSA-aaaa","aliases":["CVE-2026-1","EEF-CVE-2026-1"],"cvss_score":8.2,"affected":[">= 1.0.0 and < 2.0.0"]},
			{"id":"GHSA-fixed","aliases":["CVE-2026-2"],"cvss_score":9.8,"affected":["< 1.4.0", ">= 2.0.0 and < 2.1.0"]},
			{"id":"GHSA-gone","aliases":[],"withdrawn_at":"2026-01-01T00:00:00Z","affected":["< 9.0.0"]},
			{"id":"EEF-CVE-2026-3","aliases":["CVE-2026-3"],"cvss_score":2.1,"affected":["< 1.2.0", ">= 1.5.0 and < 1.5.1"]}]}`))
	}))
	defer srv.Close()
	c := NewClient()
	c.SetBaseURL(srv.URL)

	version, advs, err := c.GetStableAdvisories(context.Background(), "pkg")
	if err != nil || version != "1.5.0" {
		t.Fatalf("version = %q, err = %v", version, err)
	}
	var ids []string
	for _, a := range advs {
		ids = append(ids, a.ID)
	}
	// GHSA wins over its EEF alias; fixed ranges and withdrawn records drop out.
	if want := []string{"GHSA-aaaa", "EEF-CVE-2026-3"}; !slices.Equal(ids, want) {
		t.Fatalf("ids = %v, want %v", ids, want)
	}
}

// TestAffects pins how ranges copied from live hex.pm advisories (phoenix,
// earmark) are read against a latest stable release.
func TestAffects(t *testing.T) {
	phoenix := []string{">= 1.2.0 and < 1.5.16", ">= 1.6.0-rc.0 and < 1.6.18", ">= 1.7.0-rc.0 and < 1.7.25", ">= 1.8.0-rc.0 and < 1.8.17"}
	tests := []struct {
		name    string
		ranges  []string
		version string
		want    bool
	}{
		{"last affected release", phoenix, "1.8.16", true},
		{"first fixed release", phoenix, "1.8.17", false},
		{"release in an older affected line", phoenix, "1.6.17", true},
		{"prerelease upper bound includes the stable line below it", []string{">= 1.4.1 and <= 1.5.0-pre1"}, "1.4.50", true},
		{"open-ended range", []string{">= 0.3.0"}, "1.4.0", true},
		{"no ranges", nil, "1.0.0", true},
		{"unparseable range", []string{">= 1.0 and garbage"}, "2.0.0", true},
		{"Elixir ~> range counts as affected", []string{"~> 1.2"}, "1.5.0", true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := affects(tt.ranges, semver.MustParse(tt.version)); got != tt.want {
				t.Errorf("affects(%v, %s) = %v, want %v", tt.ranges, tt.version, got, tt.want)
			}
		})
	}
}
