package integration

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/future-architect/uzomuzo-oss/internal/domain/config"

	"github.com/future-architect/uzomuzo-oss/internal/common"
	domain "github.com/future-architect/uzomuzo-oss/internal/domain/analysis"
	"github.com/future-architect/uzomuzo-oss/internal/infrastructure/crates"
	"github.com/future-architect/uzomuzo-oss/internal/infrastructure/depsdev"
	"github.com/future-architect/uzomuzo-oss/internal/infrastructure/github"
	"github.com/future-architect/uzomuzo-oss/internal/infrastructure/pypi"
)

// newRegistryStateService wires an IntegrationService whose PyPI and crates.io
// clients both point at srv.
func newRegistryStateService(t *testing.T, srvURL string) *IntegrationService {
	t.Helper()
	pc := pypi.NewClient()
	pc.SetBaseURL(srvURL)
	pc.SetCacheTTL(0)
	cc := crates.NewClient()
	cc.SetBaseURL(srvURL)
	cc.SetCacheTTL(0)
	return &IntegrationService{pypiClient: pc, cratesClient: cc}
}

func analysisFor(purl, ecosystem string) *domain.Analysis {
	return &domain.Analysis{Package: &domain.Package{PURL: purl, Ecosystem: ecosystem}}
}

// registryHandler answers both registries from one server.
func registryHandler(pypiBody, cratesBody string, calls *atomic.Int32) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if calls != nil {
			calls.Add(1)
		}
		switch {
		case strings.HasPrefix(r.URL.Path, "/api/v1/crates/"):
			if cratesBody == "" {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			_, _ = fmt.Fprintln(w, cratesBody)
		case strings.HasPrefix(r.URL.Path, "/pypi/"):
			if pypiBody == "" {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			_, _ = fmt.Fprintln(w, pypiBody)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}
}

func TestEnrichRegistryState(t *testing.T) {
	t.Parallel()
	const allYankedPyPI = `{"info":{"name":"python-apt","yanked":true,"yanked_reason":"Unmaintained"}}`
	const partialPyPI = `{"info":{"name":"requests","yanked":false}}`
	const allYankedCrate = `{"crate":{"name":"normal","yanked":true}}`
	const healthyCrate = `{"crate":{"name":"serde","yanked":false}}`

	tests := []struct {
		name       string
		purl       string
		ecosystem  string
		pypiBody   string
		cratesBody string
		wantState  bool // RegistryState non-nil
		wantYanked bool
		wantReason string
		wantReg    string
	}{
		{
			name: "pypi every release yanked", purl: "pkg:pypi/python-apt", ecosystem: "pypi",
			pypiBody:  allYankedPyPI,
			wantState: true, wantYanked: true, wantReason: "Unmaintained", wantReg: domain.RegistryPyPI,
		},
		{
			name: "pypi with a non-yanked release still records the fact", purl: "pkg:pypi/requests", ecosystem: "pypi",
			pypiBody:  partialPyPI,
			wantState: true, wantYanked: false, wantReg: domain.RegistryPyPI,
		},
		{
			name: "cargo unversioned every release yanked", purl: "pkg:cargo/normal", ecosystem: "cargo",
			cratesBody: allYankedCrate,
			wantState:  true, wantYanked: true, wantReg: domain.RegistryCrates,
		},
		{
			name: "cargo versioned is fetched too", purl: "pkg:cargo/normal@0.0.0", ecosystem: "cargo",
			cratesBody: allYankedCrate,
			wantState:  true, wantYanked: true, wantReg: domain.RegistryCrates,
		},
		{
			name: "cargo healthy", purl: "pkg:cargo/serde@1.0.197", ecosystem: "cargo",
			cratesBody: healthyCrate,
			wantState:  true, wantYanked: false, wantReg: domain.RegistryCrates,
		},
		{
			name: "package not found leaves the state unfetched", purl: "pkg:pypi/ghost", ecosystem: "pypi",
			wantState: false,
		},
		{
			name: "unsupported ecosystem is skipped", purl: "pkg:npm/left-pad", ecosystem: "npm",
			wantState: false,
		},
		{
			name: "namespaced purl is skipped", purl: "pkg:pypi/acme/python-apt", ecosystem: "pypi",
			pypiBody:  allYankedPyPI,
			wantState: false,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			srv := httptest.NewServer(registryHandler(tt.pypiBody, tt.cratesBody, nil))
			defer srv.Close()

			s := newRegistryStateService(t, srv.URL)
			a := analysisFor(tt.purl, tt.ecosystem)
			s.enrichRegistryState(context.Background(), map[string]*domain.Analysis{"k": a})

			if !tt.wantState {
				if a.RegistryState != nil {
					t.Fatalf("expected RegistryState to stay nil, got %+v", a.RegistryState)
				}
				return
			}
			if a.RegistryState == nil {
				t.Fatalf("expected RegistryState to be populated")
			}
			if got := a.AllReleasesYanked(); got != tt.wantYanked {
				t.Errorf("AllReleasesYanked: got %v, want %v", got, tt.wantYanked)
			}
			if a.RegistryState.Registry != tt.wantReg {
				t.Errorf("Registry: got %q, want %q", a.RegistryState.Registry, tt.wantReg)
			}
			if a.RegistryState.Reason != tt.wantReason {
				t.Errorf("Reason: got %q, want %q", a.RegistryState.Reason, tt.wantReason)
			}
			if a.RegistryState.Reference == "" {
				t.Error("Reference: got empty, want a registry URL")
			}
		})
	}
}

// TestEnrichRegistryState_NoRepositoryRequired guards the difference from
// enrichPyPISummary: a registry fact does not depend on a resolved Repository.
func TestEnrichRegistryState_NoRepositoryRequired(t *testing.T) {
	t.Parallel()
	srv := httptest.NewServer(registryHandler(`{"info":{"name":"conda","yanked":true,"yanked_reason":"use miniconda"}}`, "", nil))
	defer srv.Close()

	s := newRegistryStateService(t, srv.URL)
	a := analysisFor("pkg:pypi/conda", "pypi")
	a.Repository = nil
	s.enrichRegistryState(context.Background(), map[string]*domain.Analysis{"k": a})

	if !a.AllReleasesYanked() {
		t.Fatalf("expected the fact to be recorded without a Repository, got %+v", a.RegistryState)
	}
}

// TestEnrichRegistryState_PyPIPackageHistory pins that the PyPI response gives
// the package history for versioned and versionless input, without a
// Repository (ADR-0042): the earliest upload across releases, and one version
// per release that has a file.
func TestEnrichRegistryState_PyPIPackageHistory(t *testing.T) {
	t.Parallel()
	const body = `{"info":{"name":"demo","yanked":false},"releases":{
	  "0.1.0":[{"upload_time_iso_8601":"2026-12-10T08:00:00Z"},{"upload_time_iso_8601":"2026-12-09T08:00:00.5Z"}],
	  "0.2.0":[{"upload_time_iso_8601":"2026-12-12T08:00:00Z"}],
	  "0.3.0":[]}}`
	var calls atomic.Int32
	srv := httptest.NewServer(registryHandler(body, "", &calls))
	defer srv.Close()

	s := newRegistryStateService(t, srv.URL)
	analyses := map[string]*domain.Analysis{
		"a": analysisFor("pkg:pypi/demo", "pypi"),
		"b": analysisFor("pkg:pypi/demo@0.2.0", "pypi"),
	}
	s.enrichRegistryState(context.Background(), analyses)

	want := domain.PackageHistory{Registry: domain.RegistryPyPI, FirstPublished: time.Date(2026, 12, 9, 8, 0, 0, 5e8, time.UTC), VersionCount: 2}
	for k, a := range analyses {
		if a.PackageHistory == nil || *a.PackageHistory != want {
			t.Errorf("%s: PackageHistory = %+v, want %+v", k, a.PackageHistory, want)
		}
	}
	if got := calls.Load(); got != 1 {
		t.Errorf("http calls: got %d, want 1", got)
	}
}

// TestEnrichRegistryState_DeduplicatesByName pins that duplicate PURLs for one
// package collapse into a single request while every analysis is updated.
//
// A case-variant name is a separate request on purpose: the name is sent to the
// source verbatim, because not every source matches names case-insensitively
// (api.osv.dev does not), and a folded name would return a silent empty answer.
func TestEnrichRegistryState_DeduplicatesByName(t *testing.T) {
	t.Parallel()
	var calls atomic.Int32
	srv := httptest.NewServer(registryHandler("", `{"crate":{"name":"normal","yanked":true}}`, &calls))
	defer srv.Close()

	s := newRegistryStateService(t, srv.URL)
	analyses := map[string]*domain.Analysis{
		"a": analysisFor("pkg:cargo/normal", "cargo"),
		"b": analysisFor("pkg:cargo/normal@0.0.0", "cargo"),
		"c": analysisFor("pkg:cargo/Normal", "cargo"),
	}
	s.enrichRegistryState(context.Background(), analyses)

	for k, a := range analyses {
		if !a.AllReleasesYanked() {
			t.Errorf("%s: expected AllReleasesYanked=true, got %+v", k, a.RegistryState)
		}
	}
	if got := calls.Load(); got != 2 {
		t.Errorf("http calls: got %d, want 2 (one per distinct spelling)", got)
	}
	if analyses["a"].RegistryState == analyses["b"].RegistryState {
		t.Error("expected each analysis to own its RegistryState copy")
	}
}

func TestEnrichRegistryState_FetchFailureLeavesStateNil(t *testing.T) {
	t.Parallel()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	defer srv.Close()

	s := newRegistryStateService(t, srv.URL)
	a := analysisFor("pkg:cargo/normal", "cargo")
	s.enrichRegistryState(context.Background(), map[string]*domain.Analysis{"k": a})

	if a.RegistryState != nil {
		t.Fatalf("expected nil RegistryState after a failed fetch, got %+v", a.RegistryState)
	}
	p := analysisFor("pkg:pypi/demo", "pypi")
	s.enrichRegistryState(context.Background(), map[string]*domain.Analysis{"k": p})
	if p.RegistryState != nil || p.PackageHistory != nil {
		t.Fatalf("expected nil RegistryState and PackageHistory after a failed PyPI fetch, got %+v, %+v", p.RegistryState, p.PackageHistory)
	}
}

func TestEnrichRegistryState_UnwiredClients(t *testing.T) {
	t.Parallel()
	s := &IntegrationService{}
	a := analysisFor("pkg:cargo/normal", "cargo")
	s.enrichRegistryState(context.Background(), map[string]*domain.Analysis{"k": a})
	if a.RegistryState != nil {
		t.Fatalf("expected nil RegistryState without clients, got %+v", a.RegistryState)
	}
}

func TestSanitizeRegistryReason(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		raw  string
		want string
	}{
		{name: "plain reason is kept", raw: "Unmaintained", want: "Unmaintained"},
		{name: "surrounding whitespace is trimmed", raw: "  Unmaintained\n", want: "Unmaintained"},
		{name: "newlines collapse to one line", raw: "line one\nline two", want: "line one line two"},
		{
			name: "ANSI escapes cannot repaint the terminal",
			raw:  "safe\x1b[2J\x1b[31mDANGER\x1b[0m",
			want: "safe[2J[31mDANGER[0m",
		},
		{name: "carriage return cannot overwrite the line", raw: "real reason\rspoofed", want: "real reason spoofed"},
		{
			name: "bidirectional override cannot reorder the line",
			raw:  "safe\u202edangerous",
			want: "safedangerous",
		},
		{
			name: "zero-width characters are dropped",
			raw:  "py\u200bthon-apt",
			want: "python-apt",
		},
		{name: "empty stays empty", raw: "   ", want: ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := sanitizeRegistryReason(tt.raw); got != tt.want {
				t.Errorf("sanitizeRegistryReason(%q) = %q, want %q", tt.raw, got, tt.want)
			}
		})
	}
}

// TestEnrichRegistryState_SanitizesReason pins that a maintainer-authored yank
// reason reaches the domain already stripped of terminal control sequences.
func TestEnrichRegistryState_SanitizesReason(t *testing.T) {
	t.Parallel()
	srv := httptest.NewServer(registryHandler(`{"info":{"name":"evil","yanked":true,"yanked_reason":"boom\u001b[31m\nsecond line"}}`, "", nil))
	defer srv.Close()

	s := newRegistryStateService(t, srv.URL)
	a := analysisFor("pkg:pypi/evil", "pypi")
	s.enrichRegistryState(context.Background(), map[string]*domain.Analysis{"k": a})

	if a.RegistryState == nil {
		t.Fatalf("expected RegistryState to be populated")
	}
	if got := a.RegistryState.Reason; got != "boom[31m second line" {
		t.Errorf("Reason = %q, want the control character dropped and the line collapsed", got)
	}
}

// TestAnalyzeFromPURLs_PopulatesRegistryState drives the production path so that
// deleting the enrichRegistryState call in purl_batch.go fails a test.
func TestAnalyzeFromPURLs_PopulatesRegistryState(t *testing.T) {
	t.Parallel()
	srv := httptest.NewServer(registryHandler("", `{"crate":{"name":"normal","yanked":true}}`, nil))
	defer srv.Close()

	cc := crates.NewClient()
	cc.SetBaseURL(srv.URL)
	cc.SetCacheTTL(0)
	// A tokenless GitHub client short-circuits the repository-state fetch without
	// any network call; a nil one would panic inside enhanceAnalysesWithGitHubBatch.
	svc := NewIntegrationService(github.NewClient(&config.Config{}), &stubDepsDevClient{}, WithCratesClient(cc))

	analyses, err := svc.AnalyzeFromPURLs(context.Background(), []string{"pkg:cargo/normal"})
	if err != nil {
		t.Fatalf("AnalyzeFromPURLs failed: %v", err)
	}
	a := analyses["pkg:cargo/normal"]
	if a == nil {
		t.Fatalf("expected an analysis for pkg:cargo/normal, got %v", analyses)
	}
	if !a.AllReleasesYanked() {
		t.Fatalf("expected AllReleasesYanked=true through the production path, got %+v", a.RegistryState)
	}
}

// TestEnrichRegistryState_ResolvesDepsDevMiss pins that a deps.dev 404 is marked
// only when the registry's answer is about the requested package, and that the
// yank fact itself is recorded either way.
func TestEnrichRegistryState_ResolvesDepsDevMiss(t *testing.T) {
	t.Parallel()
	confirmed, unconfirmed := common.NewConfirmedNotFoundError, common.NewResourceNotFoundError
	tests := []struct {
		name, purl, ecosystem string
		pypiBody, cratesBody  string
		newError              func(string) *common.ScorecardError
		fromOtherHost         bool
		want                  bool
	}{
		{name: "pypi same project", purl: "pkg:pypi/python-apt", ecosystem: "pypi", pypiBody: `{"info":{"name":"Python_Apt","yanked":true}}`, newError: confirmed, want: true},
		{name: "pypi other project", purl: "pkg:pypi/requests", ecosystem: "pypi", pypiBody: `{"info":{"name":"urllib3","yanked":true}}`, newError: confirmed},
		{name: "pypi other host", purl: "pkg:pypi/python-apt", ecosystem: "pypi", pypiBody: `{"info":{"name":"python-apt","yanked":true}}`, newError: confirmed, fromOtherHost: true},
		{name: "pypi deps.dev did not answer", purl: "pkg:pypi/python-apt", ecosystem: "pypi", pypiBody: `{"info":{"name":"python-apt","yanked":true}}`, newError: unconfirmed},
		{name: "cargo same crate", purl: "pkg:cargo/two_words", ecosystem: "cargo", cratesBody: `{"crate":{"name":"Two-Words","yanked":true}}`, newError: confirmed, want: true},
		{name: "cargo other crate", purl: "pkg:cargo/normal", ecosystem: "cargo", cratesBody: `{"crate":{"name":"other","yanked":true}}`, newError: confirmed},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			srv := httptest.NewServer(registryHandler(tt.pypiBody, tt.cratesBody, nil))
			defer srv.Close()
			base := srv.URL
			if tt.fromOtherHost {
				// 127.0.0.1 and localhost are different hosts for the same listener.
				base = redirectingServer(t, strings.Replace(srv.URL, "127.0.0.1", "localhost", 1)).URL
			}
			a := analysisFor(tt.purl, tt.ecosystem)
			a.Error = tt.newError("package not found in deps.dev")
			newRegistryStateService(t, base).enrichRegistryState(t.Context(), map[string]*domain.Analysis{"k": a})
			if !a.AllReleasesYanked() {
				t.Errorf("RegistryState = %+v, want all yanked", a.RegistryState)
			}
			if got := common.IsRegistryResolvedError(a.Error); got != tt.want {
				t.Errorf("IsRegistryResolvedError = %v, want %v", got, tt.want)
			}
		})
	}
}

// TestAnalyzeFromPURLs_MissWithRepository pins that a result carrying a
// repository but no package counts as a 404 only when deps.dev said so.
func TestAnalyzeFromPURLs_MissWithRepository(t *testing.T) {
	t.Parallel()
	for _, notFound := range []bool{true, false} {
		t.Run(fmt.Sprintf("NotFound=%v", notFound), func(t *testing.T) {
			t.Parallel()
			const p = "pkg:cargo/normal"
			srv := httptest.NewServer(registryHandler("", `{"crate":{"name":"normal","yanked":true}}`, nil))
			defer srv.Close()
			crate := crates.NewClient()
			crate.SetBaseURL(srv.URL)
			dd := &stubDepsDevClient{details: map[string]*depsdev.BatchResult{p: {PURL: p, RepoURL: "https://gitlab.example/o/r", NotFound: notFound}}}
			got, err := NewIntegrationService(github.NewClient(&config.Config{}), dd, WithCratesClient(crate)).AnalyzeFromPURLs(t.Context(), []string{p})
			if err != nil {
				t.Fatal(err)
			}
			if !common.IsResourceNotFoundError(got[p].Error) || common.IsRegistryResolvedError(got[p].Error) != notFound {
				t.Errorf("Error = %#v, want a not-found error with registry resolved = %v", got[p].Error, notFound)
			}
		})
	}
}
