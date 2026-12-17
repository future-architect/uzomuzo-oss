package integration

import (
	"context"
	"maps"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	domain "github.com/future-architect/uzomuzo-oss/internal/domain/analysis"
	"github.com/future-architect/uzomuzo-oss/internal/domain/config"
	"github.com/future-architect/uzomuzo-oss/internal/infrastructure/github"
	"github.com/future-architect/uzomuzo-oss/internal/infrastructure/npmjs"
)

// TestEnrichReleaseHistory covers scoped names, one request per package,
// and the analyses that must be skipped.
func TestEnrichReleaseHistory(t *testing.T) {
	t.Parallel()
	const body = `{"time":{"1.0.0":"2020-01-01T00:00:00Z","1.0.1":"2023-01-01T00:00:00Z"},"versions":{"1.0.0":{"_npmUser":{"name":"alice"}}}}`
	var mu sync.Mutex
	paths := map[string]int{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		paths[r.URL.EscapedPath()]++
		mu.Unlock()
		switch r.URL.EscapedPath() {
		case "/left-pad", "/@scope%2Fpkg":
			_, _ = w.Write([]byte(body))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)
	nc := npmjs.NewClient()
	nc.SetBaseURL(srv.URL)
	s := &IntegrationService{npmClient: nc}

	analyses := map[string]*domain.Analysis{
		"a": analysisFor("pkg:npm/left-pad@1.0.0", "npm"),
		"b": analysisFor("pkg:npm/left-pad@1.0.1", "npm"),
		"c": analysisFor("pkg:npm/%40scope/pkg@1.0.1", "npm"),
		"d": analysisFor("pkg:npm/missing@1.0.0", "npm"),
		"e": analysisFor("pkg:pypi/requests@2.0.0", "pypi"),
		"f": analysisFor("not a purl", "npm"),
		"g": analysisFor("pkg:npm/unversioned", "npm"),
	}
	s.enrichReleaseHistory(context.Background(), analyses, false)

	for _, k := range []string{"a", "b", "c"} {
		h := analyses[k].ReleaseHistory
		if h == nil || h.Registry != domain.RegistryNpm || len(h.PublishedAt) != 2 {
			t.Errorf("%s: ReleaseHistory = %+v", k, h)
		}
	}
	for _, k := range []string{"d", "e", "f", "g"} {
		if analyses[k].ReleaseHistory != nil {
			t.Errorf("%s: want nil ReleaseHistory", k)
		}
	}
	// Two versions of one package must not share maps: an edit to one copy
	// would change the other's burst result.
	analyses["a"].ReleaseHistory.PublishedAt["9.9.9"] = time.Time{}
	delete(analyses["a"].ReleaseHistory.Installable, "1.0.0")
	analyses["a"].ReleaseHistory.PublisherKinds["1.0.0"] = domain.VersionPublisherTrustedPublishing
	if _, leaked := analyses["b"].ReleaseHistory.PublishedAt["9.9.9"]; leaked {
		t.Error("two analyses share one PublishedAt map")
	}
	if _, ok := analyses["b"].ReleaseHistory.Installable["1.0.0"]; !ok {
		t.Error("two analyses share one Installable map")
	}
	if got := analyses["b"].ReleaseHistory.PublisherKinds["1.0.0"]; got != domain.VersionPublisherOther {
		t.Errorf("two analyses share one PublisherKinds map: %q", got)
	}
	if paths["/left-pad"] != 1 {
		t.Errorf("left-pad fetched %d times, want once for two versions", paths["/left-pad"])
	}
	if paths["/@scope%2Fpkg"] != 1 {
		t.Errorf("scoped package not fetched under its full name: %v", paths)
	}
	// The versionless PURL is fetched for its package history (ADR-0042); the
	// missing one is asked and not found.
	if paths["/unversioned"] != 1 || len(paths) != 4 {
		t.Errorf("unexpected requests: %v", paths)
	}
}

// TestEnrichReleaseHistory_Versionless pins that versionless npm PURLs are
// always fetched and get a package history (ADR-0042), while ReleaseHistory is
// set for them only when the batch requests it.
func TestEnrichReleaseHistory_Versionless(t *testing.T) {
	t.Parallel()
	const (
		leftPad = "pkg:npm/left-pad"
		pinned  = "pkg:npm/left-pad@1.0.0"
		scoped  = "pkg:npm/%40scope/pkg"
		pypi    = "pkg:pypi/requests"
	)
	for _, tc := range []struct {
		name      string
		enabled   bool
		wantPaths map[string]int
	}{
		{"flag on", true, map[string]int{"/left-pad": 1, "/@scope%2Fpkg": 1}},
		{"flag off", false, map[string]int{"/left-pad": 1, "/@scope%2Fpkg": 1}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var mu sync.Mutex
			paths := map[string]int{}
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				mu.Lock()
				paths[r.URL.EscapedPath()]++
				mu.Unlock()
				_, _ = w.Write([]byte(`{"time":{"1.0.0":"2020-01-01T00:00:00Z","1.0.1":"2023-01-01T00:00:00Z"},"versions":{"1.0.1":{}}}`))
			}))
			t.Cleanup(srv.Close)
			client := npmjs.NewClient()
			client.SetBaseURL(srv.URL)
			s := &IntegrationService{npmClient: client}
			analyses := map[string]*domain.Analysis{
				leftPad: analysisFor(leftPad, "npm"),
				scoped:  analysisFor(scoped, "npm"),
				pypi:    analysisFor(pypi, "pypi"),
			}
			if tc.enabled {
				analyses[pinned] = analysisFor(pinned, "npm")
			}

			s.enrichReleaseHistory(t.Context(), analyses, tc.enabled)

			for purl, a := range analyses {
				h := a.ReleaseHistory
				if !tc.enabled || purl == pypi {
					if h != nil {
						t.Errorf("%s: ReleaseHistory = %+v, want nil", purl, h)
					}
				} else if h == nil || h.Registry != domain.RegistryNpm || len(h.PublishedAt) != 2 {
					t.Errorf("%s: ReleaseHistory = %+v, want npm history with two publish times", purl, h)
				}
				ph := a.PackageHistory
				if purl == pypi {
					if ph != nil {
						t.Errorf("%s: PackageHistory = %+v, want nil", purl, ph)
					}
					continue
				}
				want := domain.PackageHistory{Registry: domain.RegistryNpm, FirstPublished: time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC), VersionCount: 1}
				if ph == nil || *ph != want {
					t.Errorf("%s: PackageHistory = %+v, want %+v", purl, ph, want)
				}
			}
			mu.Lock()
			defer mu.Unlock()
			if !maps.Equal(paths, tc.wantPaths) {
				t.Errorf("requests = %v, want %v", paths, tc.wantPaths)
			}
		})
	}
}

// TestEnrichReleaseHistory_FetchFailureLeavesPackageHistoryNil pins that a
// failed or missing packument records no package history, so the package-age
// marker is absent rather than zero.
func TestEnrichReleaseHistory_FetchFailureLeavesPackageHistoryNil(t *testing.T) {
	t.Parallel()
	for _, status := range []int{http.StatusInternalServerError, http.StatusNotFound} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			t.Parallel()
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(status)
			}))
			t.Cleanup(srv.Close)
			nc := npmjs.NewClient()
			nc.SetBaseURL(srv.URL)
			s := &IntegrationService{npmClient: nc}
			a := analysisFor("pkg:npm/argent-cloud", "npm")
			s.enrichReleaseHistory(t.Context(), map[string]*domain.Analysis{"a": a}, false)
			if a.PackageHistory != nil || a.ReleaseHistory != nil {
				t.Errorf("PackageHistory = %+v, ReleaseHistory = %+v, want both nil", a.PackageHistory, a.ReleaseHistory)
			}
			if got := a.EvaluatePackageAge(time.Now()); got != nil {
				t.Errorf("EvaluatePackageAge = %+v, want nil", got)
			}
		})
	}
}

// TestEnrichReleaseHistory_NoClient pins the no-op without an npm client.
func TestEnrichReleaseHistory_NoClient(t *testing.T) {
	t.Parallel()
	a := analysisFor("pkg:npm/left-pad@1.0.0", "npm")
	(&IntegrationService{}).enrichReleaseHistory(context.Background(), map[string]*domain.Analysis{"a": a}, false)
	if a.ReleaseHistory != nil {
		t.Error("want nil without a client")
	}
}

// TestAnalyzeFromPURLs_PopulatesReleaseHistory drives the production path so
// that deleting the enrichReleaseHistory call in purl_batch.go fails a test.
func TestAnalyzeFromPURLs_PopulatesReleaseHistory(t *testing.T) {
	t.Parallel()
	const body = `{"time":{"1.0.0":"2020-01-01T00:00:00Z","1.0.1":"2023-01-01T00:00:00Z"},"versions":{"1.0.0":{}}}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.EscapedPath() != "/left-pad" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	nc := npmjs.NewClient()
	nc.SetBaseURL(srv.URL)
	// A tokenless GitHub client short-circuits the repository-state fetch without
	// any network call; a nil one would panic inside enhanceAnalysesWithGitHubBatch.
	svc := NewIntegrationService(github.NewClient(&config.Config{}), &stubDepsDevClient{}, WithNpmClient(nc))

	const p = "pkg:npm/left-pad@1.0.0"
	const versionless = "pkg:npm/left-pad"
	analyses, err := svc.AnalyzeFromPURLs(t.Context(), []string{p, versionless})
	if err != nil {
		t.Fatalf("AnalyzeFromPURLs failed: %v", err)
	}
	if a := analyses[versionless]; a == nil || a.ReleaseHistory != nil {
		t.Fatalf("expected an analysis without release history for %s", versionless)
	}
	// The versionless input still gets its package age through the production
	// path (ADR-0042): first publish 2020-01-01, one installable version.
	wantHistory := domain.PackageHistory{Registry: domain.RegistryNpm, FirstPublished: time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC), VersionCount: 1}
	for _, k := range []string{p, versionless} {
		if ph := analyses[k].PackageHistory; ph == nil || *ph != wantHistory {
			t.Errorf("%s: PackageHistory = %+v, want %+v", k, ph, wantHistory)
		}
	}
	a := analyses[p]
	if a == nil {
		t.Fatalf("expected an analysis for %s, got %v", p, analyses)
	}
	h := a.ReleaseHistory
	if h == nil {
		t.Fatal("expected ReleaseHistory to be populated through the production path")
	}
	want := time.Date(2023, 1, 1, 0, 0, 0, 0, time.UTC)
	if len(h.PublishedAt) != 2 || !h.PublishedAt["1.0.1"].Equal(want) {
		t.Errorf("PublishedAt = %v, want 1.0.0 and 1.0.1 (%v)", h.PublishedAt, want)
	}
	if _, ok := h.Installable["1.0.0"]; !ok || len(h.Installable) != 1 {
		t.Errorf("Installable = %v, want only 1.0.0", h.Installable)
	}
}

// TestAnalyzeFromPURLs_PopulatesMaintainers drives the production path for the
// maintainer data used by --maintainer-domain (ADR-0030): current maintainers
// are mapped with a cleaned account name and the earliest dated appearance of
// their normalized address, and two versions of one package get separate slices.
func TestAnalyzeFromPURLs_PopulatesMaintainers(t *testing.T) {
	t.Parallel()
	const body = `{
	  "time": {"1.0.0": "2020-11-11T00:00:00Z", "1.0.1": "2023-01-01T00:00:00Z"},
	  "maintainers": [{"name": "at\u001b[31miertant", "email": "A.Tiertant@Atlantis-Software.NET "}],
	  "versions": {
	    "1.0.0": {"maintainers": [{"name": "atiertant", "email": "a.tiertant@atlantis-software.net"}]},
	    "1.0.1": {"_npmUser": {"name": "atiertant", "email": "A.TIERTANT@atlantis-software.net"}}
	  }
	}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.EscapedPath() != "/node-ipc" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	nc := npmjs.NewClient()
	nc.SetBaseURL(srv.URL)
	svc := NewIntegrationService(github.NewClient(&config.Config{}), &stubDepsDevClient{}, WithNpmClient(nc))

	purls := []string{"pkg:npm/node-ipc@1.0.0", "pkg:npm/node-ipc@1.0.1", "pkg:npm/node-ipc"}
	analyses, err := svc.AnalyzeFromPURLsWithVersionlessReleaseHistory(t.Context(), purls)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range purls {
		a := analyses[p]
		if a == nil || a.ReleaseHistory == nil {
			t.Fatalf("%s: no release history", p)
		}
		m := a.ReleaseHistory.Maintainers
		if len(m) != 1 {
			t.Fatalf("%s: maintainers=%+v, want 1", p, m)
		}
		if m[0].Account != "at[31miertant" || m[0].Email != "A.Tiertant@Atlantis-Software.NET " || !m[0].FirstSeen.Equal(time.Date(2020, 11, 11, 0, 0, 0, 0, time.UTC)) {
			t.Errorf("%s: maintainer=%+v", p, m[0])
		}
		ph := a.ReleaseHistory.PublisherHistory
		latest := ph.Latest["atiertant"]
		if len(latest) != 1 || latest[0].Package != "node-ipc" || latest[0].Version != "1.0.1" || latest[0].RegistrableDomain != "atlantis-software.net" {
			t.Errorf("%s: latest publisher=%+v", p, latest)
		}
		// 1.0.0 names no publisher, so its time is a publish with no visible publisher.
		if len(ph.HiddenPublishedAt) != 1 || !ph.HiddenPublishedAt[0].Equal(time.Date(2020, 11, 11, 0, 0, 0, 0, time.UTC)) {
			t.Errorf("%s: hidden=%v", p, ph.HiddenPublishedAt)
		}
		if _, ok := ph.Maintainers["at[31miertant"]; !ok || len(ph.Maintainers) != 1 {
			t.Errorf("%s: publisher-history maintainers=%v", p, ph.Maintainers)
		}
	}
	a0, a1 := analyses[purls[0]].ReleaseHistory, analyses[purls[1]].ReleaseHistory
	a0.Maintainers[0].Account = "changed"
	a0.PublisherHistory.Latest["atiertant"][0].Version = "changed"
	a0.PublisherHistory.Latest["added"] = nil
	a0.PublisherHistory.HiddenPublishedAt[0] = time.Time{}
	a0.PublisherHistory.Maintainers["added"] = struct{}{}
	if a1.Maintainers[0].Account == "changed" {
		t.Error("two analyses share one Maintainers slice")
	}
	if a1.PublisherHistory.Latest["atiertant"][0].Version == "changed" {
		t.Error("two analyses share one per-account publish slice")
	}
	if _, ok := a1.PublisherHistory.Latest["added"]; ok {
		t.Error("two analyses share one Latest map")
	}
	if a1.PublisherHistory.HiddenPublishedAt[0].IsZero() {
		t.Error("two analyses share one HiddenPublishedAt slice")
	}
	if _, ok := a1.PublisherHistory.Maintainers["added"]; ok {
		t.Error("two analyses share one publisher-history Maintainers map")
	}
}
