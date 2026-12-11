package main

import (
	"bytes"
	"context"
	"log"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestOutcomeAndSource(t *testing.T) {
	spdx := license{Expression: "MIT", Source: "depsdev-version-spdx", Raw: "MIT"}
	projSPDX := license{Expression: "Apache-2.0", Source: "maven-pom-spdx", Raw: "Apache 2"}
	raw := license{Source: "depsdev-version-raw", Raw: "non-standard"}
	projRaw := license{Source: "maven-pom-nonstandard", Raw: "Public Domain"}

	tests := []struct {
		name       string
		rec        record
		wantOut    string
		wantSource string
	}{
		{"error without license is a fetch failure", record{Error: "boom"}, "error", "(none)"},
		{"error with license still counts", record{Error: "repository not found", VersionLicense: spdx}, "spdx", "depsdev-version-spdx"},
		{"tier failure with SPDX counts", record{TierFailure: "license_manifest_fetch_failed", ProjectLicense: projSPDX}, "spdx", "maven-pom-spdx"},
		{"tier failure with only non-standard is excluded", record{TierFailure: "license_clearlydefined_fetch_failed", VersionLicense: raw}, "error", "depsdev-version-raw"},
		{"tier failure next to repository not found, non-standard, is excluded", record{Error: "GitHub API request failed: repository not found", TierFailure: "license_clearlydefined_fetch_failed", VersionLicense: raw}, "error", "depsdev-version-raw"},
		{"tier failure next to repository not found, nothing, is excluded", record{Error: "GitHub API request failed: repository not found", TierFailure: "license_clearlydefined_rate_limited"}, "error", "(none)"},
		{"older file: tier failure kept in error, non-standard, is excluded", record{Error: "license tier failed: license_clearlydefined_fetch_failed", VersionLicense: raw}, "error", "depsdev-version-raw"},
		{"other error with only non-standard is excluded", record{Error: "GitHub API request failed: rate limited", VersionLicense: raw}, "error", "depsdev-version-raw"},
		{"repository not found with only non-standard counts", record{Error: "GitHub API request failed: repository not found", VersionLicense: raw}, "nonstandard", "depsdev-version-raw"},
		{"repository not found with nothing counts", record{Error: "GitHub API request failed: repository not found"}, "none", "(none)"},
		{"version SPDX", record{VersionLicense: spdx}, "spdx", "depsdev-version-spdx"},
		{"project SPDX under raw version", record{VersionLicense: raw, ProjectLicense: projSPDX}, "spdx", "maven-pom-spdx"},
		{"only non-standard", record{VersionLicense: raw, ProjectLicense: projRaw}, "nonstandard", "depsdev-version-raw"},
		{"project non-standard only", record{ProjectLicense: projRaw}, "nonstandard", "maven-pom-nonstandard"},
		{"NOASSERTION is not SPDX", record{VersionLicense: license{Expression: "NOASSERTION", Source: "depsdev-version-spdx"}}, "nonstandard", "depsdev-version-spdx"},
		{"nothing", record{}, "none", "(none)"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := outcome(tt.rec); got != tt.wantOut {
				t.Errorf("outcome = %q, want %q", got, tt.wantOut)
			}
			if got := effectiveSource(tt.rec); got != tt.wantSource {
				t.Errorf("effectiveSource = %q, want %q", got, tt.wantSource)
			}
		})
	}
}

func TestDonePURLsRetriesErrors(t *testing.T) {
	recs := []record{
		{PURL: "pkg:pypi/a@1", Error: "timeout"},
		{PURL: "pkg:pypi/b@1"},
		{PURL: "pkg:pypi/c@1", Error: "timeout"},
		{PURL: "pkg:pypi/c@1"},
		{PURL: "pkg:pypi/d@1", Error: "repository not found", VersionLicense: license{Expression: "MIT", Source: "depsdev-version-spdx"}},
		{PURL: "pkg:pypi/e@1", TierFailure: "license_clearlydefined_fetch_failed", VersionLicense: license{Expression: "MIT", Source: "depsdev-version-spdx"}},
	}
	done := donePURLs(recs)
	want := map[string]bool{"pkg:pypi/b@1": true, "pkg:pypi/c@1": true}
	if len(done) != len(want) {
		t.Fatalf("done = %v, want %v", done, want)
	}
	for p := range want {
		if !done[p] {
			t.Errorf("done[%s] = false, want true", p)
		}
	}
}

func TestCheckSameSample(t *testing.T) {
	rows := []sampleRow{{"popular", "pkg:pypi/a@1"}, {"tail", "pkg:pypi/b@1"}}
	tests := []struct {
		name    string
		recs    []record
		wantErr bool
	}{
		{"empty results", nil, false},
		{"subset of sample", []record{{PURL: "pkg:pypi/a@1", Stratum: "popular"}}, false},
		{"PURL from another sample", []record{{PURL: "pkg:pypi/a@2", Stratum: "popular"}}, true},
		{"stratum changed", []record{{PURL: "pkg:pypi/b@1", Stratum: "popular"}}, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if err := checkSameSample(rows, tt.recs); (err != nil) != tt.wantErr {
				t.Errorf("err = %v, wantErr %v", err, tt.wantErr)
			}
		})
	}
}

func TestRunEvaluateRejectsNonPositiveChunk(t *testing.T) {
	for _, chunk := range []int{0, -1} {
		err := runEvaluate(context.Background(), "unused.tsv", "unused.jsonl", chunk)
		if err == nil || !strings.Contains(err.Error(), "-chunk must be positive") {
			t.Errorf("chunk=%d: err = %v, want -chunk error", chunk, err)
		}
	}
}

func TestSampleRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "s.tsv")
	rows := []sampleRow{{"popular", "pkg:maven/g/a@1"}, {"tail", "pkg:pypi/b@2"}}
	if err := writeSample(path, rows, "source: test\nsecond line"); err != nil {
		t.Fatalf("writeSample: %v", err)
	}
	got, err := readSample(path)
	if err != nil {
		t.Fatalf("readSample: %v", err)
	}
	if len(got) != len(rows) {
		t.Fatalf("got %v, want %v", got, rows)
	}
	for i := range rows {
		if got[i] != rows[i] {
			t.Errorf("row %d = %v, want %v", i, got[i], rows[i])
		}
	}
}

func TestReadSampleRejectsExtraColumn(t *testing.T) {
	path := filepath.Join(t.TempDir(), "s.tsv")
	if err := os.WriteFile(path, []byte("popular\tpkg:pypi/a@1\textra\n"), 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}
	if _, err := readSample(path); err == nil {
		t.Error("readSample accepted a 3-column row")
	}
}

// TestInstallCaptureDoesNotHang installs the capture as the process default,
// as run does, and logs through slog and the log package. Wrapping the
// pre-SetDefault handler deadlocked on the first record.
func TestInstallCaptureDoesNotHang(t *testing.T) {
	prev := slog.Default()
	t.Cleanup(func() { slog.SetDefault(prev) })
	var buf bytes.Buffer
	sink := installCapture(&buf)

	done := make(chan struct{})
	go func() {
		defer close(done)
		slog.Warn("license_manifest_fetch_failed", "ecosystem", "maven", "namespace", "org.example", "name", "lib", "version", "1.0")
		log.Print("plain log line")
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("logging through the installed capture did not return")
	}
	if got := sink.take("pkg:maven/org.example/lib@1.0"); got != "license_manifest_fetch_failed" {
		t.Errorf("take = %q, want license_manifest_fetch_failed", got)
	}
	for _, want := range []string{"license_manifest_fetch_failed", "plain log line"} {
		if !strings.Contains(buf.String(), want) {
			t.Errorf("log output lacks %q: %s", want, buf.String())
		}
	}
}

func TestReadRecordsUnfinishedLastLine(t *testing.T) {
	good := `{"ecosystem":"maven","stratum":"popular","purl":"pkg:maven/a/b@1"}` + "\n"
	partial := `{"ecosystem":"maven","stratum":"popular","purl":"pkg:mav`
	tests := []struct {
		name           string
		content        string
		wantRecs       int
		wantUnfinished int
		wantErr        bool
	}{
		{"complete file", good + good, 2, 0, false},
		{"partial last line", good + partial, 1, len(partial), false},
		{"complete last record without newline", good + strings.TrimSuffix(good, "\n"), 2, 0, false},
		{"only a partial line", partial, 0, len(partial), false},
		{"trailing spaces without newline", good + "  ", 1, 0, false},
		{"malformed line with newline", good + partial + "\n" + good, 0, 0, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "r.jsonl")
			if err := os.WriteFile(path, []byte(tt.content), 0o644); err != nil {
				t.Fatal(err)
			}
			recs, unfinished, err := readRecords(path)
			if (err != nil) != tt.wantErr {
				t.Fatalf("err = %v, wantErr %v", err, tt.wantErr)
			}
			if len(recs) != tt.wantRecs || unfinished != tt.wantUnfinished {
				t.Errorf("got %d records, %d unfinished bytes; want %d, %d", len(recs), unfinished, tt.wantRecs, tt.wantUnfinished)
			}
		})
	}
}

// TestDropUnfinishedLineLetsRunAppend checks the resume path run takes: after
// the partial line is cut, an appended record reads back cleanly.
func TestDropUnfinishedLineLetsRunAppend(t *testing.T) {
	good := `{"ecosystem":"maven","stratum":"popular","purl":"pkg:maven/a/b@1"}` + "\n"
	path := filepath.Join(t.TempDir(), "r.jsonl")
	if err := os.WriteFile(path, []byte(good+`{"ecosystem":"mav`), 0o644); err != nil {
		t.Fatal(err)
	}
	_, unfinished, err := readRecords(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := dropUnfinishedLine(path, unfinished); err != nil {
		t.Fatal(err)
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString(`{"ecosystem":"maven","stratum":"popular","purl":"pkg:maven/c/d@2"}` + "\n"); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	recs, unfinished, err := readRecords(path)
	if err != nil {
		t.Fatal(err)
	}
	if unfinished != 0 || len(recs) != 2 || recs[0].PURL != "pkg:maven/a/b@1" || recs[1].PURL != "pkg:maven/c/d@2" {
		t.Errorf("after resume got %+v (unfinished %d)", recs, unfinished)
	}
}

// TestRunEvaluateRepairsResultsTail goes through runEvaluate, which repairs
// the results file before it checks GITHUB_TOKEN: unset, run stops there
// without evaluating anything, and the file shows the repair.
func TestRunEvaluateRepairsResultsTail(t *testing.T) {
	recA := `{"ecosystem":"pypi","stratum":"popular","purl":"pkg:pypi/a@1","project_license":{"expression":"","source":"","raw":""},"version_license":{"expression":"","source":"","raw":""}}`
	recB := strings.ReplaceAll(recA, "pkg:pypi/a@1", "pkg:pypi/b@1")
	tests := []struct {
		name    string
		content string
		want    string
	}{
		{"partial last line is cut", recA + "\n" + recB[:30], recA + "\n"},
		{"complete last record gets its newline", recA + "\n" + recB, recA + "\n" + recB + "\n"},
		{"intact file is unchanged", recA + "\n" + recB + "\n", recA + "\n" + recB + "\n"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			in := filepath.Join(dir, "s.tsv")
			out := filepath.Join(dir, "r.jsonl")
			if err := writeSample(in, []sampleRow{{"popular", "pkg:pypi/a@1"}, {"popular", "pkg:pypi/b@1"}}, "source: test"); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(out, []byte(tt.content), 0o644); err != nil {
				t.Fatal(err)
			}
			t.Setenv("GITHUB_TOKEN", "")
			err := runEvaluate(context.Background(), in, out, 25)
			if err == nil || !strings.Contains(err.Error(), "GITHUB_TOKEN") {
				t.Fatalf("err = %v, want the GITHUB_TOKEN stop", err)
			}
			got, err := os.ReadFile(out)
			if err != nil {
				t.Fatal(err)
			}
			if string(got) != tt.want {
				t.Errorf("file after run =\n%q\nwant\n%q", got, tt.want)
			}
		})
	}
}

func TestCaptureHandlerRecordsTierFailures(t *testing.T) {
	sink := &tierFailureSink{}
	logger := slog.New(captureHandler{sink: sink, next: slog.DiscardHandler})
	logger.Warn("license_manifest_fetch_failed", "ecosystem", "maven", "namespace", "org.Example", "name", "lib", "version", "1.0", "error", "timeout")
	logger.Warn("license_clearlydefined_rate_limited", "ecosystem", "pypi", "namespace", "", "name", "Requests", "version", "2.0")
	logger.Warn("some_other_event", "ecosystem", "nuget", "namespace", "", "name", "Foo", "version", "3.0")

	tests := []struct {
		purl string
		want string
	}{
		{"pkg:maven/org.example/lib@1.0", "license_manifest_fetch_failed"},
		{"pkg:pypi/requests@2.0", "license_clearlydefined_rate_limited"},
		{"pkg:nuget/Foo@3.0", ""},
		{"pkg:maven/org.example/lib@2.0", ""},
	}
	for _, tt := range tests {
		t.Run(tt.purl, func(t *testing.T) {
			if got := sink.take(tt.purl); got != tt.want {
				t.Errorf("take(%s) = %q, want %q", tt.purl, got, tt.want)
			}
		})
	}
	if got := sink.take("pkg:maven/org.example/lib@1.0"); got != "" {
		t.Errorf("second take = %q, want empty (take forgets the event)", got)
	}
}
