package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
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
}

func (s *jsonBatchInputSource) AnalyzeFromPURLs(ctx context.Context, keys []string) (map[string]*analysis.Analysis, error) {
	analyses := make(map[string]*analysis.Analysis, len(keys))
	for _, key := range keys {
		analyses[key] = &analysis.Analysis{OriginalPURL: key, RepoURL: key}
	}
	if err := s.client.FetchRepositoryStates(ctx, analyses); err != nil {
		return nil, err
	}
	return analyses, nil
}

func (s *jsonBatchInputSource) AnalyzeFromGitHubURLs(ctx context.Context, keys []string) (map[string]*analysis.Analysis, error) {
	return s.AnalyzeFromPURLs(ctx, keys)
}

func TestScanJSONOutputValidOver100Repos(t *testing.T) {
	for _, tc := range []struct {
		name string
		n    int
	}{
		{name: "101_repos", n: 101},
		{name: "250_repos", n: 250},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const graphqlBody = `{"data":{"repository":{"isArchived":false,"isDisabled":false,"isFork":false,"stargazerCount":1,"forkCount":1,"description":"A repository","homepageUrl":"","primaryLanguage":null,"licenseInfo":null,"repositoryTopics":{"nodes":[]},"parent":null,"defaultBranchRef":{"name":"main","target":{"history":{"nodes":[]}}}},"rateLimit":{"cost":1,"remaining":4999,"resetAt":"2099-01-01T00:00:00Z"}}}`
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
				if _, err := io.WriteString(w, graphqlBody); err != nil {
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

			reader, writer, err := os.Pipe()
			if err != nil {
				t.Fatalf("create stdout pipe: %v", err)
			}
			previousStdout := os.Stdout
			os.Stdout = writer
			t.Cleanup(func() {
				os.Stdout = previousStdout
				if err := writer.Close(); err != nil && !errors.Is(err, os.ErrClosed) {
					t.Errorf("close stdout writer: %v", err)
				}
				if err := reader.Close(); err != nil && !errors.Is(err, os.ErrClosed) {
					t.Errorf("close stdout reader: %v", err)
				}
			})
			type readResult struct {
				data []byte
				err  error
			}
			readDone := make(chan readResult, 1)
			go func() {
				data, err := io.ReadAll(reader)
				readDone <- readResult{data: data, err: err}
			}()

			runErr := runScanDirect(context.Background(), svc, args, ScanOptions{Format: FormatJSON}, scan.FailPolicy{}, scanapp.ActionsConfig{})
			os.Stdout = previousStdout
			closeErr := writer.Close()
			captured := <-readDone
			if runErr != nil {
				t.Fatalf("run scan: %v", runErr)
			}
			if closeErr != nil {
				t.Fatalf("close stdout writer: %v", closeErr)
			}
			if captured.err != nil {
				t.Fatalf("read stdout: %v", captured.err)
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
			if got := graphqlRequests.Load(); got < int64(tc.n) {
				t.Errorf("GraphQL requests = %d, want at least %d", got, tc.n)
			}

			var output struct {
				Packages []json.RawMessage `json:"packages"`
			}
			if err := json.Unmarshal(captured.data, &output); err != nil {
				prefix := captured.data
				if len(prefix) > 200 {
					prefix = prefix[:200]
				}
				t.Fatalf("stdout is not valid JSON: %v; first 200 bytes: %q", err, prefix)
			}
			if got := len(output.Packages); got != tc.n {
				t.Errorf("JSON packages = %d, want %d", got, tc.n)
			}
		})
	}
}
