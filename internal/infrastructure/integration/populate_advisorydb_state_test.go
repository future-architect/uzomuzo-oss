package integration

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	domain "github.com/future-architect/uzomuzo-oss/internal/domain/analysis"
	"github.com/future-architect/uzomuzo-oss/internal/domain/config"
	"github.com/future-architect/uzomuzo-oss/internal/infrastructure/github"
	"github.com/future-architect/uzomuzo-oss/internal/infrastructure/osv"
)

// unmaintainedPage is an OSV response whose single advisory satisfies every
// admission rule, aged well past the cooldown.
func unmaintainedPage(name string) string {
	published := time.Now().Add(-100 * 24 * time.Hour).UTC().Format(time.RFC3339)
	return fmt.Sprintf(`{"vulns":[{"id":"RUSTSEC-2024-0375","summary":"%s is unmaintained","published":%q,
	 "references":[{"type":"ADVISORY","url":"https://rustsec.org/advisories/RUSTSEC-2024-0375.html"}],
	 "affected":[{"package":{"name":%q,"ecosystem":"crates.io"},
	  "ranges":[{"type":"SEMVER","events":[{"introduced":"0.0.0-0"}]}],
	  "database_specific":{"informational":"unmaintained"}}]}]}`, name, published, name)
}

// newAdvisoryDBService wires an IntegrationService whose OSV client points at
// srv, with caching disabled so each test counts real requests.
func newAdvisoryDBService(t *testing.T, srvURL string) *IntegrationService {
	t.Helper()
	c := osv.NewClient()
	c.SetBaseURL(srvURL)
	c.SetCacheTTL(0)
	return &IntegrationService{osvClient: c}
}

// osvRecorder fakes OSV.dev. A /v1/query is answered with body and counted in
// calls and names. A /v1/querybatch is answered from the same body, reduced to
// the advisory IDs the real endpoint returns, and counted in batches only.
type osvRecorder struct {
	mu      sync.Mutex
	names   []string
	calls   atomic.Int32
	batches atomic.Int32
}

func (rec *osvRecorder) handler(body func(name string) string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/querybatch" {
			rec.batches.Add(1)
			rec.answerBatch(w, r, body)
			return
		}
		rec.calls.Add(1)
		raw, _ := io.ReadAll(r.Body)
		var req struct {
			Package struct {
				Name      string `json:"name"`
				Ecosystem string `json:"ecosystem"`
			} `json:"package"`
		}
		_ = json.Unmarshal(raw, &req)
		rec.mu.Lock()
		rec.names = append(rec.names, req.Package.Ecosystem+"/"+req.Package.Name)
		rec.mu.Unlock()
		_, _ = fmt.Fprint(w, body(req.Package.Name))
	}
}

func (rec *osvRecorder) answerBatch(w http.ResponseWriter, r *http.Request, body func(name string) string) {
	var req struct {
		Queries []struct {
			Package struct {
				Name string `json:"name"`
			} `json:"package"`
		} `json:"queries"`
	}
	_ = json.NewDecoder(r.Body).Decode(&req)
	type idOnly struct {
		ID string `json:"id"`
	}
	type result struct {
		Vulns []idOnly `json:"vulns,omitempty"`
	}
	out := struct {
		Results []result `json:"results"`
	}{Results: make([]result, len(req.Queries))}
	for i, q := range req.Queries {
		var page struct {
			Vulns []idOnly `json:"vulns"`
		}
		if err := json.Unmarshal([]byte(body(q.Package.Name)), &page); err != nil || page.Vulns == nil {
			// Not a clean answer for this package: name an advisory so the
			// client falls back to /v1/query, where the body is served as is.
			out.Results[i].Vulns = []idOnly{{ID: "UNCLEAR"}}
			continue
		}
		out.Results[i].Vulns = page.Vulns
	}
	_ = json.NewEncoder(w).Encode(out)
}

func (rec *osvRecorder) requested() []string {
	rec.mu.Lock()
	defer rec.mu.Unlock()
	return append([]string{}, rec.names...)
}

func TestEnrichAdvisoryDBState_FlagsCargoPackage(t *testing.T) {
	t.Parallel()
	rec := &osvRecorder{}
	srv := httptest.NewServer(rec.handler(unmaintainedPage))
	defer srv.Close()

	a := analysisFor("pkg:cargo/atty@0.2.14", "cargo")
	analyses := map[string]*domain.Analysis{"pkg:cargo/atty@0.2.14": a}
	newAdvisoryDBService(t, srv.URL).enrichAdvisoryDBState(context.Background(), analyses)

	if a.AdvisoryDBState == nil {
		t.Fatalf("AdvisoryDBState is nil — a successful lookup must always write it")
	}
	if !a.AdvisoryDBState.Unmaintained {
		t.Errorf("Unmaintained: got false, want true")
	}
	if a.AdvisoryDBState.AdvisoryID != "RUSTSEC-2024-0375" {
		t.Errorf("AdvisoryID: got %q", a.AdvisoryDBState.AdvisoryID)
	}
	// The ecosystem sent must be OSV's identifier, not the PURL type "cargo".
	if got := rec.requested(); len(got) != 1 || got[0] != "crates.io/atty" {
		t.Errorf("requested: got %v, want [crates.io/atty]", got)
	}
	// The fact must never reach EOLStatus — consumers may treat that field as
	// authoritative enough to reopen a human decision. See ADR-0025.
	if a.EOL.State != "" {
		t.Errorf("EOLStatus.State was set to %q by this path", a.EOL.State)
	}
}

func TestEnrichAdvisoryDBState_CleanPackageIsRecordedNotSkipped(t *testing.T) {
	t.Parallel()
	rec := &osvRecorder{}
	srv := httptest.NewServer(rec.handler(func(string) string { return `{"vulns":[]}` }))
	defer srv.Close()

	a := analysisFor("pkg:cargo/serde@1.0.210", "cargo")
	newAdvisoryDBService(t, srv.URL).enrichAdvisoryDBState(context.Background(),
		map[string]*domain.Analysis{"pkg:cargo/serde@1.0.210": a})

	// "asked, nothing flagged" must be distinguishable from "not asked".
	if a.AdvisoryDBState == nil {
		t.Fatalf("AdvisoryDBState is nil — a clean answer is still an answer")
	}
	if a.AdvisoryDBState.Unmaintained {
		t.Errorf("Unmaintained: got true, want false")
	}
}

func TestEnrichAdvisoryDBState_NonCargoIssuesNoRequest(t *testing.T) {
	t.Parallel()
	rec := &osvRecorder{}
	srv := httptest.NewServer(rec.handler(unmaintainedPage))
	defer srv.Close()

	analyses := map[string]*domain.Analysis{
		"npm":    analysisFor("pkg:npm/express@4.21.2", "npm"),
		"pypi":   analysisFor("pkg:pypi/requests@2.32.3", "pypi"),
		"maven":  analysisFor("pkg:maven/org.slf4j/slf4j-api@2.0.16", "maven"),
		"golang": analysisFor("pkg:golang/github.com/gin-gonic/gin@v1.10.0", "golang"),
		"gem":    analysisFor("pkg:gem/rails@7.1.0", "gem"),
	}
	newAdvisoryDBService(t, srv.URL).enrichAdvisoryDBState(context.Background(), analyses)

	if got := rec.calls.Load(); got != 0 {
		t.Errorf("OSV requests: got %d, want 0 — only cargo is asked (requested %v)", got, rec.requested())
	}
	for k, a := range analyses {
		if a.AdvisoryDBState != nil {
			t.Errorf("%s: AdvisoryDBState was populated for a non-cargo package", k)
		}
	}
}

func TestEnrichAdvisoryDBState_OneRequestPerCrateAcrossVersions(t *testing.T) {
	t.Parallel()
	rec := &osvRecorder{}
	srv := httptest.NewServer(rec.handler(unmaintainedPage))
	defer srv.Close()

	// Three versions of one crate must not turn into three lookups. A
	// case-variant name is a different package to OSV, which matches names
	// exactly, so it gets its own lookup rather than borrowing this one.
	analyses := map[string]*domain.Analysis{
		"v1":   analysisFor("pkg:cargo/atty@0.2.14", "cargo"),
		"v2":   analysisFor("pkg:cargo/atty@0.2.13", "cargo"),
		"v3":   analysisFor("pkg:cargo/atty", "cargo"),
		"case": analysisFor("pkg:cargo/Atty@0.2.11", "cargo"),
	}
	// Caching is disabled in this service, so the count measures dispatch-level
	// deduplication rather than the client's cache.
	newAdvisoryDBService(t, srv.URL).enrichAdvisoryDBState(context.Background(), analyses)

	if got := rec.calls.Load(); got != 2 {
		t.Errorf("OSV requests: got %d, want 2 (requested %v)", got, rec.requested())
	}
	// The name reaches OSV exactly as written: api.osv.dev matches crates.io
	// names case-sensitively, so a lowercased "Atty" would silently return
	// nothing.
	if got := rec.requested(); !slices.Contains(got, "crates.io/Atty") {
		t.Errorf("requested: got %v, want it to include crates.io/Atty", got)
	}
	for k, a := range analyses {
		if a.AdvisoryDBState == nil || !a.AdvisoryDBState.Unmaintained {
			t.Errorf("%s: every version of the crate must receive the fact, got %+v", k, a.AdvisoryDBState)
		}
	}
	// Each analysis must own its copy, so a later per-analysis edit cannot leak.
	if analyses["v1"].AdvisoryDBState == analyses["v2"].AdvisoryDBState {
		t.Fatal("two analyses share one AdvisoryDBState pointer")
	}
	// Distinct pointers are not enough: the slice inside must not share storage.
	analyses["v1"].AdvisoryDBState.MarkerIDs[0] = "MUTATED"
	if got := analyses["v2"].AdvisoryDBState.MarkerIDs[0]; got == "MUTATED" {
		t.Error("two analyses share one MarkerIDs backing array")
	}
}

func TestEnrichAdvisoryDBState_FetchFailureLeavesStateNil(t *testing.T) {
	t.Parallel()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv.Close()

	a := analysisFor("pkg:cargo/atty@0.2.14", "cargo")
	newAdvisoryDBService(t, srv.URL).enrichAdvisoryDBState(context.Background(),
		map[string]*domain.Analysis{"a": a})

	// A failed lookup is unknown, not "not flagged".
	if a.AdvisoryDBState != nil {
		t.Errorf("AdvisoryDBState: got %+v, want nil after a failed lookup", a.AdvisoryDBState)
	}
}

func TestEnrichAdvisoryDBState_NoClientIsANoOp(t *testing.T) {
	t.Parallel()
	a := analysisFor("pkg:cargo/atty@0.2.14", "cargo")
	(&IntegrationService{}).enrichAdvisoryDBState(context.Background(),
		map[string]*domain.Analysis{"a": a})
	if a.AdvisoryDBState != nil {
		t.Errorf("AdvisoryDBState: got %+v, want nil when the client is unwired", a.AdvisoryDBState)
	}
}

func TestEnrichAdvisoryDBState_SkipsUnparseableAndNamespacedPURLs(t *testing.T) {
	t.Parallel()
	rec := &osvRecorder{}
	srv := httptest.NewServer(rec.handler(unmaintainedPage))
	defer srv.Close()

	analyses := map[string]*domain.Analysis{
		"garbage":    analysisFor("not-a-purl", "cargo"),
		"empty":      analysisFor("", "cargo"),
		"namespaced": analysisFor("pkg:cargo/somenamespace/atty@0.2.14", "cargo"),
		"nil_pkg":    {},
	}
	newAdvisoryDBService(t, srv.URL).enrichAdvisoryDBState(context.Background(), analyses)

	if got := rec.calls.Load(); got != 0 {
		t.Errorf("OSV requests: got %d, want 0 (requested %v)", got, rec.requested())
	}
}

func TestEnrichAdvisoryDBState_CancelledContextStopsDispatch(t *testing.T) {
	t.Parallel()
	rec := &osvRecorder{}
	srv := httptest.NewServer(rec.handler(unmaintainedPage))
	defer srv.Close()

	analyses := map[string]*domain.Analysis{}
	for i := 0; i < 50; i++ {
		key := fmt.Sprintf("pkg:cargo/crate%02d@1.0.0", i)
		analyses[key] = analysisFor(key, "cargo")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	newAdvisoryDBService(t, srv.URL).enrichAdvisoryDBState(ctx, analyses)

	// Dispatch stops on cancellation rather than parking a goroutine per package.
	if got := rec.calls.Load(); got > maxPackageFactWorkers {
		t.Errorf("OSV requests after cancellation: got %d, want at most %d", got, maxPackageFactWorkers)
	}
}

// TestAnalyzeFromPURLs_PopulatesAdvisoryDBState drives the production path so
// that deleting the enrichAdvisoryDBState call in purl_batch.go fails a test.
func TestAnalyzeFromPURLs_PopulatesAdvisoryDBState(t *testing.T) {
	t.Parallel()
	rec := &osvRecorder{}
	srv := httptest.NewServer(rec.handler(unmaintainedPage))
	defer srv.Close()

	oc := osv.NewClient()
	oc.SetBaseURL(srv.URL)
	oc.SetCacheTTL(0)
	// A tokenless GitHub client short-circuits the repository-state fetch without
	// any network call; a nil one would panic inside enhanceAnalysesWithGitHubBatch.
	svc := NewIntegrationService(github.NewClient(&config.Config{}), &stubDepsDevClient{}, WithOSVClient(oc))

	analyses, err := svc.AnalyzeFromPURLs(context.Background(), []string{"pkg:cargo/normal"})
	if err != nil {
		t.Fatalf("AnalyzeFromPURLs failed: %v", err)
	}
	a := analyses["pkg:cargo/normal"]
	if a == nil {
		t.Fatalf("expected an analysis for pkg:cargo/normal, got %v", analyses)
	}
	if !a.AdvisoryDBUnmaintained() {
		t.Fatalf("expected the fact through the production path, got %+v", a.AdvisoryDBState)
	}
}

// TestEnrichAdvisoryDBState_SelectedReleasePerTarget checks that one crate
// response produces independent maintenance decisions for different releases.
func TestEnrichAdvisoryDBState_SelectedReleasePerTarget(t *testing.T) {
	t.Parallel()
	rec := &osvRecorder{}
	handler := rec.handler(func(name string) string {
		return strings.Replace(unmaintainedPage(name), `{"introduced":"0.0.0-0"}`, `{"introduced":"0"},{"fixed":"0.2.15"}`, 1)
	})
	client := osv.NewClient()
	client.SetCacheTTL(0)
	client.SetHTTPClient(&http.Client{Transport: withdrawnRoundTrip(func(req *http.Request) (*http.Response, error) {
		defer req.Body.Close()
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, req)
		return w.Result(), nil
	})})
	analyses := map[string]*domain.Analysis{
		"stable": analysisFor("pkg:cargo/atty@0.2.15", "cargo"),
		"max":    analysisFor("pkg:cargo/atty", "cargo"),
		"fixed":  analysisFor("pkg:cargo/atty@0.2.14", "cargo"),
	}
	analyses["stable"].ReleaseInfo = &domain.ReleaseInfo{StableVersion: &domain.VersionDetail{Version: "0.2.14"}}
	analyses["max"].ReleaseInfo = &domain.ReleaseInfo{MaxSemverVersion: &domain.VersionDetail{Version: "0.2.13"}}
	analyses["fixed"].ReleaseInfo = &domain.ReleaseInfo{StableVersion: &domain.VersionDetail{Version: "0.2.15"}}

	svc := &IntegrationService{osvClient: client}
	svc.enrichAdvisoryDBState(t.Context(), analyses)
	if got := rec.requested(); !slices.Equal(got, []string{"crates.io/atty"}) {
		t.Fatalf("package queries = %v, want one for crates.io/atty", got)
	}
	for key, want := range map[string]bool{"stable": true, "max": true, "fixed": false} {
		state := analyses[key].AdvisoryDBState
		if state == nil || state.Unmaintained != want {
			t.Fatalf("%s: got %+v, want a successful lookup with Unmaintained=%v", key, state, want)
		}
		if analyses[key].EOL.State != "" {
			t.Errorf("%s: maintenance mark changed EOL state", key)
		}
	}
	stable, maxState := analyses["stable"].AdvisoryDBState, analyses["max"].AdvisoryDBState
	if len(stable.MarkerIDs) != 1 || len(maxState.MarkerIDs) != 1 {
		t.Fatalf("want one marker each, got %v and %v", stable.MarkerIDs, maxState.MarkerIDs)
	}
	stable.MarkerIDs[0] = "changed"
	if maxState.MarkerIDs[0] != "RUSTSEC-2024-0375" {
		t.Errorf("independent MaxSemver markers = %v", maxState.MarkerIDs)
	}
}
