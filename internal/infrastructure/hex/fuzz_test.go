package hex

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Masterminds/semver/v3"
)

// FuzzAffects checks that affects never panics on any range string hex.pm
// could send, and that an empty range list always counts as affected.
func FuzzAffects(f *testing.F) {
	for _, seed := range []string{
		">= 1.6.0-rc.0 and < 1.6.18",
		">= 1.4.1 and <= 1.5.0-pre1",
		">= 0.3.0",
		"< 1.0.6",
		"~> 1.2",
		"== 1.0.0 or == 2.0.0",
		"",
		"and and",
	} {
		f.Add(seed, "1.5.0")
	}
	f.Fuzz(func(t *testing.T, r, version string) {
		v, err := semver.NewVersion(version)
		if err != nil {
			v = nil
		}
		_ = affects([]string{r}, v)
		if !affects(nil, v) {
			t.Fatalf("affects(nil, %q) = false, want true", version)
		}
		if !affects([]string{r}, nil) {
			t.Fatalf("affects(%q, nil version) = false, want true", r)
		}
		if strings.Contains(r, "~>") && !affects([]string{r}, v) {
			t.Fatalf("affects(%q, %q) = false, want true for a ~> range", r, version)
		}
	})
}

// FuzzPackageResponse checks that arbitrary package JSON from hex.pm never
// makes GetRepoURL, GetRetirement or GetStableAdvisories panic.
func FuzzPackageResponse(f *testing.F) {
	for _, seed := range []string{
		`{"meta":{"links":{"GitHub":"https://github.com/a/b"}},"retirements":{"1.0.0":{"reason":"invalid"}}}`,
		`{"latest_stable_version":"1.5.0","security_advisories":[{"id":"GHSA-a","aliases":["EEF-a"],"cvss_score":null,"affected":[">= 1.0.0 and < 2.0.0"]}]}`,
		`{"latest_stable_version":"not-a-version","security_advisories":[{"id":"","affected":[]}]}`,
		`{}`,
		`null`,
		`[]`,
	} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, body string) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte(body))
		}))
		defer srv.Close()
		c := NewClient()
		c.SetBaseURL(srv.URL)
		ctx := context.Background()
		if u, _ := c.GetRepoURL(ctx, "pkg"); u != "" {
			rest, ok := strings.CutPrefix(u, "https://github.com/")
			parts := strings.Split(rest, "/")
			if !ok || len(parts) != 2 || parts[0] == "" || parts[1] == "" {
				t.Fatalf("GetRepoURL = %q, want https://github.com/<owner>/<repo>", u)
			}
		}
		_, _ = c.GetRetirement(ctx, "pkg", "1.0.0")
		_, _, _ = c.GetStableAdvisories(ctx, "pkg")
	})
}
