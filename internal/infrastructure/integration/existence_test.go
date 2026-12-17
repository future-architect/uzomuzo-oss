package integration

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	domain "github.com/future-architect/uzomuzo-oss/internal/domain/analysis"
	"github.com/future-architect/uzomuzo-oss/internal/domain/config"
	"github.com/future-architect/uzomuzo-oss/internal/infrastructure/github"
	"github.com/future-architect/uzomuzo-oss/internal/infrastructure/npmjs"
	"github.com/future-architect/uzomuzo-oss/internal/infrastructure/pypi"
)

// TestEnrichReleaseHistory_Existence pins how an npm packument response maps
// to Analysis.Existence: only a 404 is not_found (ADR-0042).
func TestEnrichReleaseHistory_Existence(t *testing.T) {
	t.Parallel()
	const packument = `{"time":{"1.0.0":"2020-01-01T00:00:00Z"},"versions":{"1.0.0":{}}}`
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
// before the request reports unknown, not not_found.
func TestEnrichReleaseHistory_ExistenceCancelled(t *testing.T) {
	t.Parallel()
	nc := npmjs.NewClient()
	nc.SetBaseURL("http://127.0.0.1:1")
	s := &IntegrationService{npmClient: nc}
	a := analysisFor("pkg:npm/demo", "npm")
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	s.enrichReleaseHistory(ctx, map[string]*domain.Analysis{"a": a}, false)
	if a.Existence == nil || a.Existence.Status != domain.ExistenceUnknown {
		t.Errorf("Existence = %+v, want unknown", a.Existence)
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
// existence (ADR-0042).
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
