package eolevaluator

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	domain "github.com/future-architect/uzomuzo-oss/internal/domain/analysis"
	"github.com/future-architect/uzomuzo-oss/internal/infrastructure/npmjs"
	"github.com/future-architect/uzomuzo-oss/internal/infrastructure/pypi"
)

// TestEvaluator_NpmDeprecationRecordsExistence pins that the deprecation
// check's packument request records existence (ADR-0043), including the
// conflicting sequence where an earlier lookup saw a 404.
func TestEvaluator_NpmDeprecationRecordsExistence(t *testing.T) {
	const p = "pkg:npm/demo@1.0.0"
	for _, tc := range []struct {
		name  string
		prior *domain.Existence
		npm   *fakeNpmClient
		want  domain.ExistenceStatus
	}{
		{"earlier 404, now a valid packument", &domain.Existence{Status: domain.ExistenceNotFound, Source: domain.ExistenceSourceNpm},
			&fakeNpmClient{info: &npmjs.DeprecationInfo{Name: "demo"}, found: true}, domain.ExistenceFound},
		{"404", nil, &fakeNpmClient{}, domain.ExistenceNotFound},
		{"error", nil, &fakeNpmClient{err: errors.New("npm HTTP 503")}, domain.ExistenceUnknown},
		{"packument for another package", nil, &fakeNpmClient{info: &npmjs.DeprecationInfo{Name: "another-package"}, found: true}, domain.ExistenceUnknown},
		{"packument without a name", nil, &fakeNpmClient{info: &npmjs.DeprecationInfo{}, found: true}, domain.ExistenceUnknown},
		{"every version unpublished", nil, &fakeNpmClient{info: &npmjs.DeprecationInfo{Name: "demo", Unpublished: true, PackageUnpublished: true}, found: true}, domain.ExistenceNotFound},
		{"unpublished packument for another package", nil, &fakeNpmClient{info: &npmjs.DeprecationInfo{Name: "other", Unpublished: true, PackageUnpublished: true}, found: true}, domain.ExistenceUnknown},
		{"unpublished packument from another host", nil, &fakeNpmClient{info: &npmjs.DeprecationInfo{Name: "demo", Unpublished: true, PackageUnpublished: true, FromOtherHost: true}, found: true}, domain.ExistenceUnknown},
		{"earlier 404 is kept over a failed request", &domain.Existence{Status: domain.ExistenceNotFound, Source: domain.ExistenceSourceNpm},
			&fakeNpmClient{err: errors.New("npm HTTP 429")}, domain.ExistenceNotFound},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ev := NewEvaluator(nil)
			ev.SetMaxWorkers(1)
			ev.SetNpmClient(tc.npm)
			a := &domain.Analysis{OriginalPURL: p, EffectivePURL: p, Package: &domain.Package{PURL: p, Ecosystem: "npm", Version: "1.0.0"}, Existence: tc.prior}
			if _, err := ev.EvaluateBatch(context.Background(), map[string]*domain.Analysis{"k": a}); err != nil {
				t.Fatal(err)
			}
			if a.Existence == nil || a.Existence.Status != tc.want || a.Existence.Source != domain.ExistenceSourceNpm {
				t.Fatalf("Existence = %+v, want %s from npm", a.Existence, tc.want)
			}
		})
	}
}

// TestEvaluator_PyPIVersionLevelExistence pins both directions: a version
// PyPI serves promotes a project-level 404 to found, and a version-level 404
// never records not_found (ADR-0043).
func TestEvaluator_PyPIVersionLevelExistence(t *testing.T) {
	for _, tc := range []struct {
		name          string
		purl          string
		projectStatus int
		versionStatus int
		want          *domain.Existence
	}{
		{"project 404, version 200", "pkg:pypi/requests@2.31.0", http.StatusNotFound, http.StatusOK,
			&domain.Existence{Status: domain.ExistenceFound, Source: domain.ExistenceSourcePyPI}},
		{"project 200, version 404", "pkg:pypi/requests@0.0.0", http.StatusOK, http.StatusNotFound,
			&domain.Existence{Status: domain.ExistenceFound, Source: domain.ExistenceSourcePyPI}},
		{"project 503, version 404", "pkg:pypi/requests@0.0.0", http.StatusServiceUnavailable, http.StatusNotFound,
			&domain.Existence{Status: domain.ExistenceUnknown, Source: domain.ExistenceSourcePyPI}},
		{"namespaced PURL records nothing from the version", "pkg:pypi/ns/requests@2.31.0", http.StatusServiceUnavailable, http.StatusOK, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				// /pypi/<name>/json is the project; /pypi/<name>/<version>/json the version.
				if strings.Count(strings.Trim(r.URL.Path, "/"), "/") == 2 {
					w.WriteHeader(tc.projectStatus)
					if tc.projectStatus == http.StatusOK {
						_, _ = w.Write([]byte(`{"info":{"name":"requests","classifiers":[]},"releases":{}}`))
					}
					return
				}
				w.WriteHeader(tc.versionStatus)
				if tc.versionStatus == http.StatusOK {
					_, _ = w.Write([]byte(`{"info":{"name":"requests","version":"2.31.0","yanked":false},"urls":[]}`))
				}
			}))
			defer srv.Close()
			pc := pypi.NewClient()
			pc.SetBaseURL(srv.URL)
			pc.SetCacheTTL(0)
			ev := NewEvaluator(nil)
			ev.SetMaxWorkers(1)
			ev.SetPyPIClient(pc)
			a := &domain.Analysis{OriginalPURL: tc.purl, Package: &domain.Package{PURL: tc.purl, Ecosystem: "pypi"}}
			if _, err := ev.EvaluateBatch(context.Background(), map[string]*domain.Analysis{"k": a}); err != nil {
				t.Fatal(err)
			}
			if (a.Existence == nil) != (tc.want == nil) || (a.Existence != nil && *a.Existence != *tc.want) {
				t.Fatalf("Existence = %+v, want %+v", a.Existence, tc.want)
			}
		})
	}
}

// TestEvaluator_ExistenceCancelledContext pins that a context cancelled before
// any request records nothing: no lookup was sent (ADR-0043).
func TestEvaluator_ExistenceCancelledContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	t.Run("npm", func(t *testing.T) {
		const p = "pkg:npm/demo@1.0.0"
		ev := NewEvaluator(nil)
		ev.SetMaxWorkers(1)
		ev.SetNpmClient(&fakeNpmClient{err: errors.New("context canceled")})
		a := &domain.Analysis{OriginalPURL: p, EffectivePURL: p, Package: &domain.Package{PURL: p, Ecosystem: "npm", Version: "1.0.0"}}
		_, _ = ev.EvaluateBatch(ctx, map[string]*domain.Analysis{"k": a})
		if a.Existence != nil {
			t.Fatalf("Existence = %+v, want nil", a.Existence)
		}
	})
	t.Run("pypi", func(t *testing.T) {
		const p = "pkg:pypi/requests@2.31.0"
		pc := pypi.NewClient()
		pc.SetBaseURL("http://127.0.0.1:1")
		ev := NewEvaluator(nil)
		ev.SetMaxWorkers(1)
		ev.SetPyPIClient(pc)
		a := &domain.Analysis{OriginalPURL: p, Package: &domain.Package{PURL: p, Ecosystem: "pypi"}}
		_, _ = ev.EvaluateBatch(ctx, map[string]*domain.Analysis{"k": a})
		if a.Existence != nil {
			t.Fatalf("Existence = %+v, want nil", a.Existence)
		}
	})
	t.Run("pypi version cached by an earlier scan", func(t *testing.T) {
		const p = "pkg:pypi/requests@2.31.0"
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte(`{"info":{"name":"requests","version":"2.31.0","yanked":false},"urls":[]}`))
		}))
		defer srv.Close()
		pc := pypi.NewClient()
		pc.SetBaseURL(srv.URL)
		if _, found, err := pc.GetVersion(context.Background(), "requests", "2.31.0"); err != nil || !found {
			t.Fatalf("warm cache: found=%v err=%v", found, err)
		}
		ev := NewEvaluator(nil)
		ev.SetMaxWorkers(1)
		ev.SetPyPIClient(pc)
		a := &domain.Analysis{OriginalPURL: p, Package: &domain.Package{PURL: p, Ecosystem: "pypi"}}
		_, _ = ev.EvaluateBatch(ctx, map[string]*domain.Analysis{"k": a})
		if a.Existence != nil {
			t.Fatalf("Existence = %+v, want nil", a.Existence)
		}
	})
}

// TestEvaluator_PyPIOtherProjectName pins that a 200 naming another project is
// unknown, never found, and cannot override an earlier not_found.
func TestEvaluator_PyPIOtherProjectName(t *testing.T) {
	const p = "pkg:pypi/requests@2.31.0"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Count(strings.Trim(r.URL.Path, "/"), "/") == 2 {
			_, _ = w.Write([]byte(`{"info":{"name":"urllib3","classifiers":[]},"releases":{}}`))
			return
		}
		_, _ = w.Write([]byte(`{"info":{"name":"urllib3","version":"2.31.0","yanked":false},"urls":[]}`))
	}))
	defer srv.Close()
	for _, tc := range []struct {
		name  string
		prior *domain.Existence
		want  domain.ExistenceStatus
	}{
		{"no prior", nil, domain.ExistenceUnknown},
		{"prior not_found kept", &domain.Existence{Status: domain.ExistenceNotFound, Source: domain.ExistenceSourcePyPI}, domain.ExistenceNotFound},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pc := pypi.NewClient()
			pc.SetBaseURL(srv.URL)
			pc.SetCacheTTL(0)
			ev := NewEvaluator(nil)
			ev.SetMaxWorkers(1)
			ev.SetPyPIClient(pc)
			a := &domain.Analysis{OriginalPURL: p, Package: &domain.Package{PURL: p, Ecosystem: "pypi"}, Existence: tc.prior}
			if _, err := ev.EvaluateBatch(context.Background(), map[string]*domain.Analysis{"k": a}); err != nil {
				t.Fatal(err)
			}
			if a.Existence == nil || a.Existence.Status != tc.want {
				t.Fatalf("Existence = %+v, want %s", a.Existence, tc.want)
			}
		})
	}
}

// redirectedRegistry returns a registry that redirects every request to a
// second host (localhost vs 127.0.0.1) answering 200 with body.
func redirectedRegistry(t *testing.T, body string) *httptest.Server {
	t.Helper()
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(other.Close)
	target := strings.Replace(other.URL, "127.0.0.1", "localhost", 1)
	registry := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target+r.URL.Path, http.StatusFound)
	}))
	t.Cleanup(registry.Close)
	return registry
}

// TestEvaluator_RedirectedOKIsUnknown pins that a 200 delivered by another host
// is unknown existence, never found, and cannot override a genuine not_found
// (ADR-0043). A same-host 200 still yields found.
func TestEvaluator_RedirectedOKIsUnknown(t *testing.T) {
	const npmBody = `{"name":"demo","time":{},"versions":{"1.0.0":{}}}`
	const pypiBody = `{"info":{"name":"demo","version":"1.0.0","classifiers":[]},"urls":[],"releases":{}}`
	run := func(t *testing.T, ecosystem, p string, setup func(ev *Evaluator, base string), base string, prior *domain.Existence) *domain.Existence {
		t.Helper()
		ev := NewEvaluator(nil)
		ev.SetMaxWorkers(1)
		setup(ev, base)
		a := &domain.Analysis{OriginalPURL: p, EffectivePURL: p, Package: &domain.Package{PURL: p, Ecosystem: ecosystem, Version: "1.0.0"}, Existence: prior}
		if _, err := ev.EvaluateBatch(context.Background(), map[string]*domain.Analysis{"k": a}); err != nil {
			t.Fatal(err)
		}
		return a.Existence
	}
	setupNpm := func(ev *Evaluator, base string) {
		c := npmjs.NewClient()
		c.SetBaseURL(base)
		ev.SetNpmClient(c)
	}
	setupPyPI := func(ev *Evaluator, base string) {
		c := pypi.NewClient()
		c.SetBaseURL(base)
		c.SetCacheTTL(0)
		ev.SetPyPIClient(c)
	}
	for _, tc := range []struct {
		name      string
		purl      string
		ecosystem string
		body      string
		setup     func(*Evaluator, string)
		source    string
	}{
		{"npm deprecation", "pkg:npm/demo@1.0.0", "npm", npmBody, setupNpm, domain.ExistenceSourceNpm},
		{"pypi project and version", "pkg:pypi/demo@1.0.0", "pypi", pypiBody, setupPyPI, domain.ExistenceSourcePyPI},
	} {
		t.Run(tc.name, func(t *testing.T) {
			redirected := redirectedRegistry(t, tc.body)
			if got := run(t, tc.ecosystem, tc.purl, tc.setup, redirected.URL, nil); got == nil || got.Status != domain.ExistenceUnknown {
				t.Errorf("redirected 200: Existence = %+v, want unknown", got)
			}
			notFound := &domain.Existence{Status: domain.ExistenceNotFound, Source: tc.source}
			if got := run(t, tc.ecosystem, tc.purl, tc.setup, redirected.URL, notFound); got == nil || got.Status != domain.ExistenceNotFound {
				t.Errorf("redirected 200 after not_found: Existence = %+v, want not_found", got)
			}
			same := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_, _ = w.Write([]byte(tc.body))
			}))
			t.Cleanup(same.Close)
			if got := run(t, tc.ecosystem, tc.purl, tc.setup, same.URL, nil); got == nil || got.Status != domain.ExistenceFound {
				t.Errorf("same-host 200: Existence = %+v, want found", got)
			}
		})
	}
}

// TestEvaluator_NpmUnpublishedIsNotFound pins that the deprecation check reads
// a packument whose every version was unpublished as not_found (ADR-0043),
// both on its own and after the release-history lookup of the same packument
// already recorded not_found.
func TestEvaluator_NpmUnpublishedIsNotFound(t *testing.T) {
	const p = "pkg:npm/demo@1.0.0"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"name":"demo","time":{"created":"2020-01-01T00:00:00Z","1.0.0":"2020-01-01T00:00:00Z","unpublished":{"time":"2021-01-01T00:00:00Z","versions":["1.0.0"]}}}`))
	}))
	t.Cleanup(srv.Close)
	for _, prior := range []*domain.Existence{nil, {Status: domain.ExistenceNotFound, Source: domain.ExistenceSourceNpm}} {
		c := npmjs.NewClient()
		c.SetBaseURL(srv.URL)
		ev := NewEvaluator(nil)
		ev.SetMaxWorkers(1)
		ev.SetNpmClient(c)
		a := &domain.Analysis{OriginalPURL: p, EffectivePURL: p, Package: &domain.Package{PURL: p, Ecosystem: "npm", Version: "1.0.0"}, Existence: prior}
		if _, err := ev.EvaluateBatch(context.Background(), map[string]*domain.Analysis{"k": a}); err != nil {
			t.Fatal(err)
		}
		want := domain.Existence{Status: domain.ExistenceNotFound, Source: domain.ExistenceSourceNpm}
		if a.Existence == nil || *a.Existence != want {
			t.Errorf("prior %+v: Existence = %+v, want %+v", prior, a.Existence, want)
		}
	}
}
