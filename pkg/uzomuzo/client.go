// Package uzomuzo provides a simple API for security analysis of software packages
// using OpenSSF Scorecard metrics and PURL (Package URL) specifications.
package uzomuzo

import (
	"context"
	"os"
	"reflect"

	"github.com/future-architect/uzomuzo-oss/internal/application"
	"github.com/future-architect/uzomuzo-oss/internal/domain/config"
)

// Option configures an Evaluator.
type Option = application.Option

// AnalysisEnricher is called between Phase 1 (registry EOL) and Phase 3
// (lifecycle/build-health assessment). It may mutate Analysis.EOL and
// Analysis.Error fields. Use this to inject custom EOL catalog evaluation.
type AnalysisEnricher = application.AnalysisEnricher

// WithEnricher appends an enricher to the pipeline between Phase 1 and Phase 3.
//
// Example:
//
//	evaluator := uzomuzo.NewEvaluator(token, uzomuzo.WithEnricher(myCatalogEnricher))
func WithEnricher(e AnalysisEnricher) Option {
	return application.WithEnricher(e)
}

// EvaluationService is the narrow interface the Evaluator delegates to.
// *application.AnalysisService satisfies this interface.
// External callers can implement it to inject a test double or an alternate
// backend via NewEvaluatorFromService.
type EvaluationService interface {
	// ProcessBatchPURLs evaluates multiple PURLs and returns Analysis results
	// keyed by input PURL.
	ProcessBatchPURLs(ctx context.Context, purls []string) (map[string]*Analysis, error)
	// ProcessBatchGitHubURLs evaluates multiple GitHub repository URLs.
	ProcessBatchGitHubURLs(ctx context.Context, urls []string) (map[string]*Analysis, error)
	// WriteScoreCardCSV exports analysis results to a CSV file.
	WriteScoreCardCSV(results map[string]*Analysis, filename string) error
}

// Evaluator performs full security & lifecycle evaluation including
// primary-source EOL (registry heuristics / deprecation) integration.
// DDD Layer exposure: public facade over application.AnalysisService.
type Evaluator struct {
	service EvaluationService
}

// NewEvaluator creates a new Evaluator with the specified GitHub token.
// If githubToken is empty, it falls back to the GITHUB_TOKEN environment variable.
// The optional hex.pm API key is read from HEX_API_KEY, as the CLI does.
//
// Example:
//
//	client := uzomuzo.NewEvaluator(os.Getenv("GITHUB_TOKEN"))
//	client := uzomuzo.NewEvaluator(token, uzomuzo.WithEnricher(myCatalogEnricher))
func NewEvaluator(githubToken string, opts ...Option) *Evaluator {
	if githubToken == "" {
		githubToken = os.Getenv("GITHUB_TOKEN")
	}

	// Create config with defaults and override GitHub token
	cfg := config.NewConfigWithDefaults()
	cfg.GitHub.Token = githubToken
	// No config loader runs here, so the key is read directly, as GITHUB_TOKEN is.
	cfg.Hex.APIKey = os.Getenv("HEX_API_KEY")

	service := application.NewAnalysisServiceFromConfig(cfg, opts...)
	return &Evaluator{service: service}
}

// NewEvaluatorFromService creates an Evaluator backed by the provided EvaluationService.
// This allows callers to inject a custom implementation (e.g., a catalog overlay or
// test double). Previously this accepted *application.AnalysisService directly; the
// parameter type is now the EvaluationService interface so external modules can call it.
// *application.AnalysisService still satisfies the interface.
//
// It panics if service is nil or a typed-nil pointer: a missing required
// dependency is a programmer error, and failing fast at construction gives a
// clear message instead of an opaque nil-pointer panic on the first Evaluate call.
func NewEvaluatorFromService(service EvaluationService) *Evaluator {
	if isNilService(service) {
		panic("uzomuzo: NewEvaluatorFromService requires a non-nil EvaluationService")
	}
	return &Evaluator{service: service}
}

// isNilService reports whether service is an untyped nil interface or a
// typed-nil pointer (e.g. var s *MyService; isNilService(s) == true). A
// typed-nil pointer is held in a non-nil interface value, so a plain
// `service == nil` check would miss it and the nil would surface only later.
func isNilService(service EvaluationService) bool {
	if service == nil {
		return true
	}
	v := reflect.ValueOf(service)
	switch v.Kind() {
	case reflect.Pointer, reflect.Map, reflect.Slice, reflect.Chan, reflect.Func:
		return v.IsNil()
	default:
		return false
	}
}

// EvaluatePURLs performs full evaluation for multiple PURLs.
// Each PURL should follow the Package URL specification (https://github.com/package-url/purl-spec).
// Supported ecosystems: npm, pypi, maven, cargo, golang, gem, nuget, composer, hex.
func (e *Evaluator) EvaluatePURLs(ctx context.Context, purls []string) (map[string]*Analysis, error) {
	return e.service.ProcessBatchPURLs(ctx, purls)
}

// EvaluateGitHubRepos performs full evaluation for multiple GitHub repositories.
// Accepts URL forms like: https://github.com/owner/repo or github.com/owner/repo.
func (e *Evaluator) EvaluateGitHubRepos(ctx context.Context, urls []string) (map[string]*Analysis, error) {
	return e.service.ProcessBatchGitHubURLs(ctx, urls)
}

// ExportCSV exports analysis results to a CSV file with comprehensive security metrics.
// The CSV file includes scorecard scores, security classifications, and repository metadata.
//
// Example:
//
//	err := client.ExportCSV(results, "security_report.csv")
func (e *Evaluator) ExportCSV(results map[string]*Analysis, filename string) error {
	return e.service.WriteScoreCardCSV(results, filename)
}
