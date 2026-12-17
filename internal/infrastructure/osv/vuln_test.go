package osv

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	domain "github.com/future-architect/uzomuzo-oss/internal/domain/analysis"
)

type byIDRoundTripper func(*http.Request) (*http.Response, error)

func (f byIDRoundTripper) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestGetVulnCVSS4(t *testing.T) {
	const full = "CVSS:4.0/AV:N/AC:L/AT:N/PR:N/UI:N/VC:H/VI:H/VA:H/SC:H/SI:H/SA:H/E:U"
	const none = "CVSS:4.0/AV:N/AC:L/AT:N/PR:N/UI:N/VC:N/VI:N/VA:N/SC:N/SI:N/SA:N"
	const vcc3 = "CVSS:4.0/AV:N/AC:L/AT:N/PR:N/UI:N/VC:N/VI:N/VA:H/SC:N/SI:N/SA:N/E:U/S:N/AU:Y/R:U/V:D/RE:M/U:Amber"
	const ph9p = "CVSS:4.0/AV:N/AC:L/AT:N/PR:N/UI:N/VC:H/VI:N/VA:N/SC:N/SI:N/SA:N/E:P"
	for _, tc := range []struct {
		name, id, severity, reviewed, band string
		score                              float64
		known                              bool
	}{
		{"GHSA-vcc3 published OSV", "GHSA-vcc3-ghjq-m6fr", `[{"type":"CVSS_V4","score":"` + vcc3 + `"}]`, "MODERATE", "MEDIUM", 6.6, true},
		{"GHSA-ph9p published OSV", "GHSA-ph9p-34f9-6g65", `[{"type":"CVSS_V4","score":"` + ph9p + `"}]`, "HIGH", "HIGH", 7.7, true},
		{"published threat", "GHSA-cvss4-test", `[{"type":"CVSS_V4","score":"` + full + `"}]`, "", "CRITICAL", 9.1, true},
		{"none", "GHSA-cvss4-test", `[{"type":"CVSS_V4","score":"` + none + `"}]`, "", "NONE", 0, true},
		{"malformed top level", "GHSA-cvss4-test", `{"score":"bad"}`, "", "", 0, false},
		{"invalid vector", "GHSA-cvss4-test", `[{"type":"CVSS_V4","score":"CVSS:4.0/INVALID"}]`, "", "", 0, false},
		{"duplicate v4 vectors", "GHSA-cvss4-test", `[{"type":"CVSS_V4","score":"` + full + `"},{"type":"CVSS_V4","score":"` + none + `"}]`, "", "", 0, false},
		{"duplicate metric", "GHSA-cvss4-test", `[{"type":"CVSS_V4","score":"` + none + `/AV:N"}]`, "", "", 0, false},
		{"v3 only", "GHSA-cvss4-test", `[{"type":"CVSS_V3","score":"CVSS:3.1/AV:N"}]`, "", "", 0, false},
		{"null severity element", "GHSA-cvss4-test", `[null,{"type":"CVSS_V4","score":"` + full + `"}]`, "", "", 0, false},
		{"non-string score on non-v4 entry", "GHSA-cvss4-test", `[{"type":"CVSS_V3","score":3},{"type":"CVSS_V4","score":"` + full + `"}]`, "", "", 0, false},
		{"v3 and v4 entries", "GHSA-cvss4-test", `[{"type":"CVSS_V3","score":"CVSS:3.1/AV:N/AC:L/PR:N/UI:N/S:U/C:H/I:H/A:H"},{"type":"CVSS_V4","score":"` + full + `"}]`, "", "CRITICAL", 9.1, true},
		{"v4 entry with extra key", "GHSA-cvss4-test", `[{"type":"CVSS_V4","score":"` + full + `","extra":1}]`, "", "CRITICAL", 9.1, true},
		{"non-v4 entry without score before v4", "GHSA-cvss4-test", `[{"type":"Ubuntu"},{"type":"CVSS_V4","score":"` + full + `"}]`, "", "CRITICAL", 9.1, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := NewClient()
			c.SetHTTPClient(&http.Client{Transport: byIDRoundTripper(func(r *http.Request) (*http.Response, error) {
				body := `{"id":"` + tc.id + `","database_specific":{"severity":"` + tc.reviewed + `"},"severity":` + tc.severity + `}`
				return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body)), Header: make(http.Header), Request: r}, nil
			})})
			rec, found, err := c.GetVuln(context.Background(), tc.id)
			if err != nil || !found || rec.NoSeverityEntries || rec.CVSS4Known != tc.known || rec.CVSS4Score != tc.score || rec.Severity != tc.reviewed || domain.SeverityFromScore(rec.CVSS4Score, rec.CVSS4Known) != tc.band {
				t.Fatalf("GetVuln: rec=%+v found=%v err=%v; want score=%v known=%v band=%s reviewed=%s", rec, found, err, tc.score, tc.known, tc.band, tc.reviewed)
			}
		})
	}
}

func TestGetVulnAmbiguousSeverityKey(t *testing.T) {
	const id = "GHSA-ambiguous-severity"
	const zero = "CVSS:4.0/AV:N/AC:L/AT:N/PR:N/UI:N/VC:N/VI:N/VA:N/SC:N/SI:N/SA:N"
	const high = "CVSS:4.0/AV:N/AC:L/AT:N/PR:N/UI:N/VC:H/VI:H/VA:H/SC:H/SI:H/SA:H"
	for _, tc := range []struct{ name, field string }{
		{"duplicate key", `"severity":[],"severity":[{"type":"CVSS_V4","score":"` + zero + `"}]`},
		{"variant spelling", `"Severity":[{"type":"CVSS_V4","score":"` + zero + `"}]`},
		{"duplicate score in entry", `"severity":[{"type":"CVSS_V4","score":"` + high + `","score":"` + zero + `"}]`},
		{"variant score in entry", `"severity":[{"type":"CVSS_V4","score":"` + high + `","Score":"` + zero + `"}]`},
		{"variant type in entry", `"severity":[{"type":"CVSS_V3","Type":"CVSS_V4","score":"` + zero + `"}]`},
		{"long s in entry key", `"severity":[{"type":"CVSS_V4","score":"` + high + `","ſcore":"` + zero + `"}]`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := NewClient()
			var calls atomic.Int32
			c.SetHTTPClient(&http.Client{Transport: byIDRoundTripper(func(r *http.Request) (*http.Response, error) {
				calls.Add(1)
				body := `{"id":"` + id + `",` + tc.field + `}`
				return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body)), Header: make(http.Header), Request: r}, nil
			})})
			rec, found, err := c.GetVuln(context.Background(), id)
			if err != nil || !found || rec.NoSeverityEntries || rec.CVSS4Known || rec.CVSS4Score != 0 || calls.Load() != 1 {
				t.Fatalf("record=%+v found=%v err=%v calls=%d", rec, found, err, calls.Load())
			}
		})
	}
}

func TestMalformedTopLevelSeverityDoesNotBreakPackageResponses(t *testing.T) {
	const malicious = `{"id":"MAL-2026-0001","summary":"Malicious package","severity":{"unexpected":"shape"},"affected":[{"package":{"name":"evil","ecosystem":"npm"},"versions":["1.0.0"]}]}`
	var query queryResponse
	if err := json.Unmarshal([]byte(`{"vulns":[`+malicious+`]}`), &query); err != nil {
		t.Fatal(err)
	}
	if len(query.Vulns) != 1 {
		t.Fatalf("query records=%d", len(query.Vulns))
	}
	if rec, ok := toRecord(&query.Vulns[0]); !ok || rec.ID != "MAL-2026-0001" {
		t.Fatalf("query record=%+v ok=%v", rec, ok)
	}
	batch, err := decodeBatchResults([]byte(`{"results":[{"vulns":[` + malicious + `]}]}`))
	if err != nil || len(batch) != 1 || batch[0].clean {
		t.Fatalf("batch=%v err=%v", batch, err)
	}
}

func TestClient_GetVulnRejectsInvalidWithdrawalEvidence(t *testing.T) {
	const id = "GHSA-invalid-evidence"
	for _, tc := range []struct {
		name string
		body string
	}{
		{"invalid timestamp", `{"id":"GHSA-invalid-evidence","withdrawn":"not-a-timestamp"}`},
		{"duplicate withdrawn", `{"id":"GHSA-invalid-evidence","withdrawn":"2026-10-22T19:21:04Z","withdrawn":"2026-10-23T00:00:00Z"}`},
		{"case variant withdrawn", `{"id":"GHSA-invalid-evidence","Withdrawn":"2026-10-22T19:21:04Z"}`},
		{"duplicate id", `{"id":"GHSA-other","id":"GHSA-invalid-evidence","withdrawn":"2026-10-22T19:21:04Z"}`},
		{"case variant id", `{"ID":"GHSA-invalid-evidence","withdrawn":"2026-10-22T19:21:04Z"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int32
			c := NewClient()
			c.SetHTTPClient(&http.Client{Transport: byIDRoundTripper(func(r *http.Request) (*http.Response, error) {
				if r.URL.Path != "/v1/vulns/"+id {
					t.Errorf("path=%q", r.URL.Path)
				}
				calls.Add(1)
				return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(tc.body)), Header: make(http.Header), Request: r}, nil
			})})
			for range 2 {
				if rec, found, err := c.GetVuln(context.Background(), id); err == nil || found || rec.Withdrawn {
					t.Errorf("GetVuln: rec=%+v found=%v err=%v, want uncached failure", rec, found, err)
				}
			}
			if got := calls.Load(); got != 2 {
				t.Errorf("calls=%d, want 2 because failures are not cached", got)
			}
		})
	}
}

func TestClient_GetVulnAcceptsNullOrEmptyWithdrawal(t *testing.T) {
	const id = "GHSA-unwithdrawn"
	for _, tc := range []struct {
		name  string
		value string
	}{
		{"null", "null"},
		{"empty", `""`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int32
			c := NewClient()
			c.SetHTTPClient(&http.Client{Transport: byIDRoundTripper(func(r *http.Request) (*http.Response, error) {
				calls.Add(1)
				body := `{"id":"GHSA-unwithdrawn","published":"2018-04-26T17:21:53Z","withdrawn":` + tc.value + `,"database_specific":{"severity":"HIGH"}}`
				return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body)), Header: make(http.Header), Request: r}, nil
			})})
			for range 2 {
				rec, found, err := c.GetVuln(context.Background(), id)
				if err != nil || !found || rec.Withdrawn || rec.Published.IsZero() || rec.Severity != "HIGH" {
					t.Errorf("GetVuln: rec=%+v found=%v err=%v", rec, found, err)
				}
			}
			if got := calls.Load(); got != 1 {
				t.Errorf("OSV calls=%d, want 1 cached valid answer", got)
			}
		})
	}
}

func TestClient_GetVuln(t *testing.T) {
	t.Parallel()
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		switch r.URL.Path {
		case "/v1/vulns/GHSA-jp4x-w63m-7wgm":
			_, _ = w.Write([]byte(`{"id":"GHSA-jp4x-w63m-7wgm","published":"2018-04-26T17:21:53Z","summary":"hoek prototype pollution","database_specific":{"severity":"moderate"}}`))
		case "/v1/vulns/GHSA-hp3w-g68c-fv3c":
			_, _ = w.Write([]byte(`{"id":"GHSA-hp3w-g68c-fv3c","published":"2026-09-24T00:00:00Z","withdrawn":"2026-10-22T19:21:04Z"}`))
		case "/v1/vulns/GHSA-other-answer":
			_, _ = w.Write([]byte(`{"id":"GHSA-not-what-was-asked","published":"2020-01-01T00:00:00Z"}`))
		case "/v1/vulns/GHSA-odd-severity":
			_, _ = w.Write([]byte(`{"id":"GHSA-odd-severity","published":"2020-01-01T00:00:00Z","database_specific":{"severity":{"level":"high"}}}`))
		case "/v1/vulns/GHSA-null-severity":
			_, _ = w.Write([]byte(`{"id":"GHSA-null-severity","published":"2020-01-01T00:00:00Z","database_specific":{"severity":null}}`))
		case "/v1/vulns/GHSA-server-error":
			w.WriteHeader(http.StatusInternalServerError)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)
	c := newTestClient(t, srv.URL)
	c.SetCacheTTL(time.Minute)
	ctx := context.Background()

	rec, found, err := c.GetVuln(ctx, "GHSA-jp4x-w63m-7wgm")
	if err != nil || !found {
		t.Fatalf("GetVuln: found=%v err=%v", found, err)
	}
	if want := time.Date(2018, 4, 26, 17, 21, 53, 0, time.UTC); !rec.Published.Equal(want) {
		t.Errorf("Published: got %v, want %v", rec.Published, want)
	}
	if rec.Withdrawn {
		t.Errorf("Withdrawn: got true, want false")
	}
	if rec.Severity != "MODERATE" {
		t.Errorf("Severity: got %q, want MODERATE", rec.Severity)
	}

	rec, found, err = c.GetVuln(ctx, "GHSA-hp3w-g68c-fv3c")
	if err != nil || !found || !rec.Withdrawn {
		t.Fatalf("withdrawn record: found=%v withdrawn=%v err=%v", found, rec.Withdrawn, err)
	}

	if _, found, err = c.GetVuln(ctx, "GHSA-xxxx-xxxx-xxxx"); err != nil || found {
		t.Fatalf("404: found=%v err=%v, want not found and no error", found, err)
	}
	// A severity that is not a string is an unrecognized rating: not a failed
	// lookup, and not "no rating" either.
	if rec, found, err = c.GetVuln(ctx, "GHSA-odd-severity"); err != nil || !found || rec.Severity != unrecognizedRating {
		t.Fatalf("non-string severity: found=%v severity=%q err=%v, want found, %s, no error", found, rec.Severity, err, unrecognizedRating)
	}
	if rec, found, err = c.GetVuln(ctx, "GHSA-null-severity"); err != nil || !found || rec.Severity != unrecognizedRating {
		t.Fatalf("null severity: found=%v severity=%q err=%v, want found, %s, no error", found, rec.Severity, err, unrecognizedRating)
	}
	// An omitted severity is no rating (hp3w above has no database_specific).
	if rec, _, _ = c.GetVuln(ctx, "GHSA-hp3w-g68c-fv3c"); rec.Severity != "" {
		t.Errorf("omitted severity: got %q, want empty", rec.Severity)
	}
	if _, _, err = c.GetVuln(ctx, "GHSA-other-answer"); err == nil {
		t.Errorf("an answer naming another ID must be an error")
	}

	// Cached: the second lookup of a found and a 404 ID sends no request.
	before := calls.Load()
	_, _, _ = c.GetVuln(ctx, "GHSA-jp4x-w63m-7wgm")
	_, _, _ = c.GetVuln(ctx, "GHSA-xxxx-xxxx-xxxx")
	if got := calls.Load(); got != before {
		t.Errorf("cached lookups sent %d requests, want 0", got-before)
	}
	// SetCacheTTL drops the cached answers, so a later withdrawal or a record
	// published after a 404 is seen.
	c.SetCacheTTL(time.Minute)
	before = calls.Load()
	_, _, _ = c.GetVuln(ctx, "GHSA-jp4x-w63m-7wgm")
	_, _, _ = c.GetVuln(ctx, "GHSA-xxxx-xxxx-xxxx")
	if got := calls.Load() - before; got != 2 {
		t.Errorf("after SetCacheTTL: %d requests, want 2", got)
	}
	// A disabled cache asks every time.
	c.SetCacheTTL(0)
	before = calls.Load()
	_, _, _ = c.GetVuln(ctx, "GHSA-jp4x-w63m-7wgm")
	_, _, _ = c.GetVuln(ctx, "GHSA-jp4x-w63m-7wgm")
	if got := calls.Load() - before; got != 2 {
		t.Errorf("with caching off: %d requests, want 2", got)
	}
	// Not cached, even with caching on: an error is retried on the next call.
	c.SetCacheTTL(time.Minute)
	_, _, err = c.GetVuln(ctx, "GHSA-server-error")
	if err == nil {
		t.Fatalf("500: want error")
	}
	n := calls.Load()
	_, _, _ = c.GetVuln(ctx, "GHSA-server-error")
	if calls.Load() == n {
		t.Errorf("an error answer must not be cached")
	}
}

// TestClient_GetVuln_ResetDuringRequest checks that an answer to a request
// sent before SetCacheTTL is not stored after it: the reset must not be undone
// by a slow response, for a found record and for a 404 alike.
func TestClient_GetVuln_ResetDuringRequest(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ name, id, body string }{
		{"found", "GHSA-slow-found", `{"id":"GHSA-slow-found","published":"2018-04-26T17:21:53Z"}`},
		{"not found", "GHSA-slow-missing", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			arrived := make(chan struct{}, 4)
			release := make(chan struct{})
			var calls atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				if calls.Add(1) == 1 {
					arrived <- struct{}{}
					<-release
				}
				if tc.body == "" {
					w.WriteHeader(http.StatusNotFound)
					return
				}
				_, _ = w.Write([]byte(tc.body))
			}))
			t.Cleanup(srv.Close)
			c := newTestClient(t, srv.URL)
			c.SetCacheTTL(time.Minute)

			done := make(chan struct{})
			go func() {
				defer close(done)
				_, _, _ = c.GetVuln(context.Background(), tc.id)
			}()
			<-arrived
			c.SetCacheTTL(time.Minute)
			close(release)
			<-done

			_, _, _ = c.GetVuln(context.Background(), tc.id)
			if got := calls.Load(); got != 2 {
				t.Errorf("requests: got %d, want 2 (the answer to the request sent before the reset must not be cached)", got)
			}
		})
	}
}

// TestGetVulnMaintenanceEvidence checks both the by-ID projection and its use in a release.
func TestGetVulnMaintenanceEvidence(t *testing.T) {
	t.Parallel()
	const rust = "RUSTSEC-2022-0054"
	const ghsa = "GHSA-rc23-xxgq-x27g"
	const v3 = `{"type":"CVSS_V3","score":"CVSS:3.1/AV:N/AC:L/PR:N/UI:N/S:U/C:H/I:H/A:H"}`
	const v4 = `{"type":"CVSS_V4","score":"CVSS:4.0/AV:N/AC:L/AT:N/PR:N/UI:N/VC:H/VI:H/VA:H/SC:H/SI:H/SA:H"}`
	const pkg = `"package":{"ecosystem":"crates.io","name":"wee_alloc"},`
	const info = `"informational":"unmaintained"`
	const unsound = `"database_specific":{"informational":"unsound"}`
	const ranges = `"versions":["0.4.5"],"ranges":[{"type":"SEMVER","events":[{"introduced":"0"}]}],`
	for _, tc := range []struct {
		name, top, affected, db, sibling string
		clean                            bool
	}{
		{"absent", "", "", "", "", true},
		{"null", `"severity":null,`, "", "", "", true},
		{"empty", `"severity":[],`, "", "", "", true},
		{"nested null", "", `"severity":null,`, `"cvss":null,`, "", true},
		{"nested empty", "", `"severity":[],`, "", "", true},
		{"duplicate", `"severity":[` + v3 + `],"severity":[],`, "", "", "", false},
		{"variant", `"Severity":[],`, "", "", "", false},
		{"wrong type", `"severity":{},`, "", "", "", false},
		{"bad element", `"severity":[null],`, "", "", "", false},
		{"two v4", `"severity":[` + v4 + "," + v4 + `],`, "", "", "", false},
		{"broken v4", `"severity":[{"type":"CVSS_V4","score":"bad"}],`, "", "", "", false},
		{"only v3", `"severity":[` + v3 + `],`, "", "", "", false},
		{"affected v3", "", `"severity":[` + v3 + `],`, "", "", false},
		{"affected malformed", "", `"severity":"bad",`, "", "", false},
		{"affected duplicate", "", `"severity":[` + v3 + `],"severity":[],`, "", "", false},
		{"affected variant", "", `"Severity":null,`, "", "", false},
		{"nested cvss", "", "", `"cvss":"CVSS:3.1/AV:N/AC:L/PR:N/UI:N/S:U/C:H/I:H/A:H",`, "", false},
		{"cvss array", "", "", `"cvss":[],`, "", false},
		{"cvss duplicate", "", "", `"cvss":"bad","cvss":null,`, "", false},
		{"cvss variant", "", "", `"CVSS":null,`, "", false},
		{"other affected", "", "", "", `,{"package":{"name":"other","ecosystem":"crates.io"},"severity":[` + v3 + `]}`, false},
		{"unnamed affected", "", "", "", `,{"database_specific":{"cvss":"bad"}}`, false},
		{"missing package", "", "", "", `,{` + unsound + `}`, false},
		{"missing name", "", "", "", `,{"package":{"ecosystem":"crates.io"},` + unsound + `}`, false},
		{"null name", "", "", "", `,{"package":{"ecosystem":"crates.io","name":null},` + unsound + `}`, false},
		{"empty name", "", "", "", `,{"package":{"ecosystem":"crates.io","name":""},` + unsound + `}`, false},
		{"blank name", "", "", "", `,{"package":{"ecosystem":"crates.io","name":" "},` + unsound + `}`, false},
		{"missing ecosystem", "", "", "", `,{"package":{"name":"wee_alloc"},` + unsound + `}`, false},
		{"null ecosystem", "", "", "", `,{"package":{"name":"wee_alloc","ecosystem":null},` + unsound + `}`, false},
		{"empty ecosystem", "", "", "", `,{"package":{"name":"wee_alloc","ecosystem":""},` + unsound + `}`, false},
		{"blank ecosystem", "", "", "", `,{"package":{"name":"wee_alloc","ecosystem":" "},` + unsound + `}`, false},
		{"duplicate affected", `"affected":[],`, "", "", "", false},
		{"duplicate package", "", pkg, "", "", false},
		{"variant package", "", `"Package":{"name":"other"},`, "", "", false},
		{"duplicate database", "", `"database_specific":{},`, "", "", false},
		{"variant classification", "", "", `"Informational":"unsound",`, "", false},
		{"duplicate aliases", `"aliases":["RUSTSEC-other"],`, "", "", "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			for _, id := range []string{rust, ghsa} {
				alias := ghsa
				if id == ghsa {
					alias = rust
				}
				body := `{"id":"` + id + `",` + tc.top + `"aliases":["` + alias + `"],"affected":[{` + pkg + tc.affected + ranges + `"database_specific":{` + tc.db + info + `}}` + tc.sibling + `]}`
				c := NewClient()
				c.SetCacheTTL(time.Minute)
				calls := 0
				c.SetHTTPClient(&http.Client{Transport: byIDRoundTripper(func(r *http.Request) (*http.Response, error) {
					calls++
					if r.URL.Path != "/v1/vulns/"+id {
						t.Errorf("unexpected path %s", r.URL.Path)
					}
					return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body)), Header: make(http.Header), Request: r}, nil
				})})
				for range 2 {
					rec, found, err := c.GetVuln(t.Context(), id)
					if err != nil || !found || rec.CVSS4Known || rec.NoSeverityEntries != tc.clean {
						t.Fatalf("%s: rec=%+v found=%v err=%v", id, rec, found, err)
					}
					if tc.clean && (len(rec.Affected) != 1 || len(rec.Affected[0].Ranges) != 0 || len(rec.Affected[0].Versions) != 0 || rec.Affected[0].Informational != "unmaintained" || !slices.Equal(rec.Aliases, []string{alias})) {
						t.Fatalf("projection=%+v", rec)
					}
					other := domain.AdvisoryRecord{ID: alias, Aliases: []string{id}, NoSeverityEntries: true, Affected: []domain.AdvisoryAffected{{Name: "wee_alloc", Ecosystem: "crates.io", Informational: "unmaintained"}}}
					facts := map[string]domain.AdvisoryRecord{id: rec, alias: other}
					mark := &domain.AdvisoryDBState{Unmaintained: true, AdvisoryID: rust, MarkerIDs: []string{ghsa}}
					for _, relation := range []string{domain.AdvisoryRelationDirect, domain.AdvisoryRelationTransitive} {
						a := domain.Advisory{ID: id, Relation: relation}
						if relation == domain.AdvisoryRelationTransitive {
							a.DependencyName = "wee_alloc@0.4.5"
						}
						b := a
						b.ID = alias
						for _, list := range [][]domain.Advisory{{a}, {a, b}} {
							kept, moved := domain.PartitionMaintenanceNotices("wee_alloc", mark, list, facts, facts)
							wantMove := tc.clean && (id == rust || len(list) == 2)
							if slices.Contains(kept, a) == wantMove || slices.Contains(moved, a) != wantMove || len(kept)+len(moved) != len(list) {
								t.Fatalf("%s %s kept=%v moved=%v", id, relation, kept, moved)
							}
							if len(list) == 2 && slices.Contains(moved, b) != (tc.clean || alias == rust) {
								t.Fatalf("counterpart %s kept=%v moved=%v", alias, kept, moved)
							}
						}
					}
				}
				if calls != 1 {
					t.Errorf("GETs=%d, want 1", calls)
				}
			}
		})
	}
}

// TestGetVulnRustSecWithoutAffected keeps unscored RustSec IDs that name no affected crate.
func TestGetVulnRustSecWithoutAffected(t *testing.T) {
	t.Parallel()
	const id = "RUSTSEC-2022-0054"
	for _, tc := range []struct {
		name, body            string
		wantNoSeverityEntries bool
	}{
		{"omitted", `{"id":"RUSTSEC-2022-0054"}`, true},
		{"empty", `{"id":"RUSTSEC-2022-0054","affected":[]}`, true},
		{"nameless unsound", `{"id":"RUSTSEC-2022-0054","affected":[{"package":{"ecosystem":"crates.io"},"database_specific":{"informational":"unsound"}}]}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			c := NewClient()
			c.SetHTTPClient(&http.Client{Transport: byIDRoundTripper(func(r *http.Request) (*http.Response, error) {
				if r.Method != http.MethodGet || r.URL.Path != "/v1/vulns/"+id {
					t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
				}
				return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(tc.body)), Header: make(http.Header), Request: r}, nil
			})})
			rec, found, err := c.GetVuln(t.Context(), id)
			if err != nil || !found || rec.ID != id || rec.NoSeverityEntries != tc.wantNoSeverityEntries || len(rec.Affected) != 0 {
				t.Fatalf("record=%+v found=%v err=%v", rec, found, err)
			}
			facts := map[string]domain.AdvisoryRecord{id: rec}
			mark := &domain.AdvisoryDBState{Unmaintained: true, AdvisoryID: id}
			for _, a := range []domain.Advisory{
				{ID: id},
				{ID: id, Relation: domain.AdvisoryRelationDirect},
				{ID: id, Relation: domain.AdvisoryRelationTransitive, DependencyName: "wee_alloc@0.4.5"},
			} {
				kept, moved := domain.PartitionMaintenanceNotices("wee_alloc", mark, []domain.Advisory{a}, facts, facts)
				if !slices.Equal(kept, []domain.Advisory{a}) || len(moved) != 0 {
					t.Errorf("relation=%q kept=%v moved=%v, want only the original advisory", a.Relation, kept, moved)
				}
			}
		})
	}
}

// TestGetVulnMirrorWithoutClassification checks when a GHSA can rely on its RustSec alias.
func TestGetVulnMirrorWithoutClassification(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, affected          string
		wantAffected, wantMoved int
	}{
		{"named", `,"affected":[{"package":{"ecosystem":"crates.io","name":"wee_alloc"}}]`, 1, 2},
		{"omitted", "", 0, 2},
		{"empty", `,"affected":[]`, 0, 2},
		{"nameless unsound", `,"affected":[{"package":{"ecosystem":"crates.io"},"database_specific":{"informational":"unsound"}}]`, 0, 1},
		{"null name unsound", `,"affected":[{"package":{"ecosystem":"crates.io","name":null},"database_specific":{"informational":"unsound"}}]`, 0, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			checkMirrorAffected(t, tc.affected, tc.wantAffected, tc.wantMoved)
		})
	}
}

func checkMirrorAffected(t *testing.T, affected string, wantAffected, wantMoved int) {
	t.Helper()
	const rust = "RUSTSEC-2022-0054"
	const ghsa = "GHSA-rc23-xxgq-x27g"
	body := `{"id":"` + ghsa + `","aliases":["` + rust + `"]` + affected + `}`
	c := NewClient()
	c.SetHTTPClient(&http.Client{Transport: byIDRoundTripper(func(r *http.Request) (*http.Response, error) {
		if r.Method != http.MethodGet || r.URL.Path != "/v1/vulns/"+ghsa {
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
		}
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body)), Header: make(http.Header), Request: r}, nil
	})})
	rec, found, err := c.GetVuln(t.Context(), ghsa)
	if err != nil || !found || len(rec.Affected) != wantAffected {
		t.Fatalf("record=%+v found=%v err=%v", rec, found, err)
	}
	if wantAffected == 1 && (rec.Affected[0].Name != "wee_alloc" || rec.Affected[0].Ecosystem != "crates.io" || rec.Affected[0].Informational != "") {
		t.Fatalf("unexpected affected entry: %+v", rec.Affected[0])
	}
	facts := map[string]domain.AdvisoryRecord{
		ghsa: rec,
		rust: {ID: rust, Aliases: []string{ghsa}, NoSeverityEntries: true, Affected: []domain.AdvisoryAffected{{Name: "wee_alloc", Ecosystem: "crates.io", Informational: "unmaintained"}}},
	}
	mark := &domain.AdvisoryDBState{Unmaintained: true, AdvisoryID: rust, MarkerIDs: []string{ghsa}}
	for _, rel := range []string{domain.AdvisoryRelationDirect, domain.AdvisoryRelationTransitive} {
		t.Run(rel, func(t *testing.T) {
			via := ""
			if rel == domain.AdvisoryRelationTransitive {
				via = "wee_alloc@0.4.5"
			}
			entries := []domain.Advisory{{ID: rust, Relation: rel, DependencyName: via}, {ID: ghsa, Relation: rel, DependencyName: via}}
			kept, moved := domain.PartitionMaintenanceNotices("wee_alloc", mark, entries, facts, facts)
			if !slices.Equal(kept, entries[wantMoved:]) || !slices.Equal(moved, entries[:wantMoved]) {
				t.Fatalf("kept=%v moved=%v, want %d moved", kept, moved, wantMoved)
			}
		})
	}
}

// TestGetVulnMaintenanceCache checks that a reset replaces all classification evidence.
func TestGetVulnMaintenanceCache(t *testing.T) {
	t.Parallel()
	const id = "RUSTSEC-2022-0054"
	const prefix = `{"id":"RUSTSEC-2022-0054","published":"2022-01-01T00:00:00Z","database_specific":{"severity":"LOW"},`
	const affected = `"affected":[{"package":{"ecosystem":"crates.io","name":"wee_alloc"},"database_specific":{"informational":`
	c := NewClient()
	var body string
	calls := 0
	c.SetHTTPClient(&http.Client{Transport: byIDRoundTripper(func(r *http.Request) (*http.Response, error) {
		calls++
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body)), Header: make(http.Header), Request: r}, nil
	})})
	for _, tc := range []struct {
		suffix                       string
		wantErr, unscored, withdrawn bool
		info                         string
	}{
		{affected + `"unmaintained"`, true, false, false, ""},
		{affected + `false}}]}`, true, false, false, ""},
		{`"affected":[{"package":{"ecosystem":"crates.io","name":42}}]}`, true, false, false, ""},
		{`"affected":[{"package":{"ecosystem":true,"name":"wee_alloc"}}]}`, true, false, false, ""},
		{affected + `"unmaintained"}}]}`, false, true, false, "unmaintained"},
		{affected + `null}}]}`, false, true, false, ""},
		{affected + `" unmaintained "}}]}`, false, false, false, ""},
		{`"affected":null}`, false, false, false, ""},
		{`"withdrawn":"2022-02-01T00:00:00Z",` + affected + `"unmaintained"}}]}`, false, false, true, ""},
	} {
		c.SetCacheTTL(time.Minute)
		body = prefix + tc.suffix
		calls = 0
		for range 2 {
			rec, found, err := c.GetVuln(t.Context(), id)
			if (err != nil) != tc.wantErr || found == tc.wantErr {
				t.Fatalf("%s: found=%v err=%v", body, found, err)
			}
			if tc.wantErr {
				continue
			}
			if rec.Published.IsZero() || rec.Severity != "LOW" || rec.Withdrawn != tc.withdrawn || rec.NoSeverityEntries != tc.unscored {
				t.Fatalf("%s: record=%+v", body, rec)
			}
			if tc.unscored && (len(rec.Affected) != 1 || rec.Affected[0].Informational != tc.info) {
				t.Fatalf("%s: classification=%v", body, rec.Affected)
			}
		}
		if (tc.wantErr && calls != 2) || (!tc.wantErr && calls != 1) {
			t.Fatalf("%s: calls=%d", body, calls)
		}
	}
}
