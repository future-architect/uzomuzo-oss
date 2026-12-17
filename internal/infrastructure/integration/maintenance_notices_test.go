package integration

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	domain "github.com/future-architect/uzomuzo-oss/internal/domain/analysis"
	"github.com/future-architect/uzomuzo-oss/internal/domain/config"
	"github.com/future-architect/uzomuzo-oss/internal/infrastructure/depsdev"
	"github.com/future-architect/uzomuzo-oss/internal/infrastructure/github"
	"github.com/future-architect/uzomuzo-oss/internal/infrastructure/osv"
)

const noticeID = "RUSTSEC-2020-0144"
const noticePURL = "pkg:cargo/lzw@0.10.0"

type noticeDeps struct {
	stubDepsDevClient
	ids       []string
	requested []string
}

// GetDetailsForPURLs returns the listed keys on the stable lzw release.
func (d *noticeDeps) GetDetailsForPURLs(_ context.Context, purls []string) (map[string]*depsdev.BatchResult, error) {
	results := make(map[string]*depsdev.BatchResult, len(purls))
	for _, p := range purls {
		v := depsdev.Version{VersionKey: depsdev.VersionKey{System: "CARGO", Name: "lzw", Version: "0.10.0"}}
		for _, id := range d.ids {
			v.AdvisoryKeys = append(v.AdvisoryKeys, depsdev.AdvisoryKey{ID: id})
		}
		results[p] = &depsdev.BatchResult{PURL: p, Package: &depsdev.Package{Versions: []depsdev.Version{v}}, ReleaseInfo: depsdev.ReleaseInfo{StableVersion: v}}
	}
	return results, nil
}

// FetchAdvisoriesBatchWithStatus records the IDs requested from deps.dev.
func (d *noticeDeps) FetchAdvisoriesBatchWithStatus(ctx context.Context, ids []string) (map[string]*depsdev.AdvisoryDetail, map[string]struct{}) {
	d.requested = append(d.requested, ids...)
	return d.stubDepsDevClient.FetchAdvisoriesBatchWithStatus(ctx, ids)
}

// TestMaintenanceNoticesFromPURLs exercises the shared list through both real OSV decoders.
func TestMaintenanceNoticesFromPURLs(t *testing.T) {
	t.Parallel()
	const alias = "GHSA-test-mirror"
	for _, tc := range []struct {
		name, id, score string
		want            int
	}{
		{"own", noticeID, "", 0},
		{"GHSA alone", alias, "", 1},
		{"GHSA alone scored counterpart", alias, `"severity":[{"type":"CVSS_V3","score":"CVSS:3.1/AV:N/AC:L/PR:N/UI:N/S:U/C:H/I:H/A:H"}],`, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var mu sync.Mutex
			calls := map[string]int{}
			record := fmt.Sprintf(`{"id":%q,"aliases":[%q],"published":"2020-01-01T00:00:00Z",%s"affected":[{"package":{"ecosystem":"crates.io","name":"lzw"},"ranges":[{"type":"SEMVER","events":[{"introduced":"0"},{"fixed":"0.10.1-0"}]}],"database_specific":{"informational":"unmaintained"}}]}`, noticeID, alias, tc.score)
			c := osv.NewClient()
			c.SetCacheTTL(0)
			c.SetHTTPClient(&http.Client{Transport: withdrawnRoundTrip(func(r *http.Request) (*http.Response, error) {
				key := r.Method + " " + r.URL.Path
				mu.Lock()
				calls[key]++
				mu.Unlock()
				var body string
				switch key {
				case "POST /v1/querybatch":
					body = `{"results":[{"vulns":[{"id":"RUSTSEC-2020-0144"}]}]}`
				case "POST /v1/query":
					body = `{"vulns":[` + record + `]}`
				case "GET /v1/vulns/" + tc.id:
					body = record
					if tc.id == alias {
						body = fmt.Sprintf(`{"id":%q,"aliases":[%q]}`, alias, noticeID)
					}
				default:
					t.Errorf("unexpected request %s", key)
				}
				return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body)), Header: make(http.Header), Request: r}, nil
			})})
			dd := &noticeDeps{ids: []string{tc.id}}
			dd.advisoryDetails = map[string]*depsdev.AdvisoryDetail{tc.id: {}}
			svc := NewIntegrationService(github.NewClient(&config.Config{}), dd, WithOSVClient(c))
			analyses, err := svc.AnalyzeFromPURLs(t.Context(), []string{noticePURL})
			if err != nil {
				t.Fatal(err)
			}
			a := analyses[noticePURL]
			if !a.AdvisoryDBUnmaintained() || !slices.Contains(a.AdvisoryDBState.MarkerIDs, tc.id) {
				t.Fatalf("missing marker: %+v", a)
			}
			if n, list := a.ReleaseInfo.LatestAdvisories(); n != tc.want {
				t.Errorf("got %v, want %d advisories", list, tc.want)
			}
			if !slices.Equal(dd.requested, []string{tc.id}) || calls["GET /v1/vulns/"+tc.id] != 1 || calls["POST /v1/query"] != 2 || calls["POST /v1/querybatch"] != 1 {
				t.Errorf("details %v, OSV calls %v", dd.requested, calls)
			}
			svc.enrichAdvisorySeverity(t.Context(), analyses, false)
			checkMaintenanceNotice(t, a.ReleaseInfo.LatestVersionDetail(), 1-tc.want, domain.AdvisoryRelationDirect, "")
			if n, _ := a.ReleaseInfo.LatestAdvisories(); n != tc.want || calls["GET /v1/vulns/"+tc.id] != 1 {
				t.Errorf("final severity pass changed list or repeated OSV lookup")
			}
		})
	}
}

type noticeOSV struct {
	mu                sync.Mutex
	primes, queries   []osv.PackageRef
	calls             []string
	packageRecords    []domain.AdvisoryRecord
	packageErr, idErr error
	timeout, notFound bool
}

// PrimeNoAdvisories records the package batch without populating a cache.
func (f *noticeOSV) PrimeNoAdvisories(_ context.Context, refs []osv.PackageRef) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.primes = append(f.primes, refs...)
}

// QueryPackage returns the scripted crate answer independently of by-ID requests.
func (f *noticeOSV) QueryPackage(_ context.Context, eco, name string) ([]domain.AdvisoryRecord, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.queries = append(f.queries, osv.PackageRef{Ecosystem: eco, Name: name})
	return f.packageRecords, f.packageErr
}

// GetVuln records a by-ID request and simulates the selected outcome.
func (f *noticeOSV) GetVuln(ctx context.Context, id string) (domain.AdvisoryRecord, bool, error) {
	f.mu.Lock()
	f.calls = append(f.calls, id)
	f.mu.Unlock()
	if f.timeout {
		<-ctx.Done()
		return domain.AdvisoryRecord{}, false, ctx.Err()
	}
	if f.notFound || f.idErr != nil {
		return domain.AdvisoryRecord{}, false, f.idErr
	}
	rec := lzwRecord()
	rec.ID = id
	rec.NoSeverityEntries = true
	return rec, true, nil
}

func lzwRecord() domain.AdvisoryRecord {
	return domain.AdvisoryRecord{ID: noticeID, Published: time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC), Affected: []domain.AdvisoryAffected{{
		Name: "lzw", Ecosystem: "crates.io", Informational: "unmaintained", Ranges: []domain.AdvisoryRange{{Type: "SEMVER", Events: []domain.AdvisoryRangeEvent{{Introduced: "0"}, {Fixed: "0.10.1-0"}}}},
	}}}
}

func noticeGraph(version string) *depsdev.DependenciesResponse {
	return &depsdev.DependenciesResponse{Nodes: []depsdev.DependencyNode{
		{VersionKey: depsdev.DependencyVersionKey{Name: "parent", Version: version}, Relation: "SELF"},
		{VersionKey: depsdev.DependencyVersionKey{Name: "lzw", Version: "0.10.0"}, Relation: "DIRECT"},
	}}
}

func assessNotice(t *testing.T, a *domain.Analysis) *domain.AssessmentResult {
	t.Helper()
	now := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	old := now.AddDate(-3, 0, 0)
	a.RepoState = &domain.RepoState{DaysSinceLastCommit: 1000, LatestHumanCommit: &old, CommitStats: &domain.CommitStats{}}
	res, err := domain.NewLifecycleAssessorService().Assess(t.Context(), domain.AssessmentInput{Analysis: a, Now: now})
	if err != nil || res == nil {
		t.Fatalf("assessment=%v err=%v", res, err)
	}
	return res
}

// TestMaintenanceNoticeQueries checks independent package and by-ID failures for both relations.
func TestMaintenanceNoticeQueries(t *testing.T) {
	t.Parallel()
	const marker = "Flagged unmaintained by RUSTSEC-2020-0144"
	const residual = "Unmaintained, unpatched vulnerabilities"
	for _, tc := range []struct {
		pkg, id            string
		own, dep, failures int
		label, reason      string
	}{
		{"ok", "ok", 0, 0, 0, "Stalled", marker},
		{"error", "ok", 1, 0, 0, "EOL-Effective", residual},
		{"ok", "error", 1, 1, 1, "Stalled", marker},
		{"error", "error", 1, 1, 1, "EOL-Effective", residual},
		{"ok", "timeout", 1, 1, 1, "Stalled", marker},
		{"error", "timeout", 1, 1, 1, "EOL-Effective", residual},
		{"empty", "ok", 1, 0, 0, "EOL-Effective", residual},
		{"ok", "404", 1, 1, 0, "Stalled", marker},
		{"ok", "detail failed", 1, 1, 0, "Stalled", marker},
	} {
		for _, name := range []string{"lzw", "parent"} {
			t.Run(name+"/"+tc.pkg+"/"+tc.id, func(t *testing.T) {
				t.Parallel()
				f := &noticeOSV{timeout: tc.id == "timeout", notFound: tc.id == "404"}
				if tc.pkg == "error" {
					f.packageErr = errors.New("crate unavailable")
				}
				if tc.pkg == "ok" && name == "lzw" {
					f.packageRecords = []domain.AdvisoryRecord{lzwRecord()}
				}
				if tc.id == "error" {
					f.idErr = errors.New("ID unavailable")
				}
				dd := &stubDepsDevClient{}
				if tc.id != "detail failed" {
					dd.advisoryDetails = map[string]*depsdev.AdvisoryDetail{noticeID: {}}
				}
				svc := &IntegrationService{depsdevClient: dd, osvClient: f}
				if f.timeout {
					svc.osvFactsBudget = 100 * time.Millisecond
				}
				p := "pkg:cargo/" + name + "@0.10.0"
				a := analysisFor(p, "cargo")
				vd := &domain.VersionDetail{Version: "0.10.0"}
				a.ReleaseInfo = &domain.ReleaseInfo{StableVersion: vd}
				analyses := map[string]*domain.Analysis{p: a}
				var graphs map[string]*depsdev.DependenciesResponse
				want := tc.own
				if name == "lzw" {
					vd.Advisories = []domain.Advisory{{ID: noticeID}}
				} else {
					want = tc.dep
					graphs = map[string]*depsdev.DependenciesResponse{p: noticeGraph(vd.Version)}
					dd.transitiveAdvisoryResults = map[string][]depsdev.AdvisoryKey{"lzw@0.10.0": {{ID: noticeID}}}
				}
				svc.primeOSVNoAdvisories(t.Context(), analyses)
				svc.enrichAdvisoryDBState(t.Context(), analyses)
				confirmed, direct := svc.enrichAdvisorySeverity(t.Context(), analyses, true)
				dep := svc.enrichTransitiveAdvisories(t.Context(), []string{p}, analyses, graphs, confirmed)
				separateMaintenanceNotices(analyses, direct, dep)
				refs := []osv.PackageRef{{Ecosystem: "crates.io", Name: name}}
				ids := []string{noticeID}
				if tc.id == "detail failed" {
					ids = nil
				}
				if !slices.Equal(f.primes, refs) || !slices.Equal(f.queries, refs) || !slices.Equal(f.calls, ids) {
					t.Fatalf("prime=%v queries=%v ids=%v", f.primes, f.queries, f.calls)
				}
				if (a.AdvisoryDBState == nil) != (tc.pkg == "error") || a.AdvisoryDBUnmaintained() != (name == "lzw" && tc.pkg == "ok") {
					t.Fatalf("state=%+v", a.AdvisoryDBState)
				}
				n, list := a.ReleaseInfo.LatestAdvisories()
				relation, via := domain.AdvisoryRelationDirect, ""
				if name == "parent" {
					relation, via = domain.AdvisoryRelationTransitive, "lzw@0.10.0"
				}
				checkMaintenanceNotice(t, vd, 1-want, relation, via)
				if n != want || len(list) != want || domain.CountCVSS4LookupFailures(analyses) != tc.failures {
					t.Fatalf("got %v, want %d kept and %d warnings", list, want, tc.failures)
				}
				if n == 1 && (list[0].ID != noticeID || list[0].CVSS4LookupFailed != (tc.failures == 1)) {
					t.Errorf("retained=%+v", list)
				}
				if name == "lzw" {
					res := assessNotice(t, a)
					if res.Label != tc.label || res.Reason != tc.reason {
						t.Errorf("got %s %q, want %s %q", res.Label, res.Reason, tc.label, tc.reason)
					}
				}
			})
		}
	}
}

// TestMaintenanceNoticeBudget checks queued and in-flight failures without additional requests.
func TestMaintenanceNoticeBudget(t *testing.T) {
	t.Parallel()
	f := &noticeOSV{timeout: true}
	dd := &stubDepsDevClient{advisoryDetails: make(map[string]*depsdev.AdvisoryDetail)}
	vd := &domain.VersionDetail{Version: "0.10.0"}
	for i := range osvFactWorkers + 2 {
		id := fmt.Sprintf("RUSTSEC-%02d", i)
		dd.advisoryDetails[id] = &depsdev.AdvisoryDetail{}
		vd.Advisories = append(vd.Advisories, domain.Advisory{ID: id})
	}
	a := analysisFor(noticePURL, "cargo")
	a.ReleaseInfo = &domain.ReleaseInfo{StableVersion: vd}
	a.AdvisoryDBState = &domain.AdvisoryDBState{Unmaintained: true, AdvisoryID: "RUSTSEC-00"}
	analyses := map[string]*domain.Analysis{noticePURL: a}
	svc := &IntegrationService{depsdevClient: dd, osvClient: f, osvFactsBudget: 150 * time.Millisecond}
	_, direct := svc.enrichAdvisorySeverity(t.Context(), analyses, true)
	separateMaintenanceNotices(analyses, direct, nil)
	checkMaintenanceNotice(t, vd, 0, "", "")
	if len(f.calls) == 0 || len(f.calls) >= len(vd.Advisories) || len(vd.Advisories) != osvFactWorkers+2 || domain.CountCVSS4LookupFailures(analyses) != 1 {
		t.Fatalf("calls=%v advisories=%v", f.calls, vd.Advisories)
	}
	for _, a := range vd.Advisories {
		if !a.CVSS4LookupFailed {
			t.Errorf("missing failure on %s", a.ID)
		}
	}
}

// TestMaintenanceNoticeScope checks provenance, slot selection and isolation across ecosystems.
func TestMaintenanceNoticeScope(t *testing.T) {
	t.Parallel()
	const dep = "lzw@0.10.0"
	for _, tc := range []struct {
		name, graph            string
		direct, marked, shared bool
		wantStable, wantMax    int
	}{
		{"dependency", "1.0.0", false, false, false, 0, 0},
		{"graph mismatch", "2.0.0", false, false, false, 0, 0},
		{"direct wins", "1.0.0", true, false, false, 1, 0},
		{"marked direct wins", "1.0.0", true, true, false, 0, 0},
		{"shared detail", "1.0.0", true, true, true, 0, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			dd := &stubDepsDevClient{advisoryDetails: map[string]*depsdev.AdvisoryDetail{noticeID: {}, "GHSA-real": {CVSS3Score: 5}},
				transitiveAdvisoryResults: map[string][]depsdev.AdvisoryKey{dep: {{ID: noticeID}, {ID: noticeID}, {ID: "GHSA-real"}}}}
			f := &noticeOSV{}
			svc := &IntegrationService{depsdevClient: dd, osvClient: f}
			a := analysisFor(noticePURL, "cargo")
			stable := &domain.VersionDetail{Version: "1.0.0"}
			maxVersion := &domain.VersionDetail{Version: "1.0.0"}
			if tc.shared {
				maxVersion = stable
			}
			if tc.direct {
				stable.Advisories = []domain.Advisory{{ID: noticeID}}
			}
			if tc.marked {
				a.AdvisoryDBState = &domain.AdvisoryDBState{Unmaintained: true, AdvisoryID: noticeID}
			}
			a.ReleaseInfo = &domain.ReleaseInfo{StableVersion: stable, MaxSemverVersion: maxVersion}
			analyses := map[string]*domain.Analysis{noticePURL: a}
			confirmed, direct := svc.enrichAdvisorySeverity(t.Context(), analyses, true)
			transitive := svc.enrichTransitiveAdvisories(t.Context(), []string{noticePURL}, analyses, map[string]*depsdev.DependenciesResponse{noticePURL: noticeGraph(tc.graph)}, confirmed)
			real := 0
			if tc.graph == stable.Version {
				real = 1
			}
			if len(stable.Advisories) != 2*real {
				t.Fatalf("before partition: %v", stable.Advisories)
			}
			separateMaintenanceNotices(analyses, direct, transitive)
			for _, slot := range []struct {
				vd   *domain.VersionDetail
				want int
			}{{stable, tc.wantStable}, {maxVersion, tc.wantMax}} {
				if tc.direct && slot.vd == stable {
					checkMaintenanceNotice(t, slot.vd, real-slot.want, domain.AdvisoryRelationDirect, "")
				} else {
					checkMaintenanceNotice(t, slot.vd, real, domain.AdvisoryRelationTransitive, dep)
				}
				if slot.vd.DirectAdvisoryCount() != slot.want || slot.vd.TransitiveAdvisoryCount() != real {
					t.Fatalf("survivors=%v", slot.vd.Advisories)
				}
				if real == 1 && (len(slot.vd.Advisories) == 0 || slot.vd.Advisories[0].ID != "GHSA-real" || slot.vd.Advisories[0].DependencyName != dep) {
					t.Errorf("lost graph provenance %v", slot.vd.Advisories)
				}
			}
			wantCalls := 1
			if tc.direct {
				wantCalls++
			}
			if len(f.calls) != wantCalls {
				t.Errorf("by-ID calls=%v, want %d", f.calls, wantCalls)
			}
		})
	}
}

// TestMaintenanceNoticeEcosystems checks a shared ID in a mixed batch.
func TestMaintenanceNoticeEcosystems(t *testing.T) {
	t.Parallel()
	rec := lzwRecord()
	rec.NoSeverityEntries = true
	facts := map[string]domain.AdvisoryRecord{noticeID: rec}
	analyses := map[string]*domain.Analysis{}
	for _, eco := range []string{"cargo", "npm", "golang", "pypi", "maven"} {
		p := "pkg:" + eco + "/lzw@0.10.0"
		if eco == "maven" {
			p = "pkg:maven/example/lzw@0.10.0"
		}
		a := analysisFor(p, eco)
		vd := &domain.VersionDetail{Version: "0.10.0", Advisories: []domain.Advisory{{ID: noticeID, Relation: domain.AdvisoryRelationTransitive, DependencyName: "lzw@0.10.0"}}}
		a.ReleaseInfo = &domain.ReleaseInfo{MaxSemverVersion: vd}
		analyses[eco] = a
	}
	for _, key := range []string{"marked", "unmarked"} {
		a := analysisFor(noticePURL, "cargo")
		a.ReleaseInfo = &domain.ReleaseInfo{MaxSemverVersion: &domain.VersionDetail{Version: "0.10.0", Advisories: []domain.Advisory{{ID: noticeID}}}}
		if key == "marked" {
			a.AdvisoryDBState = &domain.AdvisoryDBState{Unmaintained: true, AdvisoryID: noticeID}
		}
		analyses[key] = a
	}
	fallback := analysisFor(noticePURL, "cargo")
	fallback.ReleaseInfo = &domain.ReleaseInfo{RequestedVersion: &domain.VersionDetail{Advisories: []domain.Advisory{{ID: noticeID}}}}
	fallback.AdvisoryDBState = &domain.AdvisoryDBState{Unmaintained: true, AdvisoryID: noticeID}
	analyses["fallback"] = fallback
	separateMaintenanceNotices(analyses, facts, facts)
	for eco, a := range analyses {
		n, _ := a.ReleaseInfo.LatestAdvisories()
		vd := a.ReleaseInfo.LatestVersionDetail()
		if eco == "fallback" {
			checkMaintenanceNotice(t, vd, 0, "", "")
			if n != 1 {
				t.Error("requested-only entry removed")
			}
			continue
		}
		res := assessNotice(t, a)
		switch eco {
		case "marked":
			checkMaintenanceNotice(t, vd, 1, domain.AdvisoryRelationDirect, "")
			if n != 0 || res.Label != "Stalled" || res.Reason != "Flagged unmaintained by "+noticeID {
				t.Errorf("marked: count=%d assessment=%+v", n, res)
			}
		case "unmarked":
			checkMaintenanceNotice(t, vd, 0, "", "")
			if n != 1 || res.Label != "EOL-Effective" || res.Reason != "Unmaintained, unpatched vulnerabilities" {
				t.Errorf("unmarked: count=%d assessment=%+v", n, res)
			}
		case "cargo":
			checkMaintenanceNotice(t, vd, 1, domain.AdvisoryRelationTransitive, "lzw@0.10.0")
			if n != 0 || res.Label != "Legacy-Safe" {
				t.Errorf("cargo: count=%d assessment=%+v", n, res)
			}
		default:
			checkMaintenanceNotice(t, vd, 0, "", "")
			if n != 1 || res.Label != "Stalled" || res.Reason != "Unmaintained; dependency advisories of unknown severity" {
				t.Errorf("%s: count=%d assessment=%+v", eco, n, res)
			}
		}
	}
}

// TestMaintenanceNoticeOrder checks per-slot provenance across repeated partitioning.
func TestMaintenanceNoticeOrder(t *testing.T) {
	t.Parallel()
	const mirror = "GHSA-lzw-mirror"
	const other = "RUSTSEC-dependency"
	own := domain.Advisory{ID: noticeID, Relation: domain.AdvisoryRelationDirect, Title: "Maintenance notice"}
	alias := domain.Advisory{ID: mirror, Relation: domain.AdvisoryRelationDirect}
	dep := domain.Advisory{ID: other, Relation: domain.AdvisoryRelationTransitive, DependencyName: "lzw@0.9.0"}
	real := domain.Advisory{ID: "GHSA-real"}
	r := lzwRecord()
	r.NoSeverityEntries = true
	r.Aliases = []string{mirror}
	direct := map[string]domain.AdvisoryRecord{noticeID: r, mirror: {ID: mirror, NoSeverityEntries: true}}
	r.ID, r.Aliases = other, nil
	transitive := map[string]domain.AdvisoryRecord{other: r}
	a := analysisFor(noticePURL, "cargo")
	a.AdvisoryDBState = &domain.AdvisoryDBState{Unmaintained: true, AdvisoryID: noticeID, MarkerIDs: []string{mirror}}
	stable := &domain.VersionDetail{Version: "0.10.0", Advisories: []domain.Advisory{alias, real, own, dep}}
	maxVersion := &domain.VersionDetail{Version: "0.11.0", Advisories: []domain.Advisory{own, alias}}
	a.ReleaseInfo = &domain.ReleaseInfo{StableVersion: stable, MaxSemverVersion: maxVersion}
	for pass := range 2 {
		separateMaintenanceNotices(map[string]*domain.Analysis{noticePURL: a}, direct, transitive)
		if !slices.Equal(stable.MaintenanceNotices, []domain.Advisory{alias, own, dep}) || !slices.Equal(stable.Advisories, []domain.Advisory{real}) {
			t.Errorf("pass %d stable = %+v", pass, stable)
		}
		if !slices.Equal(maxVersion.MaintenanceNotices, []domain.Advisory{own, alias}) || len(maxVersion.Advisories) != 0 {
			t.Errorf("pass %d max = %+v", pass, maxVersion)
		}
	}
}

func checkMaintenanceNotice(t *testing.T, vd *domain.VersionDetail, count int, relation, via string) {
	t.Helper()
	if vd == nil {
		t.Fatal("missing version detail")
	}
	if len(vd.MaintenanceNotices) != count {
		t.Fatalf("notices = %v, want %d", vd.MaintenanceNotices, count)
	}
	for _, n := range vd.MaintenanceNotices {
		if n.ID != noticeID || n.Relation != relation || n.DependencyName != via {
			t.Errorf("notice = %+v, want %s %s via %q", n, noticeID, relation, via)
		}
	}
}
