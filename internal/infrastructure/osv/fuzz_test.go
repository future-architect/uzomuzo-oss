package osv

import (
	"encoding/json"
	"fmt"
	"math"
	"strings"
	"testing"
	"time"
	"unicode"

	domain "github.com/future-architect/uzomuzo-oss/internal/domain/analysis"
)

// FuzzCVSS4SeverityResponse checks the untrusted OSV severity decoding path.
func FuzzCVSS4SeverityResponse(f *testing.F) {
	for _, body := range []string{
		`{"id":"GHSA-vcc3-ghjq-m6fr","severity":[{"type":"CVSS_V4","score":"CVSS:4.0/AV:N/AC:L/AT:N/PR:N/UI:N/VC:N/VI:N/VA:H/SC:N/SI:N/SA:N/E:U/S:N/AU:Y/R:U/V:D/RE:M/U:Amber"}]}`,
		`{"id":"GHSA-ph9p-34f9-6g65","severity":[{"type":"CVSS_V4","score":"CVSS:4.0/AV:N/AC:L/AT:N/PR:N/UI:N/VC:H/VI:N/VA:N/SC:N/SI:N/SA:N/E:P"}]}`,
		`{"id":"GHSA-v4","severity":[{"type":"CVSS_V4","score":"CVSS:4.0/AV:N/AC:L/AT:N/PR:N/UI:N/VC:N/VI:N/VA:N/SC:H/SI:H/SA:H"}]}`,
		`{"id":"GHSA-v4","severity":{"type":"CVSS_V4"}}`,
		`{"id":"GHSA-v4","severity":[{"type":"CVSS_V4","score":"invalid"}]}`,
		`{"id":"GHSA-v4","severity":[{"type":"CVSS_V4","score":"CVSS:4.0/AV:P/AC:H/AT:P/PR:H/UI:A/VC:N/VI:N/VA:N/SC:N/SI:N/SA:N"}]}`,
	} {
		f.Add([]byte(body))
	}
	f.Fuzz(func(t *testing.T, body []byte) {
		var vuln wireVuln
		if err := json.Unmarshal(body, &vuln); err != nil {
			return
		}
		score, known, empty := scoreCVSS4(vuln.Severity)
		if known && (empty || math.IsNaN(score) || math.IsInf(score, 0) || score < 0 || score > 10) {
			t.Fatalf("invalid score %v for %q", score, body)
		}
	})
}

// osvFuzzSeeds are response bodies covering the shapes the decoder must survive:
// the real atty page, a withdrawn advisory, the version-bounded ring marker,
// wrong types where a string is expected, truncation, and deep nesting.
var osvFuzzSeeds = []string{
	attyPage,
	`{"vulns":[]}`,
	`{}`,
	``,
	`null`,
	`[]`,
	`{"vulns":null,"next_page_token":null}`,
	`{"vulns":[{"id":"RUSTSEC-2025-0010","published":"2025-03-05T12:00:00Z",
	  "affected":[{"package":{"name":"ring","ecosystem":"crates.io"},
	   "ranges":[{"type":"SEMVER","events":[{"introduced":"0.0.0-0"},{"fixed":"0.17.0"}]}],
	   "database_specific":{"informational":"unmaintained"}}]}]}`,
	`{"vulns":[{"id":"RUSTSEC-2025-0007","withdrawn":"2025-02-03T12:00:00Z","published":"2025-02-01T12:00:00Z"}]}`,
	`{"vulns":[{"id":123}]}`,
	`{"vulns":[{"id":"X","affected":[{"package":{"name":"a","ecosystem":"crates.io"},"versions":["1.0.0"]}]}]}`,
	`{"vulns":[{"id":"X","affected":[{"package":{"name":"a"},"ranges":[{"type":"GIT","events":[{}]}]}]}]}`,
	`{"vulns":[{"id":"X","summary":"\u0000 \u001b[31m\u200b\n\r"}]}`,
	`{"vulns":[{"id":"RUSTSEC-1","affected":[{"package":{"name":"a","ecosystem":"crates.io"},` +
		`"ranges":[{"type":"SEMVER","events":[{"introduced":"0"}]}],"database_specific":{"informational":"unmaintained"}}]}]}`,
	`{"vulns":[{"id":"RUSTSEC-2024-0375"`,
}

// FuzzDecodeQueryResponse exercises the OSV response decoder on attacker-shaped
// input: it must never panic, and whatever it produces must already be safe to
// print and carry an advisory identity.
func FuzzDecodeQueryResponse(f *testing.F) {
	for _, s := range osvFuzzSeeds {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, body string) {
		var resp queryResponse
		if err := json.Unmarshal([]byte(body), &resp); err != nil {
			return
		}
		for i := range resp.Vulns {
			rec, ok := toRecord(&resp.Vulns[i])
			if !ok {
				continue
			}
			if strings.TrimSpace(rec.ID) == "" {
				t.Fatalf("toRecord accepted a record with no advisory ID: %q", body)
			}
			for _, r := range rec.Summary {
				if unicode.IsSpace(r) {
					continue
				}
				if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
					t.Fatalf("summary kept a control/format rune %U: %q", r, body)
				}
			}
			if strings.ContainsAny(rec.Summary, "\n\r") {
				t.Fatalf("summary kept a line break: %q", rec.Summary)
			}
			for _, af := range rec.Affected {
				if strings.TrimSpace(af.Name) == "" {
					t.Fatalf("affected entry with no package name survived: %q", body)
				}
			}
		}
	})
}

// FuzzDecodeAndClassify runs the whole path a real response takes — decode, map,
// classify — and asserts the property that matters: a positive verdict implies
// every admission invariant held. This is the property whose earlier, weaker
// form admitted ring's version-bounded marker.
func FuzzDecodeAndClassify(f *testing.F) {
	for _, s := range osvFuzzSeeds {
		f.Add(s, "atty")
	}
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	f.Fuzz(func(t *testing.T, body, name string) {
		var resp queryResponse
		if err := json.Unmarshal([]byte(body), &resp); err != nil {
			return
		}
		recs := make([]domain.AdvisoryRecord, 0, len(resp.Vulns))
		for i := range resp.Vulns {
			if rec, ok := toRecord(&resp.Vulns[i]); ok {
				recs = append(recs, rec)
			}
		}
		state := domain.ClassifyUnmaintained(recs, "crates.io", name, now)
		if !state.Unmaintained {
			if state.AdvisoryID != "" {
				t.Fatalf("negative verdict carried evidence %q", state.AdvisoryID)
			}
			return
		}

		// Duplicate IDs are legal input, and the classifier may admit a later
		// record carrying an ID an earlier one also carries. The invariant is
		// that SOME record with the cited ID is admissible, not that the first
		// one is.
		admissible := false
		var why string
		for i := range recs {
			if recs[i].ID != state.AdvisoryID {
				continue
			}
			if err := checkAdmissible(&recs[i], name, now); err != nil {
				why = err.Error()
				continue
			}
			admissible = true
			break
		}
		if !admissible {
			if why == "" {
				t.Fatalf("verdict cites %q, which is not in the input", state.AdvisoryID)
			}
			t.Fatalf("verdict cites %q, but no record with that ID is admissible: %s", state.AdvisoryID, why)
		}
	})
}

// FuzzDecodeBatchResults exercises the querybatch decoder on attacker-shaped
// input: it must never panic, must return one outcome per result, and must mark
// a result clean only when that result is an object with no advisory, no
// explicit null vulns, and no further page.
func FuzzDecodeBatchResults(f *testing.F) {
	for _, s := range []string{
		`{"results":[{},{"vulns":[]},{"vulns":[{"id":"MAL-1"}]}]}`,
		`{"results":[{"vulns":null},{"next_page_token":"x"},null,1,"s",[]]}`,
		`{"results":[{"VULNS":null},{"Vulns":[{"id":"MAL-1"}]},{"vulns":null,"vulns":[]},{"NEXT_PAGE_TOKEN":"x"}]}`,
		`{"results":[{"vulnſ":[{"id":"MAL-1"}]}],"results":[{}]}`,
		`{"results":null}`,
		`{"results":{}}`,
		`{}`,
		``,
		`null`,
		`[]`,
		`{"results":[{"vulns":[{"id":"MAL-1"}]`,
		`{"results":[` + strings.Repeat(`[`, 512) + strings.Repeat(`]`, 512) + `]}`,
	} {
		f.Add([]byte(s))
	}
	f.Fuzz(func(t *testing.T, raw []byte) {
		out, err := decodeBatchResults(raw)
		if err != nil {
			return
		}
		var top struct {
			Results []json.RawMessage `json:"results"`
		}
		if json.Unmarshal(raw, &top) != nil {
			t.Fatalf("decoder accepted a body the reference decode rejects: %q", raw)
		}
		// A lenient struct decode must see the same results; if it saw others
		// (a repeated or variant-spelled key), the decoder read the wrong ones.
		if len(out) != len(top.Results) {
			t.Fatalf("outcomes = %d, reference results = %d: %q", len(out), len(top.Results), raw)
		}
		for i, o := range out {
			if !o.clean {
				continue
			}
			// Reference check: whatever spelling a lenient struct decode would
			// accept for vulns or next_page_token must say "nothing here".
			var fields map[string]json.RawMessage
			if json.Unmarshal(top.Results[i], &fields) != nil {
				t.Fatalf("result %d marked clean but is not an object: %s", i, top.Results[i])
			}
			for k, v := range fields {
				val := strings.TrimSpace(string(v))
				switch {
				case strings.EqualFold(k, "vulns"):
					var vulns []json.RawMessage
					if val == "null" || json.Unmarshal(v, &vulns) != nil || len(vulns) != 0 {
						t.Fatalf("result %d marked clean with %s=%s", i, k, val)
					}
				case strings.EqualFold(k, "next_page_token"):
					var token string
					if val != "null" && (json.Unmarshal(v, &token) != nil || strings.TrimSpace(token) != "") {
						t.Fatalf("result %d marked clean with %s=%s", i, k, val)
					}
				}
			}
		}
	})
}

// FuzzFoldKey checks the property checkUnambiguousKeys relies on: two keys get
// the same foldKey exactly when strings.EqualFold, the fold encoding/json uses
// for field names, reports them equal.
func FuzzFoldKey(f *testing.F) {
	for _, p := range [][2]string{
		{"vulns", "VULNS"}, {"vulns", "vulnſ"}, {"k", "K"}, {"id", "ID"},
		{"vulns", "vulnz"}, {"", ""}, {"ß", "SS"}, {"\xff", "\xfe"},
	} {
		f.Add(p[0], p[1])
	}
	f.Fuzz(func(t *testing.T, a, b string) {
		if got, want := foldKey(a) == foldKey(b), strings.EqualFold(a, b); got != want {
			t.Fatalf("foldKey(%q)==foldKey(%q) is %v, EqualFold is %v", a, b, got, want)
		}
	})
}

// FuzzCheckUnambiguousKeys feeds arbitrary bodies through the key check, which
// walks its own token stack: it must neither panic nor hang on malformed,
// truncated or deeply nested input.
func FuzzCheckUnambiguousKeys(f *testing.F) {
	for _, s := range osvFuzzSeeds {
		f.Add(s)
	}
	f.Add(`{"vulns":[{"id":"MAL-1","ID":""}]}`)
	f.Add(`{"a":{"b":[{"c":1},{"c":2}]},"A":0}`)
	f.Add(`{}}]]{`)
	f.Add(strings.Repeat(`{"a":[`, 300))
	f.Fuzz(func(t *testing.T, body string) {
		_ = checkUnambiguousKeys([]byte(body)) // only panics and hangs are failures here
	})
}

// FuzzCheckUnambiguousByIDKeys exercises the by-ID response parser on valid,
// ambiguous, malformed, and truncated OSV bodies. It must not panic or hang.
func FuzzCheckUnambiguousByIDKeys(f *testing.F) {
	f.Add(`{"id":"RUSTSEC-2022-0054","affected":[{"package":{"ecosystem":"crates.io","name":"wee_alloc"},"database_specific":{"informational":"unmaintained","cvss":null},"severity":[]}]}`)
	for _, s := range osvFuzzSeeds {
		f.Add(s)
	}
	for _, s := range []string{
		`{"id":"GHSA-x","withdrawn":"2026-10-22T19:21:04Z"}`,
		`{"id":"GHSA-x","id":"GHSA-y"}`,
		`{"id":"GHSA-x","ID":"GHSA-y"}`,
		`{"id":"GHSA-x","withdrawn":"2026-10-22T19:21:04Z","withdrawn":"2026-10-23T00:00:00Z"}`,
		`{"id":"GHSA-x","Withdrawn":"2026-10-22T19:21:04Z"}`,
		`{"id":"GHSA-x","withdrawn":"not-a-timestamp"}`,
		`{"id":"GHSA-x","withdrawn":"2026-10-22T19`,
		`{}}`,
		strings.Repeat(`{"a":[`, 300),
	} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, body string) {
		raw := []byte(body)
		if checkUnambiguousByIDKeys(raw) != nil {
			return
		}
		var v wireVuln
		if json.Unmarshal(raw, &v) != nil {
			return
		}
		if rec, ok := toRecord(&v); ok {
			got := projectByID(raw, rec, v.Severity)
			if got.NoSeverityEntries && (got.Withdrawn || got.CVSS4Known) {
				t.Fatalf("inconsistent evidence: %+v", got)
			}
		}
	})
}

// checkAdmissible restates every admission rule ClassifyUnmaintained applies,
// so a positive verdict can be checked against the input that produced it.
func checkAdmissible(rec *domain.AdvisoryRecord, name string, now time.Time) error {
	if !strings.HasPrefix(rec.ID, "RUSTSEC-") {
		return fmt.Errorf("non-RustSec advisory %q", rec.ID)
	}
	if rec.Withdrawn {
		return fmt.Errorf("advisory %q is withdrawn", rec.ID)
	}
	if rec.Published.IsZero() || now.Sub(rec.Published) < domain.UnmaintainedCooldown {
		return fmt.Errorf("advisory %q is inside the cooldown (published %v)", rec.ID, rec.Published)
	}
	matched := 0
	for _, af := range rec.Affected {
		if !strings.EqualFold(strings.TrimSpace(af.Name), strings.TrimSpace(name)) ||
			!strings.EqualFold(strings.TrimSpace(af.Ecosystem), "crates.io") {
			continue
		}
		matched++
		if af.Informational != domain.InformationalUnmaintained {
			return fmt.Errorf("advisory %q carries informational %q", rec.ID, af.Informational)
		}
		if len(af.Versions) > 0 {
			return fmt.Errorf("advisory %q carries an explicit versions list", rec.ID)
		}
		if len(af.Ranges) == 0 {
			return fmt.Errorf("advisory %q carries no ranges", rec.ID)
		}
		for _, r := range af.Ranges {
			if r.Type != "SEMVER" {
				return fmt.Errorf("advisory %q carries range type %q", rec.ID, r.Type)
			}
			introduced := 0
			for _, ev := range r.Events {
				if ev.Fixed != "" || ev.LastAffected != "" || ev.Limit != "" {
					return fmt.Errorf("advisory %q carries a bounded range %+v", rec.ID, ev)
				}
				if ev == (domain.AdvisoryRangeEvent{}) {
					return fmt.Errorf("advisory %q carries an event with no recognized field", rec.ID)
				}
				if ev.Introduced != "0" && ev.Introduced != "0.0.0-0" {
					return fmt.Errorf("advisory %q carries introduced %q", rec.ID, ev.Introduced)
				}
				introduced++
			}
			if introduced != 1 {
				return fmt.Errorf("advisory %q carries %d introduced events", rec.ID, introduced)
			}
		}
	}
	if matched == 0 {
		return fmt.Errorf("advisory %q names no affected entry for %q", rec.ID, name)
	}
	return nil
}
