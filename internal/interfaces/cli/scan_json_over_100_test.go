package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/future-architect/uzomuzo-oss/internal/application"
	scanapp "github.com/future-architect/uzomuzo-oss/internal/application/scan"
	"github.com/future-architect/uzomuzo-oss/internal/domain/analysis"
	"github.com/future-architect/uzomuzo-oss/internal/domain/config"
	"github.com/future-architect/uzomuzo-oss/internal/domain/scan"
	"github.com/future-architect/uzomuzo-oss/internal/infrastructure/github"
)

type jsonBatchInputSource struct {
	client *github.Client
	inputs map[string]*analysis.Analysis
}

func (s *jsonBatchInputSource) AnalyzeFromPURLs(ctx context.Context, keys []string) (map[string]*analysis.Analysis, error) {
	analyses := make(map[string]*analysis.Analysis, len(keys))
	for _, key := range keys {
		if a := s.inputs[key]; a != nil {
			analyses[key] = a
		} else {
			analyses[key] = &analysis.Analysis{OriginalPURL: key, RepoURL: key}
		}
	}
	if err := s.client.FetchRepositoryStates(ctx, analyses); err != nil {
		return nil, err
	}
	return analyses, nil
}

func (s *jsonBatchInputSource) AnalyzeFromGitHubURLs(ctx context.Context, keys []string) (map[string]*analysis.Analysis, error) {
	return s.AnalyzeFromPURLs(ctx, keys)
}

// TestScanJSONOutputValidOver100Repos checks that the GitHub batch progress
// lines printed for batches over 100 repositories never reach stdout. The
// "unauthorized" cases make every GraphQL call fail, so no rate limit reset time
// is ever recorded and the progress lines take their no-reset branch.
func TestScanJSONOutputValidOver100Repos(t *testing.T) {
	for _, tc := range []struct {
		name            string
		n               int
		fixture         string
		status          int
		wantAllRequests bool
		wantCompleted   string
	}{
		{name: "101_repos", n: 101, fixture: "repository_ok.json", status: http.StatusOK, wantAllRequests: true, wantCompleted: "processing completed: 101/101 (total_cost=101 avg_cost=1.00 remaining=4999 reset="},
		{name: "250_repos", n: 250, fixture: "repository_ok.json", status: http.StatusOK, wantAllRequests: true, wantCompleted: "processing completed: 250/250 (total_cost=250 avg_cost=1.00 remaining=4999 reset="},
		{name: "101_repos_unauthorized", n: 101, fixture: "bad_credentials.json", status: http.StatusUnauthorized, wantCompleted: "processing completed: 101/101 (total_cost=0 avg_cost=0.00)\n"},
		{name: "250_repos_unauthorized", n: 250, fixture: "bad_credentials.json", status: http.StatusUnauthorized, wantCompleted: "processing completed: 250/250 (total_cost=0 avg_cost=0.00)\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			graphqlBody, err := os.ReadFile(filepath.Join("testdata", "github_graphql", tc.fixture))
			if err != nil {
				t.Fatalf("read GraphQL fixture: %v", err)
			}
			var graphqlRequests atomic.Int64
			var mu sync.Mutex
			var unexpectedPaths []string
			var handlerErrors []error
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/graphql" {
					mu.Lock()
					unexpectedPaths = append(unexpectedPaths, r.URL.Path)
					mu.Unlock()
					http.NotFound(w, r)
					return
				}
				graphqlRequests.Add(1)
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(tc.status)
				if _, err := w.Write(graphqlBody); err != nil {
					mu.Lock()
					handlerErrors = append(handlerErrors, err)
					mu.Unlock()
				}
			}))
			t.Cleanup(srv.Close)

			cfg := &config.Config{GitHub: config.GetDefaultGitHub()}
			cfg.GitHub.Token = "test-token"
			cfg.GitHub.BaseURL = srv.URL
			cfg.GitHub.Timeout = 10 * time.Second
			client := github.NewClient(cfg)
			svc, err := scanapp.NewService(application.NewAnalysisService(&jsonBatchInputSource{client: client}))
			if err != nil {
				t.Fatalf("create scan service: %v", err)
			}

			args := make([]string, tc.n)
			for i := range args {
				args[i] = fmt.Sprintf("https://github.com/example-org/repo-%03d", i)
			}

			stdout := capturePipe(t, &os.Stdout)
			stderr := capturePipe(t, &os.Stderr)
			runErr := runScanDirect(context.Background(), svc, args, ScanOptions{Format: FormatJSON}, scan.FailPolicy{}, scanapp.ActionsConfig{})
			stdoutData := stdout.finish(t)
			stderrData := stderr.finish(t)
			if runErr != nil {
				t.Fatalf("run scan: %v", runErr)
			}

			mu.Lock()
			paths := append([]string(nil), unexpectedPaths...)
			writeErrs := append([]error(nil), handlerErrors...)
			mu.Unlock()
			if len(paths) > 0 {
				t.Errorf("unexpected HTTP paths: %v", paths)
			}
			if len(writeErrs) > 0 {
				t.Errorf("HTTP response write errors: %v", writeErrs)
			}
			got := graphqlRequests.Load()
			if tc.wantAllRequests && got < int64(tc.n) {
				t.Errorf("GraphQL requests = %d, want at least %d", got, tc.n)
			}
			if got < 1 {
				t.Errorf("GraphQL requests = %d, want at least 1", got)
			}

			var output struct {
				Packages []json.RawMessage `json:"packages"`
			}
			if err := json.Unmarshal(stdoutData, &output); err != nil {
				prefix := stdoutData
				if len(prefix) > 200 {
					prefix = prefix[:200]
				}
				t.Fatalf("stdout is not valid JSON: %v; first 200 bytes: %q", err, prefix)
			}
			if got := len(output.Packages); got != tc.n {
				t.Errorf("JSON packages = %d, want %d", got, tc.n)
			}
			// The completion line on stderr proves the branch under test ran.
			if !bytes.Contains(stderrData, []byte(tc.wantCompleted)) {
				t.Errorf("stderr does not contain %q; stderr:\n%s", tc.wantCompleted, stderrData)
			}
		})
	}
}

// pipeCapture redirects one of the process-wide output files into a pipe and
// reads it concurrently, so a large output cannot fill the pipe buffer.
type pipeCapture struct {
	target   **os.File
	previous *os.File
	writer   *os.File
	done     chan pipeReadResult
}

type pipeReadResult struct {
	data []byte
	err  error
}

func capturePipe(t *testing.T, target **os.File) *pipeCapture {
	t.Helper()
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatalf("create pipe: %v", err)
	}
	c := &pipeCapture{target: target, previous: *target, writer: writer, done: make(chan pipeReadResult, 1)}
	*target = writer
	t.Cleanup(func() {
		*target = c.previous
		if err := writer.Close(); err != nil && !errors.Is(err, os.ErrClosed) {
			t.Errorf("close pipe writer: %v", err)
		}
		if err := reader.Close(); err != nil && !errors.Is(err, os.ErrClosed) {
			t.Errorf("close pipe reader: %v", err)
		}
	})
	go func() {
		data, err := io.ReadAll(reader)
		c.done <- pipeReadResult{data: data, err: err}
	}()
	return c
}

// finish restores the original file and returns everything written to the pipe.
func (c *pipeCapture) finish(t *testing.T) []byte {
	t.Helper()
	*c.target = c.previous
	if err := c.writer.Close(); err != nil {
		t.Fatalf("close pipe writer: %v", err)
	}
	res := <-c.done
	if res.err != nil {
		t.Fatalf("read pipe: %v", res.err)
	}
	return res.data
}
