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
