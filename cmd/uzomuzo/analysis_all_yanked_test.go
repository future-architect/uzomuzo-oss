package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/future-architect/uzomuzo-oss/internal/application"
	"github.com/future-architect/uzomuzo-oss/internal/common"
	"github.com/future-architect/uzomuzo-oss/internal/domain/analysis"
	"github.com/future-architect/uzomuzo-oss/internal/domain/config"
	"github.com/future-architect/uzomuzo-oss/internal/infrastructure/crates"
	"github.com/future-architect/uzomuzo-oss/internal/infrastructure/depsdev"
	"github.com/future-architect/uzomuzo-oss/internal/infrastructure/github"
	"github.com/future-architect/uzomuzo-oss/internal/infrastructure/integration"
)

// TestProcessBatchPURLs_DepsDevMissAndRegistryAnswer runs the real deps.dev and
// crates.io clients against local servers. An unversioned cargo PURL is used
// because no EOL rule sends a request for it.
func TestProcessBatchPURLs_DepsDevMissAndRegistryAnswer(t *testing.T) {
	const (
		p         = "pkg:cargo/two-words"
		allYanked = `{"crate":{"name":"two-words","yanked":true}}`
		notFound  = http.StatusNotFound
		down      = http.StatusServiceUnavailable
		// Each of these stands for a 200 with the body in okBodies.
		garbled = -1
		empty   = -2
		listed  = -3
	)
	okBodies := map[int]string{
		garbled: "{",
		empty:   `{"versions":[]}`,
		listed:  `{"versions":[{"versionKey":{"version":"1.0.0"},"isDefault":true}],"version":{"versionKey":{"system":"CARGO","name":"two-words","version":"1.0.0"}}}`,
	}
	tests := []struct {
		name             string
		versionsStatus   int // deps.dev /systems/{system}/packages/{name}
		purlStatus       int // deps.dev /purl/{purl}
		registryStatus   int
		registryBody     string
		wantErrorCleared bool
	}{
		{"every release yanked", notFound, notFound, http.StatusOK, allYanked, true},
		{"registry spells the name with an underscore", notFound, notFound, http.StatusOK, `{"crate":{"name":"Two_Words","yanked":true}}`, true},

		{"deps.dev is down", down, down, http.StatusOK, allYanked, false},
		{"deps.dev package lookup is down", notFound, down, http.StatusOK, allYanked, false},
		{"deps.dev versions lookup is down", down, notFound, http.StatusOK, allYanked, false},
		{"deps.dev package answer is unreadable", notFound, garbled, http.StatusOK, allYanked, false},
		{"deps.dev limits the request rate", notFound, http.StatusTooManyRequests, http.StatusOK, allYanked, false},

		{"deps.dev lists a version but not the package", listed, notFound, http.StatusOK, allYanked, false},
		{"deps.dev lists no version and not the package", empty, notFound, http.StatusOK, allYanked, false},
		// The package is known, so there is no miss to clear.
		{"deps.dev has the package but no version list", notFound, listed, http.StatusOK, allYanked, true},

		{"some release available", notFound, notFound, http.StatusOK, `{"crate":{"name":"two-words","yanked":false}}`, false},
		{"registry names another package", notFound, notFound, http.StatusOK, `{"crate":{"name":"other","yanked":true}}`, false},
		{"registry does not have the package", notFound, notFound, http.StatusNotFound, "", false},
		{"registry request fails", notFound, notFound, http.StatusForbidden, "", false},
		{"registry answer is unreadable", notFound, notFound, http.StatusOK, `{"crate":{"yanked":true`, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			depsDev := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				status := notFound
				switch {
				case strings.HasPrefix(r.URL.Path, "/v3alpha/systems/cargo/packages/two-words"):
					status = tt.versionsStatus
				case strings.HasPrefix(r.URL.Path, "/v3alpha/purl/"):
					status = tt.purlStatus
				}
				if body, ok := okBodies[status]; ok {
					_, _ = w.Write([]byte(body))
					return
				}
				w.WriteHeader(status)
			}))
			defer depsDev.Close()
			var asked atomic.Bool
			registry := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				asked.Store(true)
				w.WriteHeader(tt.registryStatus)
				_, _ = w.Write([]byte(tt.registryBody))
			}))
			defer registry.Close()

			crate := crates.NewClient()
			crate.SetBaseURL(registry.URL)
			source := integration.NewIntegrationService(
				github.NewClient(&config.Config{}),
				depsdev.NewDepsDevClient(&config.DepsDevConfig{BaseURL: depsDev.URL, Timeout: 5 * time.Second, BatchSize: 100}),
				integration.WithCratesClient(crate))

			results, err := application.NewAnalysisService(source).ProcessBatchPURLs(context.Background(), []string{p})
			if err != nil {
				t.Fatalf("ProcessBatchPURLs: %v", err)
			}
			if !asked.Load() {
				t.Fatal("registry was not asked")
			}
			got := results[p]
			if !tt.wantErrorCleared {
				if !common.IsResourceNotFoundError(got.Error) || !strings.Contains(got.Error.Error(), "package not found in deps.dev") {
					t.Errorf("Error = %v, want the not-found error", got.Error)
				}
				return
			}
			if got.Error != nil {
				t.Errorf("Error = %v, want nil", got.Error)
			}
			if got.EOL.State != analysis.EOLNotEOL {
				t.Errorf("EOL state = %q, want %q", got.EOL.State, analysis.EOLNotEOL)
			}
			life := got.GetLifecycleResult()
			if life == nil {
				t.Fatal("package was not assessed")
			}
			if want := "All releases yanked on crates.io"; life.Label != string(analysis.LabelReviewNeeded) || life.Reason != want {
				t.Errorf("lifecycle = %q (%q), want %q (%q)", life.Label, life.Reason, analysis.LabelReviewNeeded, want)
			}
		})
	}
}

// TestProcessBatchPURLs_FailedLookupKeepsOutput pins that telling a failed PURL
// lookup from a 404 adds nothing to the marshaled Analysis library users read.
func TestProcessBatchPURLs_FailedLookupKeepsOutput(t *testing.T) {
	const p = "pkg:cargo/two-words"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/v3alpha/purl/") {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()
	source := integration.NewIntegrationService(
		github.NewClient(&config.Config{}),
		depsdev.NewDepsDevClient(&config.DepsDevConfig{BaseURL: srv.URL, Timeout: 5 * time.Second, BatchSize: 100}))
	results, err := application.NewAnalysisService(source).ProcessBatchPURLs(context.Background(), []string{p})
	if err != nil {
		t.Fatalf("ProcessBatchPURLs: %v", err)
	}
	doc, err := json.Marshal(results[p])
	if err != nil {
		t.Fatal(err)
	}
	var got struct{ PackageLinks, Error json.RawMessage }
	if err := json.Unmarshal(doc, &got); err != nil {
		t.Fatal(err)
	}
	if string(got.PackageLinks) != "null" {
		t.Errorf("PackageLinks = %s, want null", got.PackageLinks)
	}
	if want := `{"Type":7,"Message":"package not found in deps.dev: pkg:cargo/two-words","Cause":null,"Context":{}}`; string(got.Error) != want {
		t.Errorf("Error = %s, want %s", got.Error, want)
	}
}
