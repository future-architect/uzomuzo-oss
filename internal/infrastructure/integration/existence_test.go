package integration

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	domain "github.com/future-architect/uzomuzo-oss/internal/domain/analysis"
	"github.com/future-architect/uzomuzo-oss/internal/domain/config"
	"github.com/future-architect/uzomuzo-oss/internal/infrastructure/github"
	"github.com/future-architect/uzomuzo-oss/internal/infrastructure/npmjs"
	"github.com/future-architect/uzomuzo-oss/internal/infrastructure/pypi"
)

// TestEnrichReleaseHistory_Existence pins how an npm packument response maps
// to Analysis.Existence: of the statuses, only a 404 is not_found (ADR-0043).
func TestEnrichReleaseHistory_Existence(t *testing.T) {
	t.Parallel()
	const packument = `{"name":"demo","time":{"1.0.0":"2020-01-01T00:00:00Z"},"versions":{"1.0.0":{}}}`
	for _, tc := range []struct {
		name   string
		status int
		want   domain.ExistenceStatus
	}{
		{"200 found", http.StatusOK, domain.ExistenceFound},
		{"404 not found", http.StatusNotFound, domain.ExistenceNotFound},
		{"500 unknown", http.StatusInternalServerError, domain.ExistenceUnknown},
		{"429 unknown", http.StatusTooManyRequests, domain.ExistenceUnknown},
		{"403 unknown", http.StatusForbidden, domain.ExistenceUnknown},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(tc.status)
				if tc.status == http.StatusOK {
					_, _ = w.Write([]byte(packument))
				}
			}))
			t.Cleanup(srv.Close)
			nc := npmjs.NewClient()
			nc.SetBaseURL(srv.URL)
			s := &IntegrationService{npmClient: nc}
			versioned := analysisFor("pkg:npm/demo@1.0.0", "npm")
			versionless := analysisFor("pkg:npm/demo", "npm")
			s.enrichReleaseHistory(t.Context(), map[string]*domain.Analysis{"a": versioned, "b": versionless}, false)
			want := domain.Existence{Status: tc.want, Source: domain.ExistenceSourceNpm}
			for _, a := range []*domain.Analysis{versioned, versionless} {
				if a.Existence == nil || *a.Existence != want {
					t.Errorf("%s: Existence = %+v, want %+v", a.Package.PURL, a.Existence, want)
				}
			}
		})
	}
}

// TestEnrichReleaseHistory_ExistenceCancelled pins that a scan cancelled
// before any request records no existence: nothing was asked (ADR-0043).
func TestEnrichReleaseHistory_ExistenceCancelled(t *testing.T) {
	t.Parallel()
	nc := npmjs.NewClient()
	nc.SetBaseURL("http://127.0.0.1:1")
	s := &IntegrationService{npmClient: nc}
	a := analysisFor("pkg:npm/demo", "npm")
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	s.enrichReleaseHistory(ctx, map[string]*domain.Analysis{"a": a}, false)
	if a.Existence != nil {
		t.Errorf("Existence = %+v, want nil", a.Existence)
	}
}

// TestEnrichReleaseHistory_ExistenceIdentity pins that a 200 whose packument
// does not name the requested package is unknown, while the release history
// is still recorded as before.
func TestEnrichReleaseHistory_ExistenceIdentity(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name        string
		body        string
		wantHistory bool
	}{
		{"null body", `null`, true},
		{"empty object", `{}`, true},
		{"another package", `{"name":"another-package","time":{"1.0.0":"2020-01-01T00:00:00Z"},"versions":{"1.0.0":{}}}`, true},
		{"different case", `{"name":"Demo","time":{"1.0.0":"2020-01-01T00:00:00Z"},"versions":{"1.0.0":{}}}`, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_, _ = w.Write([]byte(tc.body))
			}))
			t.Cleanup(srv.Close)
			nc := npmjs.NewClient()
			nc.SetBaseURL(srv.URL)
			s := &IntegrationService{npmClient: nc}
			a := analysisFor("pkg:npm/demo@1.0.0", "npm")
			s.enrichReleaseHistory(t.Context(), map[string]*domain.Analysis{"a": a}, false)
			want := domain.Existence{Status: domain.ExistenceUnknown, Source: domain.ExistenceSourceNpm}
			if a.Existence == nil || *a.Existence != want {
				t.Errorf("Existence = %+v, want %+v", a.Existence, want)
			}
			if (a.ReleaseHistory != nil) != tc.wantHistory {
				t.Errorf("ReleaseHistory = %+v, want present=%v", a.ReleaseHistory, tc.wantHistory)
			}
		})
	}
	// A scoped name compares under its full spelling.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"name":"@scope/pkg","time":{},"versions":{}}`))
	}))
	t.Cleanup(srv.Close)
	nc := npmjs.NewClient()
	nc.SetBaseURL(srv.URL)
	a := analysisFor("pkg:npm/%40scope/pkg", "npm")
	(&IntegrationService{npmClient: nc}).enrichReleaseHistory(t.Context(), map[string]*domain.Analysis{"a": a}, false)
	if a.Existence == nil || a.Existence.Status != domain.ExistenceFound {
		t.Errorf("scoped: Existence = %+v, want found", a.Existence)
	}
}

// redirectingServer answers every request with a redirect to target.
func redirectingServer(t *testing.T, target string) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target+r.URL.Path, http.StatusFound)
	}))
	t.Cleanup(srv.Close)
	return srv
}

// TestExistence_RedirectedNotFound pins that a 404 from a host the registry
// redirected to is unknown, not not_found, for npm and PyPI (ADR-0043).
func TestExistence_RedirectedNotFound(t *testing.T) {
	t.Parallel()
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	}))
	t.Cleanup(other.Close)
	// 127.0.0.1 and localhost are different hosts for the same listener.
	target := strings.Replace(other.URL, "127.0.0.1", "localhost", 1)
	registry := redirectingServer(t, target)

	nc := npmjs.NewClient()
	nc.SetBaseURL(registry.URL)
	n := analysisFor("pkg:npm/demo", "npm")
	(&IntegrationService{npmClient: nc}).enrichReleaseHistory(t.Context(), map[string]*domain.Analysis{"n": n}, false)
	if n.Existence == nil || n.Existence.Status != domain.ExistenceUnknown {
		t.Errorf("npm: Existence = %+v, want unknown", n.Existence)
	}

	s := newRegistryStateService(t, registry.URL)
	p := analysisFor("pkg:pypi/demo", "pypi")
	s.enrichRegistryState(t.Context(), map[string]*domain.Analysis{"p": p})
	if p.Existence == nil || p.Existence.Status != domain.ExistenceUnknown {
		t.Errorf("pypi: Existence = %+v, want unknown", p.Existence)
	}

	// A redirect on the same host still counts: the registry answered 404.
	same := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/moved/") {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		http.Redirect(w, r, "/moved"+r.URL.Path, http.StatusFound)
	}))
	t.Cleanup(same.Close)
	nc2 := npmjs.NewClient()
	nc2.SetBaseURL(same.URL)
	m := analysisFor("pkg:npm/demo", "npm")
	(&IntegrationService{npmClient: nc2}).enrichReleaseHistory(t.Context(), map[string]*domain.Analysis{"m": m}, false)
	if m.Existence == nil || m.Existence.Status != domain.ExistenceNotFound {
		t.Errorf("same-host redirect: Existence = %+v, want not_found", m.Existence)
	}
}

// TestExistence_SummaryNotFoundThenForbidden pins that a 404 from the PyPI
// summary lookup is kept when later lookups of the same project fail with 403.
func TestExistence_SummaryNotFoundThenForbidden(t *testing.T) {
	t.Parallel()
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.WriteHeader(http.StatusForbidden)
	}))
	t.Cleanup(srv.Close)
	s := newRegistryStateService(t, srv.URL)
	a := analysisFor("pkg:pypi/reqeusts", "pypi")
	a.Repository = &domain.Repository{}
	analyses := map[string]*domain.Analysis{"a": a}
	s.enrichPyPISummary(t.Context(), analyses)
	s.enrichRegistryState(t.Context(), analyses)
	if calls.Load() < 2 {
		t.Fatalf("requests = %d, want the summary and registry-state lookups", calls.Load())
	}
	want := domain.Existence{Status: domain.ExistenceNotFound, Source: domain.ExistenceSourcePyPI}
	if a.Existence == nil || *a.Existence != want {
		t.Errorf("Existence = %+v, want %+v", a.Existence, want)
	}
}

// TestEnrichRegistryState_Existence pins the PyPI mapping and that crates.io
// records no existence.
func TestEnrichRegistryState_Existence(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		status int
		want   domain.ExistenceStatus
	}{
		{"200 found", http.StatusOK, domain.ExistenceFound},
		{"404 not found", http.StatusNotFound, domain.ExistenceNotFound},
		{"500 unknown", http.StatusInternalServerError, domain.ExistenceUnknown},
		{"503 unknown", http.StatusServiceUnavailable, domain.ExistenceUnknown},
		{"429 unknown", http.StatusTooManyRequests, domain.ExistenceUnknown},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(tc.status)
				if tc.status == http.StatusOK {
					_, _ = w.Write([]byte(`{"info":{"name":"requests","yanked":false},"releases":{}}`))
				}
			}))
			t.Cleanup(srv.Close)
			s := newRegistryStateService(t, srv.URL)
			p := analysisFor("pkg:pypi/requests", "pypi")
			c := analysisFor("pkg:cargo/serde", "cargo")
			s.enrichRegistryState(context.Background(), map[string]*domain.Analysis{"p": p, "c": c})
			want := domain.Existence{Status: tc.want, Source: domain.ExistenceSourcePyPI}
			if p.Existence == nil || *p.Existence != want {
				t.Errorf("Existence = %+v, want %+v", p.Existence, want)
			}
			if c.Existence != nil {
				t.Errorf("cargo Existence = %+v, want nil", c.Existence)
			}
		})
	}
}

// TestAnalyzeFromPURLs_ExistenceOnDepsDevMiss drives the production path: a
// name deps.dev does not know and npm answers 404 for keeps its error and
// gets not_found, while a PyPI name is found and other ecosystems get no
// existence (ADR-0043).
func TestAnalyzeFromPURLs_ExistenceOnDepsDevMiss(t *testing.T) {
	t.Parallel()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.EscapedPath() {
		case "/pypi/requests/json":
			_, _ = w.Write([]byte(`{"info":{"name":"requests","yanked":false},"releases":{}}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)
	nc := npmjs.NewClient()
	nc.SetBaseURL(srv.URL)
	pc := pypi.NewClient()
	pc.SetBaseURL(srv.URL)
	pc.SetCacheTTL(0)
	svc := NewIntegrationService(github.NewClient(&config.Config{}), &stubDepsDevClient{}, WithNpmClient(nc), WithPyPIClient(pc))

	const (
		fake  = "pkg:npm/definitely-not-real-pkg-zz9"
		pyOK  = "pkg:pypi/requests"
		maven = "pkg:maven/org.example/lib@1.0"
	)
	analyses, err := svc.AnalyzeFromPURLs(t.Context(), []string{fake, pyOK, maven})
	if err != nil {
		t.Fatal(err)
	}
	if a := analyses[fake]; a.Error == nil || a.Existence == nil || a.Existence.Status != domain.ExistenceNotFound {
		t.Errorf("%s: Error = %v, Existence = %+v, want a deps.dev error and not_found", fake, a.Error, a.Existence)
	}
	if a := analyses[pyOK]; a.Existence == nil || a.Existence.Status != domain.ExistenceFound || a.Existence.Source != domain.ExistenceSourcePyPI {
		t.Errorf("%s: Existence = %+v, want found from pypi.org", pyOK, a.Existence)
	}
	if a := analyses[maven]; a.Existence != nil {
		t.Errorf("%s: Existence = %+v, want nil", maven, a.Existence)
	}
}

// TestEnrichPyPI_ExistenceCancelledAndOtherName pins that the PyPI lookups
// record nothing for a cancelled context and unknown for a response that
// names another project (ADR-0043).
func TestEnrichPyPI_ExistenceCancelledAndOtherName(t *testing.T) {
	t.Parallel()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"info":{"name":"urllib3","yanked":false},"releases":{}}`))
	}))
	t.Cleanup(srv.Close)

	t.Run("registry state other name", func(t *testing.T) {
		t.Parallel()
		s := newRegistryStateService(t, srv.URL)
		p := analysisFor("pkg:pypi/requests", "pypi")
		s.enrichRegistryState(context.Background(), map[string]*domain.Analysis{"p": p})
		want := domain.Existence{Status: domain.ExistenceUnknown, Source: domain.ExistenceSourcePyPI}
		if p.Existence == nil || *p.Existence != want {
			t.Errorf("Existence = %+v, want %+v", p.Existence, want)
		}
	})
	t.Run("summary other name", func(t *testing.T) {
		t.Parallel()
		pc := pypi.NewClient()
		pc.SetBaseURL(srv.URL)
		pc.SetCacheTTL(0)
		s := &IntegrationService{pypiClient: pc}
		a := analysisFor("pkg:pypi/requests", "pypi")
		a.Repository = &domain.Repository{}
		s.enrichPyPISummary(context.Background(), map[string]*domain.Analysis{"a": a})
		want := domain.Existence{Status: domain.ExistenceUnknown, Source: domain.ExistenceSourcePyPI}
		if a.Existence == nil || *a.Existence != want {
			t.Errorf("Existence = %+v, want %+v", a.Existence, want)
		}
	})
	t.Run("summary cancelled", func(t *testing.T) {
		t.Parallel()
		pc := pypi.NewClient()
		pc.SetBaseURL(srv.URL)
		pc.SetCacheTTL(0)
		s := &IntegrationService{pypiClient: pc}
		a := analysisFor("pkg:pypi/requests", "pypi")
		a.Repository = &domain.Repository{}
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		s.enrichPyPISummary(ctx, map[string]*domain.Analysis{"a": a})
		if a.Existence != nil {
			t.Errorf("Existence = %+v, want nil", a.Existence)
		}
	})
}

// TestExistence_RedirectedOKIsUnknown pins that a 200 delivered by another host
// is unknown, not found, for the npm packument and the PyPI summary and
// registry-state lookups, and that it cannot override a not_found (ADR-0043).
func TestExistence_RedirectedOKIsUnknown(t *testing.T) {
	t.Parallel()
	npmBody := `{"name":"demo","time":{"1.0.0":"2020-01-01T00:00:00Z"},"versions":{"1.0.0":{}}}`
	pypiBody := `{"info":{"name":"demo","version":"1.0.0","summary":"s"},"urls":[],"releases":{}}`
	redirected := func(t *testing.T, body string) *httptest.Server {
		t.Helper()
		other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte(body))
		}))
		t.Cleanup(other.Close)
		return redirectingServer(t, strings.Replace(other.URL, "127.0.0.1", "localhost", 1))
	}
	notFound := domain.Existence{Status: domain.ExistenceNotFound, Source: domain.ExistenceSourceNpm}
	pypiNotFound := domain.Existence{Status: domain.ExistenceNotFound, Source: domain.ExistenceSourcePyPI}

	t.Run("npm packument", func(t *testing.T) {
		t.Parallel()
		nc := npmjs.NewClient()
		nc.SetBaseURL(redirected(t, npmBody).URL)
		s := &IntegrationService{npmClient: nc}
		a := analysisFor("pkg:npm/demo", "npm")
		s.enrichReleaseHistory(t.Context(), map[string]*domain.Analysis{"a": a}, false)
		if a.Existence == nil || a.Existence.Status != domain.ExistenceUnknown {
			t.Errorf("Existence = %+v, want unknown", a.Existence)
		}
		prior := analysisFor("pkg:npm/demo", "npm")
		prior.Existence = &notFound
		s.enrichReleaseHistory(t.Context(), map[string]*domain.Analysis{"a": prior}, false)
		if *prior.Existence != notFound {
			t.Errorf("Existence = %+v, want not_found kept", prior.Existence)
		}
	})
	t.Run("pypi summary and registry state", func(t *testing.T) {
		t.Parallel()
		s := newRegistryStateService(t, redirected(t, pypiBody).URL)
		for name, enrich := range map[string]func(*IntegrationService, map[string]*domain.Analysis){
			"summary":        func(s *IntegrationService, m map[string]*domain.Analysis) { s.enrichPyPISummary(t.Context(), m) },
			"registry state": func(s *IntegrationService, m map[string]*domain.Analysis) { s.enrichRegistryState(t.Context(), m) },
		} {
			a := analysisFor("pkg:pypi/demo", "pypi")
			a.Repository = &domain.Repository{}
			enrich(s, map[string]*domain.Analysis{"a": a})
			if a.Existence == nil || a.Existence.Status != domain.ExistenceUnknown {
				t.Errorf("%s: Existence = %+v, want unknown", name, a.Existence)
			}
			prior := analysisFor("pkg:pypi/demo", "pypi")
			prior.Repository = &domain.Repository{}
			prior.Existence = &pypiNotFound
			enrich(s, map[string]*domain.Analysis{"a": prior})
			if *prior.Existence != pypiNotFound {
				t.Errorf("%s: Existence = %+v, want not_found kept", name, prior.Existence)
			}
		}
	})
}

// TestLookupEntry_CancelledSendsNothing pins that a lookup whose context was
// cancelled after dispatch, but before its request, sends no request and
// returns a result runPackageJobs drops, so existence stays absent (ADR-0043).
func TestLookupEntry_CancelledSendsNothing(t *testing.T) {
	t.Parallel()
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusInternalServerError)
	}))
	t.Cleanup(srv.Close)
	nc := npmjs.NewClient()
	nc.SetBaseURL(srv.URL)
	pc := pypi.NewClient()
	pc.SetBaseURL(srv.URL)
	s := &IntegrationService{npmClient: nc, pypiClient: pc}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if l, found, err := s.lookupNpmPackage(ctx, "demo"); found || err != nil || l.existence != "" {
		t.Errorf("npm: found=%v err=%v existence=%q, want false, nil, empty", found, err, l.existence)
	}
	if f, found, err := s.fetchPyPIRegistryState(ctx, "demo"); found || err != nil || f != nil {
		t.Errorf("pypi: found=%v err=%v facts=%+v, want false, nil, nil", found, err, f)
	}
	if n := hits.Load(); n != 0 {
		t.Errorf("requests sent = %d, want 0", n)
	}
}

// TestEnrichReleaseHistory_ExistenceUnpublished pins that a packument for a
// package whose every version was unpublished is not_found: npm answers 404 on
// install and the name can be registered again (ADR-0043). A packument that
// still lists a version stays found even with the marker, and one naming
// another package stays unknown.
func TestEnrichReleaseHistory_ExistenceUnpublished(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name        string
		packument   string
		want        domain.ExistenceStatus
		wantHistory bool // the 1.0.0 publish time is kept
	}{
		{"unpublished, no versions key", `{"name":"demo","time":{"created":"2020-01-01T00:00:00Z","1.0.0":"2020-01-01T00:00:00Z","unpublished":{"time":"2021-01-01T00:00:00Z","versions":["1.0.0"]}}}`, domain.ExistenceNotFound, true},
		{"unpublished, empty versions", `{"name":"demo","time":{"1.0.0":"2020-01-01T00:00:00Z","unpublished":{"time":"2021-01-01T00:00:00Z"}},"versions":{}}`, domain.ExistenceNotFound, true},
		{"marker with an installable version", `{"name":"demo","time":{"1.0.0":"2020-01-01T00:00:00Z","unpublished":{"time":"2021-01-01T00:00:00Z"}},"versions":{"1.0.0":{}}}`, domain.ExistenceFound, true},
		{"unpublished packument naming another package", `{"name":"other","time":{"unpublished":{"time":"2021-01-01T00:00:00Z"}}}`, domain.ExistenceUnknown, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_, _ = w.Write([]byte(tc.packument))
			}))
			t.Cleanup(srv.Close)
			nc := npmjs.NewClient()
			nc.SetBaseURL(srv.URL)
			s := &IntegrationService{npmClient: nc}
			versioned := analysisFor("pkg:npm/demo@1.0.0", "npm")
			versionless := analysisFor("pkg:npm/demo", "npm")
			s.enrichReleaseHistory(t.Context(), map[string]*domain.Analysis{"a": versioned, "b": versionless}, false)
			want := domain.Existence{Status: tc.want, Source: domain.ExistenceSourceNpm}
			for _, a := range []*domain.Analysis{versioned, versionless} {
				if a.Existence == nil || *a.Existence != want {
					t.Errorf("%s: Existence = %+v, want %+v", a.Package.PURL, a.Existence, want)
				}
			}
			// The release history is still recorded from the kept time entries.
			kept := versioned.ReleaseHistory != nil && !versioned.ReleaseHistory.PublishedAt["1.0.0"].IsZero()
			if kept != tc.wantHistory {
				t.Errorf("ReleaseHistory = %+v, want the 1.0.0 publish time kept: %v", versioned.ReleaseHistory, tc.wantHistory)
			}
		})
	}
}
