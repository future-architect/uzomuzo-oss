// license-coverage measures how often uzomuzo fails to find a license for
// Maven / NuGet / PyPI packages, the measurement step of issue #327. It has
// three modes:
//
//   - sample: build a versioned PURL sample per ecosystem from public package
//     lists and write it as TSV (stratum, purl), one file per ecosystem.
//   - run: evaluate a sample file through the public uzomuzo.Evaluator and
//     append one JSON line per PURL. Already-recorded PURLs are skipped, so an
//     interrupted run resumes where it stopped.
//   - report: read result files and print per-ecosystem, per-stratum counts
//     (SPDX / non-standard / nothing / fetch error) plus a source breakdown.
//
// Usage:
//
//	go run ./scripts/license-coverage sample -out scripts/license-coverage/testdata
//	GITHUB_TOKEN=... go run ./scripts/license-coverage run -in <sample.tsv> -out <results.jsonl>
//	go run ./scripts/license-coverage report <results.jsonl>...
//
// Registry data and popularity lists drift, so results are dated where they
// are reported (scripts/license-coverage/README.md).
package main

import (
	"bytes"
	"context"
	"encoding/csv"
	"encoding/json"
	"encoding/xml"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/package-url/packageurl-go"

	domain "github.com/future-architect/uzomuzo-oss/internal/domain/analysis"
	"github.com/future-architect/uzomuzo-oss/pkg/uzomuzo"
)

const (
	popularSize = 200
	tailSize    = 100
	userAgent   = "uzomuzo-license-coverage"
)

// record is one evaluated PURL as written to the results JSONL.
type record struct {
	Ecosystem      string  `json:"ecosystem"`
	Stratum        string  `json:"stratum"`
	PURL           string  `json:"purl"`
	ProjectLicense license `json:"project_license"`
	VersionLicense license `json:"version_license"`
	Error          string  `json:"error,omitempty"`
	// TierFailure names a failed Maven POM or ClearlyDefined.io lookup. The
	// evaluator only logs these, so run records them apart from Error, which
	// may already hold an unrelated error such as "repository not found".
	TierFailure string `json:"tier_failure,omitempty"`
}

type license struct {
	Expression string `json:"expression"`
	Source     string `json:"source"`
	Raw        string `json:"raw"`
}

type sampleRow struct{ stratum, purl string }

func main() {
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, "usage: license-coverage sample -out <dir> | run -in <tsv> -out <jsonl> | report <jsonl>...")
		os.Exit(2)
	}
	ctx := context.Background()
	var err error
	switch os.Args[1] {
	case "sample":
		fs := flag.NewFlagSet("sample", flag.ExitOnError)
		out := fs.String("out", "", "output directory")
		eco := fs.String("eco", "maven,nuget,pypi", "comma-separated ecosystems to sample")
		_ = fs.Parse(os.Args[2:]) // ExitOnError: Parse exits on failure
		if *out == "" {
			fmt.Fprintln(os.Stderr, "sample: -out is required")
			os.Exit(2)
		}
		err = runSample(ctx, *out, strings.Split(*eco, ","))
	case "run":
		fs := flag.NewFlagSet("run", flag.ExitOnError)
		in := fs.String("in", "", "sample TSV")
		out := fs.String("out", "", "results JSONL (appended)")
		chunk := fs.Int("chunk", 25, "PURLs per batch call")
		_ = fs.Parse(os.Args[2:]) // ExitOnError: Parse exits on failure
		if *in == "" || *out == "" {
			fmt.Fprintln(os.Stderr, "run: -in and -out are required")
			os.Exit(2)
		}
		err = runEvaluate(ctx, *in, *out, *chunk)
	case "report":
		err = runReport(os.Args[2:], os.Stdout)
	default:
		fmt.Fprintln(os.Stderr, "unknown mode", os.Args[1])
		os.Exit(2)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}

// ---- sample ----

func runSample(ctx context.Context, dir string, ecos []string) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("create %s: %w", dir, err)
	}
	builders := []struct {
		eco string
		fn  func(context.Context) ([]sampleRow, string, error)
	}{
		{"maven", sampleMaven},
		{"nuget", sampleNuGet},
		{"pypi", samplePyPI},
	}
	want := map[string]bool{}
	for _, e := range ecos {
		want[strings.TrimSpace(strings.ToLower(e))] = true
	}
	for _, b := range builders {
		if !want[b.eco] {
			continue
		}
		rows, provenance, err := b.fn(ctx)
		if err != nil {
			return fmt.Errorf("sample %s: %w", b.eco, err)
		}
		if err := writeSample(filepath.Join(dir, b.eco+".tsv"), rows, provenance); err != nil {
			return err
		}
		fmt.Fprintf(os.Stderr, "%s: %d PURLs\n", b.eco, len(rows))
	}
	return nil
}

func writeSample(path string, rows []sampleRow, provenance string) error {
	var sb strings.Builder
	fmt.Fprintf(&sb, "# generated %s by scripts/license-coverage sample\n", time.Now().UTC().Format(time.DateOnly))
	for line := range strings.SplitSeq(provenance, "\n") {
		fmt.Fprintf(&sb, "# %s\n", line)
	}
	cw := csv.NewWriter(&sb)
	cw.Comma = '\t'
	for _, r := range rows {
		if err := cw.Write([]string{r.stratum, r.purl}); err != nil {
			return fmt.Errorf("encode sample row: %w", err)
		}
	}
	cw.Flush()
	if err := cw.Error(); err != nil {
		return fmt.Errorf("encode sample: %w", err)
	}
	if err := os.WriteFile(path, []byte(sb.String()), 0o644); err != nil {
		return fmt.Errorf("write %s: %w", path, err)
	}
	return nil
}

// sampleMaven: "popular" = one artifact per groupId from the latest Spring
// Boot dependency BOM (Maven Central has no public popularity ranking);
// "tail" = the first jar found at evenly spaced offsets of Maven Central's
// full artifact search, which spans the whole repository including legacy.
func sampleMaven(ctx context.Context) ([]sampleRow, string, error) {
	var meta struct {
		Release string `xml:"versioning>release"`
	}
	base := "https://repo1.maven.org/maven2/org/springframework/boot/spring-boot-dependencies/"
	if err := getXML(ctx, base+"maven-metadata.xml", &meta); err != nil {
		return nil, "", err
	}
	body, err := get(ctx, base+meta.Release+"/spring-boot-dependencies-"+meta.Release+".pom")
	if err != nil {
		return nil, "", err
	}
	var pom struct {
		Properties struct {
			Entries []struct {
				XMLName xml.Name
				Value   string `xml:",chardata"`
			} `xml:",any"`
		} `xml:"properties"`
		Deps []struct {
			Group    string `xml:"groupId"`
			Artifact string `xml:"artifactId"`
			Version  string `xml:"version"`
			Type     string `xml:"type"`
			Scope    string `xml:"scope"`
		} `xml:"dependencyManagement>dependencies>dependency"`
	}
	if err := xml.Unmarshal(body, &pom); err != nil {
		return nil, "", fmt.Errorf("parse BOM: %w", err)
	}
	props := map[string]string{}
	for _, e := range pom.Properties.Entries {
		props[e.XMLName.Local] = strings.TrimSpace(e.Value)
	}
	propRe := regexp.MustCompile(`\$\{([^}]+)\}`)
	resolve := func(v string) string {
		return propRe.ReplaceAllStringFunc(v, func(m string) string {
			if r, ok := props[m[2:len(m)-1]]; ok {
				return r
			}
			return m
		})
	}
	var rows []sampleRow
	seenGroup := map[string]bool{}
	for _, d := range pom.Deps {
		// Imported BOMs (type=pom, scope=import) are not libraries.
		if d.Type == "pom" || d.Scope == "import" || seenGroup[d.Group] {
			continue
		}
		v := resolve(d.Version)
		if v == "" || strings.Contains(v, "${") {
			continue
		}
		seenGroup[d.Group] = true
		rows = append(rows, sampleRow{"popular", fmt.Sprintf("pkg:maven/%s/%s@%s", d.Group, d.Artifact, v)})
		if len(rows) == popularSize {
			break
		}
	}

	type centralDoc struct {
		G, A, LatestVersion, P string
	}
	var probe struct {
		Response struct {
			NumFound int `json:"numFound"`
		} `json:"response"`
	}
	searchURL := "https://search.maven.org/solrsearch/select?q=*:*&wt=json"
	if err := getJSON(ctx, searchURL+"&rows=0", &probe); err != nil {
		return nil, "", err
	}
	step := probe.Response.NumFound / tailSize
	var skipped []int
	for i := range tailSize {
		var page struct {
			Response struct {
				Docs []centralDoc `json:"docs"`
			} `json:"response"`
		}
		u := fmt.Sprintf("%s&rows=20&start=%d", searchURL, i*step)
		// Deep offsets of search.maven.org sometimes time out repeatedly; skip
		// such an offset and record it rather than lose the whole sample.
		if err := getJSON(ctx, u, &page); err != nil {
			fmt.Fprintf(os.Stderr, "maven tail: skipping offset %d: %v\n", i*step, err)
			skipped = append(skipped, i*step)
			continue
		}
		for _, d := range page.Response.Docs {
			if d.P == "jar" && d.LatestVersion != "" && !seenGroup[d.G] {
				seenGroup[d.G] = true
				rows = append(rows, sampleRow{"tail", fmt.Sprintf("pkg:maven/%s/%s@%s", d.G, d.A, d.LatestVersion)})
				break
			}
		}
	}
	prov := fmt.Sprintf("popular: one artifact per groupId, BOM order, from org.springframework.boot:spring-boot-dependencies:%s\n"+
		"tail: first jar (new groupId) at offsets k*%d of search.maven.org q=*:* (numFound=%d); offsets skipped after timeouts: %v", meta.Release, step, probe.Response.NumFound, skipped)
	return rows, prov, nil
}

// sampleNuGet: NuGet's official search API, empty query, sorted here by
// totalDownloads. The API stops at skip=3000, so "tail" is ranks 2001-3000
// (still widely used packages, not the long tail).
func sampleNuGet(ctx context.Context) ([]sampleRow, string, error) {
	type pkg struct {
		ID             string `json:"id"`
		Version        string `json:"version"`
		TotalDownloads int64  `json:"totalDownloads"`
	}
	var all []pkg
	for skip := 0; skip < 3000; skip += 1000 {
		var page struct {
			Data []pkg `json:"data"`
		}
		u := fmt.Sprintf("https://azuresearch-usnc.nuget.org/query?q=&take=1000&skip=%d&prerelease=false&semVerLevel=2.0.0", skip)
		if err := getJSON(ctx, u, &page); err != nil {
			return nil, "", err
		}
		all = append(all, page.Data...)
	}
	sort.SliceStable(all, func(i, j int) bool { return all[i].TotalDownloads > all[j].TotalDownloads })
	var rows []sampleRow
	for i := 0; i < popularSize && i < len(all); i++ {
		rows = append(rows, sampleRow{"popular", "pkg:nuget/" + all[i].ID + "@" + all[i].Version})
	}
	for i := 2000; i < len(all) && i < 3000; i += 1000 / tailSize {
		rows = append(rows, sampleRow{"tail", "pkg:nuget/" + all[i].ID + "@" + all[i].Version})
	}
	prov := fmt.Sprintf("source: azuresearch-usnc.nuget.org/query (q empty, prerelease=false), first %d hits sorted by totalDownloads\n"+
		"popular: ranks 1-%d; tail: every 10th of ranks 2001-3000 (API caps skip at 3000)", len(all), popularSize)
	return rows, prov, nil
}

// samplePyPI: hugovk/top-pypi-packages (30-day downloads, 15,000 rows);
// "tail" = every 100th of ranks 5001-15000. Versions are the latest release
// from the PyPI JSON API.
func samplePyPI(ctx context.Context) ([]sampleRow, string, error) {
	var top struct {
		LastUpdate string `json:"last_update"`
		Rows       []struct {
			Project string `json:"project"`
		} `json:"rows"`
	}
	if err := getJSON(ctx, "https://hugovk.github.io/top-pypi-packages/top-pypi-packages.min.json", &top); err != nil {
		return nil, "", err
	}
	type pick struct{ stratum, name string }
	var picks []pick
	for i := 0; i < popularSize && i < len(top.Rows); i++ {
		picks = append(picks, pick{"popular", top.Rows[i].Project})
	}
	for i := 5000; i < len(top.Rows) && i < 15000; i += 10000 / tailSize {
		picks = append(picks, pick{"tail", top.Rows[i].Project})
	}
	versions := make([]string, len(picks))
	var wg sync.WaitGroup
	sem := make(chan struct{}, 8)
	for i, p := range picks {
		sem <- struct{}{}
		wg.Add(1)
		go func(i int, name string) {
			defer wg.Done()
			defer func() { <-sem }()
			var info struct {
				Info struct {
					Version string `json:"version"`
				} `json:"info"`
			}
			if err := getJSON(ctx, "https://pypi.org/pypi/"+url.PathEscape(name)+"/json", &info); err != nil {
				fmt.Fprintln(os.Stderr, "pypi version lookup failed, dropping:", name, err)
				return
			}
			versions[i] = info.Info.Version
		}(i, p.name)
	}
	wg.Wait()
	var rows []sampleRow
	for i, p := range picks {
		if versions[i] == "" {
			continue
		}
		rows = append(rows, sampleRow{p.stratum, "pkg:pypi/" + strings.ToLower(p.name) + "@" + versions[i]})
	}
	prov := fmt.Sprintf("source: hugovk top-pypi-packages (last_update %s, %d rows, 30-day downloads)\n"+
		"popular: ranks 1-%d; tail: every 100th of ranks 5001-15000; version = latest from pypi.org JSON API", top.LastUpdate, len(top.Rows), popularSize)
	return rows, prov, nil
}

// ---- run ----

func runEvaluate(ctx context.Context, in, out string, chunk int) error {
	if chunk <= 0 {
		return fmt.Errorf("-chunk must be positive, got %d", chunk)
	}
	rows, err := readSample(in)
	if err != nil {
		return err
	}
	recs, unfinished, err := readRecords(out)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if unfinished > 0 {
		// An interrupted write leaves a partial line; appending after it would
		// glue the next record onto it and make the file unreadable.
		if err := dropUnfinishedLine(out, unfinished); err != nil {
			return err
		}
	}
	if err := endLastLine(out); err != nil {
		return err
	}
	if err := checkSameSample(rows, recs); err != nil {
		return fmt.Errorf("%s: %w; write results for a new sample to a new -out file", out, err)
	}
	done := donePURLs(recs)
	var todo []sampleRow
	for _, r := range rows {
		if !done[r.purl] {
			todo = append(todo, r)
		}
	}
	fmt.Fprintf(os.Stderr, "%s: %d in sample, %d already recorded, %d to run\n", in, len(rows), len(done), len(todo))
	if os.Getenv("GITHUB_TOKEN") == "" {
		return errors.New("GITHUB_TOKEN is not set; the GitHub license tier would silently drop out")
	}
	f, err := os.OpenFile(out, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return fmt.Errorf("open %s: %w", out, err)
	}
	defer f.Close()
	sink := installCapture(os.Stderr)
	ev := uzomuzo.NewEvaluator("")
	enc := json.NewEncoder(f)
	failedBatches := 0
	for start := 0; start < len(todo); start += chunk {
		end := min(start+chunk, len(todo))
		batch := todo[start:end]
		purls := make([]string, len(batch))
		for i, r := range batch {
			purls[i] = r.purl
		}
		results, batchErr := ev.EvaluatePURLs(ctx, purls)
		if batchErr != nil {
			failedBatches++
			fmt.Fprintf(os.Stderr, "batch %d-%d failed, will retry on rerun: %v\n", start, end, batchErr)
		}
		for _, r := range batch {
			rec := record{Ecosystem: ecosystemOf(r.purl), Stratum: r.stratum, PURL: r.purl}
			a := results[r.purl]
			switch {
			case batchErr != nil:
				rec.Error = "batch failed: " + batchErr.Error()
			case a == nil:
				rec.Error = "no analysis returned"
			default:
				rec.ProjectLicense = license(a.ProjectLicense)
				rec.VersionLicense = license(a.RequestedVersionLicense)
				if a.Error != nil {
					rec.Error = a.Error.Error()
				}
			}
			rec.TierFailure = sink.take(r.purl)
			if err := enc.Encode(rec); err != nil {
				return fmt.Errorf("write record: %w", err)
			}
		}
		fmt.Fprintf(os.Stderr, "%d/%d\n", end, len(todo))
	}
	if failedBatches > 0 {
		return fmt.Errorf("%d batch(es) failed; rerun the same command to retry them", failedBatches)
	}
	return nil
}

// tierFailureEvents are the log events the evaluator emits, without setting
// Analysis.Error, when the Maven POM or ClearlyDefined.io license tier fails
// to fetch. Capturing them lets run mark the record for a retry instead of
// counting a failed lookup as a miss.
var tierFailureEvents = map[string]bool{
	"license_manifest_fetch_failed":       true,
	"license_manifest_rate_limited":       true,
	"license_clearlydefined_fetch_failed": true,
	"license_clearlydefined_rate_limited": true,
}

// tierFailureSink records tier failures by coordinate key (see coordKey).
type tierFailureSink struct {
	mu   sync.Mutex
	hits map[string]string
}

func (s *tierFailureSink) add(key, event string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.hits == nil {
		s.hits = map[string]string{}
	}
	s.hits[key] = event
}

// take returns and forgets the failure event recorded for purl, if any.
func (s *tierFailureSink) take(purl string) string {
	p, err := packageurl.FromString(purl)
	if err != nil {
		return ""
	}
	key := coordKey(p.Type, p.Namespace, p.Name, p.Version)
	s.mu.Lock()
	defer s.mu.Unlock()
	event := s.hits[key]
	delete(s.hits, key)
	return event
}

func coordKey(ecosystem, namespace, name, version string) string {
	return strings.ToLower(ecosystem + "/" + namespace + "/" + name + "@" + version)
}

// installCapture makes a captureHandler the default slog handler, writing
// records to w, and returns the sink it fills.
//
// The handler must not wrap the handler slog.Default() returns before the
// first SetDefault: that handler writes through the log package, which
// SetDefault routes back into the new handler, so the first record locks the
// log package's mutex twice and the process hangs.
func installCapture(w io.Writer) *tierFailureSink {
	sink := &tierFailureSink{}
	slog.SetDefault(slog.New(captureHandler{sink: sink, next: slog.NewTextHandler(w, nil)}))
	return sink
}

// captureHandler passes every log record on and copies tier failures into sink.
type captureHandler struct {
	sink *tierFailureSink
	next slog.Handler
}

func (h captureHandler) Enabled(ctx context.Context, l slog.Level) bool {
	return l >= slog.LevelWarn || h.next.Enabled(ctx, l)
}

func (h captureHandler) Handle(ctx context.Context, r slog.Record) error {
	if tierFailureEvents[r.Message] {
		attrs := map[string]string{}
		r.Attrs(func(a slog.Attr) bool {
			attrs[a.Key] = a.Value.String()
			return true
		})
		h.sink.add(coordKey(attrs["ecosystem"], attrs["namespace"], attrs["name"], attrs["version"]), r.Message)
	}
	if !h.next.Enabled(ctx, r.Level) {
		return nil
	}
	if err := h.next.Handle(ctx, r); err != nil {
		return fmt.Errorf("log: %w", err)
	}
	return nil
}

func (h captureHandler) WithAttrs(as []slog.Attr) slog.Handler {
	return captureHandler{sink: h.sink, next: h.next.WithAttrs(as)}
}

func (h captureHandler) WithGroup(name string) slog.Handler {
	return captureHandler{sink: h.sink, next: h.next.WithGroup(name)}
}

// checkSameSample rejects a results file that holds PURLs, or strata, the
// sample does not have: appending a new sample's results to an old file would
// mix two populations in one report.
func checkSameSample(rows []sampleRow, recs []record) error {
	stratum := make(map[string]string, len(rows))
	for _, r := range rows {
		stratum[r.purl] = r.stratum
	}
	for _, r := range recs {
		s, ok := stratum[r.PURL]
		if !ok {
			return fmt.Errorf("holds %s, which is not in the sample", r.PURL)
		}
		if s != r.Stratum {
			return fmt.Errorf("holds %s as %q, the sample has %q", r.PURL, r.Stratum, s)
		}
	}
	return nil
}

func readSample(path string) ([]sampleRow, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("open %s: %w", path, err)
	}
	defer f.Close()
	cr := csv.NewReader(f)
	cr.Comma = '\t'
	cr.Comment = '#'
	cr.FieldsPerRecord = 2
	recs, err := cr.ReadAll()
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", path, err)
	}
	rows := make([]sampleRow, 0, len(recs))
	for _, r := range recs {
		rows = append(rows, sampleRow{stratum: r[0], purl: r[1]})
	}
	return rows, nil
}

// donePURLs returns PURLs whose latest record carries no error, so a rerun
// retries every record with an error, including ones report still counts
// because license data came back (see outcome): the error may have been
// transient and cut a tier short.
func donePURLs(recs []record) map[string]bool {
	latest := map[string]bool{}
	for _, r := range recs {
		latest[r.PURL] = r.Error == "" && r.TierFailure == ""
	}
	done := map[string]bool{}
	for k, ok := range latest {
		if ok {
			done[k] = true
		}
	}
	return done
}

func ecosystemOf(purl string) string {
	rest := strings.TrimPrefix(purl, "pkg:")
	eco, _, _ := strings.Cut(rest, "/")
	return eco
}

// ---- report ----

// outcome classifies one record: "spdx" when either the version-level or the
// project-level license has a usable SPDX expression (not NOASSERTION),
// "nonstandard" when only an unmapped upstream value exists, "none" when both
// are empty, and "error" (excluded) when the record has no SPDX expression and
// an error a retry may clear. A failed tier may have been the one that would
// have found SPDX, so counting such a record as a miss would let a transient
// outage raise the miss rate. An SPDX hit is counted whatever the error.
func outcome(r record) string {
	switch {
	case usable(r.VersionLicense) || usable(r.ProjectLicense):
		return "spdx"
	case retryable(r):
		return "error"
	case r.VersionLicense != (license{}) || r.ProjectLicense != (license{}):
		return "nonstandard"
	default:
		return "none"
	}
}

// retryable reports whether a retry may change the record: a license lookup
// failed, or the evaluator returned an error other than "repository not
// found". A failed lookup wins even next to "repository not found", so that
// error is only trusted when it is the record's sole failure.
func retryable(r record) bool {
	return r.TierFailure != "" || (r.Error != "" && !permanentError(r.Error))
}

// permanentError reports errors a retry cannot change: the GitHub repository
// named by the package does not exist, and the other tiers still ran.
func permanentError(e string) bool {
	return strings.Contains(e, "repository not found")
}

// effectiveSource names the tier that produced the counted license, using
// the same precedence as outcome: an SPDX hit wins, version before project.
func effectiveSource(r record) string {
	for _, l := range []license{r.VersionLicense, r.ProjectLicense} {
		if usable(l) {
			return l.Source
		}
	}
	for _, l := range []license{r.VersionLicense, r.ProjectLicense} {
		if l.Source != "" {
			return l.Source
		}
	}
	return "(none)"
}

func usable(l license) bool { return domain.ResolvedLicense(l).IsUsableSPDX() }

func runReport(paths []string, w io.Writer) error {
	var b strings.Builder
	if len(paths) == 0 {
		return errors.New("report: give at least one results file")
	}
	latest := map[string]record{}
	var order []string
	for _, p := range paths {
		recs, unfinished, err := readRecords(p)
		if err != nil {
			return err
		}
		if unfinished > 0 {
			fmt.Fprintf(os.Stderr, "%s: ignored an unfinished last line (%d bytes); rerun run to complete it\n", p, unfinished)
		}
		for _, r := range recs {
			if _, ok := latest[r.PURL]; !ok {
				order = append(order, r.PURL)
			}
			latest[r.PURL] = r
		}
	}
	type key struct{ eco, stratum string }
	counts := map[key]map[string]int{}
	sources := map[string]map[string]int{}
	for _, p := range order {
		r := latest[p]
		k := key{r.Ecosystem, r.Stratum}
		if counts[k] == nil {
			counts[k] = map[string]int{}
		}
		o := outcome(r)
		counts[k][o]++
		if o != "error" {
			if sources[r.Ecosystem] == nil {
				sources[r.Ecosystem] = map[string]int{}
			}
			sources[r.Ecosystem][effectiveSource(r)]++
		}
	}
	keys := make([]key, 0, len(counts))
	for k := range counts {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		if keys[i].eco != keys[j].eco {
			return keys[i].eco < keys[j].eco
		}
		return keys[i].stratum < keys[j].stratum
	})
	fmt.Fprintln(&b, "| ecosystem | stratum | evaluated | SPDX | non-standard only | nothing | not found (SPDX missing) | fetch errors (excluded) |")
	fmt.Fprintln(&b, "|---|---|---:|---:|---:|---:|---:|---:|")
	for _, k := range keys {
		c := counts[k]
		n := c["spdx"] + c["nonstandard"] + c["none"]
		fmt.Fprintf(&b, "| %s | %s | %d | %s | %s | %s | %s | %d |\n", k.eco, k.stratum, n,
			frac(c["spdx"], n), frac(c["nonstandard"], n), frac(c["none"], n), frac(c["nonstandard"]+c["none"], n), c["error"])
	}
	ecos := make([]string, 0, len(sources))
	for e := range sources {
		ecos = append(ecos, e)
	}
	sort.Strings(ecos)
	for _, e := range ecos {
		fmt.Fprintf(&b, "\n%s sources (both strata):\n\n| source | count |\n|---|---:|\n", e)
		type sc struct {
			s string
			n int
		}
		var list []sc
		for s, n := range sources[e] {
			list = append(list, sc{s, n})
		}
		sort.Slice(list, func(i, j int) bool {
			if list[i].n != list[j].n {
				return list[i].n > list[j].n
			}
			return list[i].s < list[j].s
		})
		for _, x := range list {
			fmt.Fprintf(&b, "| %s | %d |\n", x.s, x.n)
		}
	}
	if _, err := io.WriteString(w, b.String()); err != nil {
		return fmt.Errorf("write report: %w", err)
	}
	return nil
}

func frac(n, d int) string {
	if d == 0 {
		return "0/0"
	}
	return fmt.Sprintf("%d/%d (%.0f%%)", n, d, 100*float64(n)/float64(d))
}

// readRecords reads a results file. A last line without a trailing newline
// that is not a complete record is an interrupted write: it is not returned,
// and unfinished is its length in bytes. A complete record whose newline is
// missing is kept. A malformed line that ends in a newline is an error.
func readRecords(path string) (recs []record, unfinished int, err error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, 0, fmt.Errorf("read %s: %w", path, err)
	}
	for n := 1; len(data) > 0; n++ {
		line, rest, complete := bytes.Cut(data, []byte("\n"))
		if !complete {
			if len(bytes.TrimSpace(line)) == 0 {
				return recs, 0, nil
			}
			var r record
			if err := json.Unmarshal(line, &r); err != nil {
				return recs, len(line), nil
			}
			return append(recs, r), 0, nil
		}
		data = rest
		if len(bytes.TrimSpace(line)) == 0 {
			continue
		}
		var r record
		if err := json.Unmarshal(line, &r); err != nil {
			return nil, 0, fmt.Errorf("%s line %d: %w", path, n, err)
		}
		recs = append(recs, r)
	}
	return recs, 0, nil
}

// endLastLine adds the newline a complete last record lacks, so the next
// record run appends starts on its own line.
func endLastLine(path string) error {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("read %s: %w", path, err)
	}
	if len(data) == 0 || data[len(data)-1] == '\n' {
		return nil
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		return fmt.Errorf("open %s: %w", path, err)
	}
	if _, err := f.WriteString("\n"); err != nil {
		_ = f.Close() // the write error is the one to report
		return fmt.Errorf("end last line of %s: %w", path, err)
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf("close %s: %w", path, err)
	}
	return nil
}

// dropUnfinishedLine cuts the last n bytes, the unfinished line readRecords
// found, off the results file.
func dropUnfinishedLine(path string, n int) error {
	info, err := os.Stat(path)
	if err != nil {
		return fmt.Errorf("stat %s: %w", path, err)
	}
	if err := os.Truncate(path, info.Size()-int64(n)); err != nil {
		return fmt.Errorf("drop unfinished line of %s: %w", path, err)
	}
	fmt.Fprintf(os.Stderr, "%s: dropped an unfinished last line (%d bytes); its PURL runs again\n", path, n)
	return nil
}

// ---- http helpers ----

var httpClient = &http.Client{Timeout: 150 * time.Second}

func get(ctx context.Context, u string) ([]byte, error) {
	var lastErr error
	for attempt := range 3 {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
		if err != nil {
			return nil, fmt.Errorf("build request %s: %w", u, err)
		}
		req.Header.Set("User-Agent", userAgent)
		resp, err := httpClient.Do(req)
		if err != nil {
			lastErr = err
			time.Sleep(time.Duration(attempt+1) * 2 * time.Second)
			continue
		}
		body, err := io.ReadAll(io.LimitReader(resp.Body, 64<<20))
		_ = resp.Body.Close() // body fully read; close error carries no information
		if err != nil {
			lastErr = err
			continue
		}
		if resp.StatusCode != http.StatusOK {
			lastErr = fmt.Errorf("GET %s: HTTP %d", u, resp.StatusCode)
			if resp.StatusCode == http.StatusNotFound {
				return nil, lastErr
			}
			time.Sleep(time.Duration(attempt+1) * 2 * time.Second)
			continue
		}
		return body, nil
	}
	return nil, fmt.Errorf("GET %s: %w", u, lastErr)
}

func getJSON(ctx context.Context, u string, v any) error {
	body, err := get(ctx, u)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(body, v); err != nil {
		return fmt.Errorf("decode %s: %w", u, err)
	}
	return nil
}

func getXML(ctx context.Context, u string, v any) error {
	body, err := get(ctx, u)
	if err != nil {
		return err
	}
	if err := xml.Unmarshal(body, v); err != nil {
		return fmt.Errorf("decode %s: %w", u, err)
	}
	return nil
}
