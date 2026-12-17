package eolevaluator

import (
	"context"
	"log/slog"
	"net/url"
	"reflect"
	"strings"
	"sync"

	"github.com/future-architect/uzomuzo-oss/internal/common/links"
	purl "github.com/future-architect/uzomuzo-oss/internal/common/purl"
	domain "github.com/future-architect/uzomuzo-oss/internal/domain/analysis"
	"github.com/future-architect/uzomuzo-oss/internal/infrastructure/crates"
	"github.com/future-architect/uzomuzo-oss/internal/infrastructure/hex"
	"github.com/future-architect/uzomuzo-oss/internal/infrastructure/maven"
	"github.com/future-architect/uzomuzo-oss/internal/infrastructure/npmjs"
	"github.com/future-architect/uzomuzo-oss/internal/infrastructure/nuget"
	"github.com/future-architect/uzomuzo-oss/internal/infrastructure/packagist"
	"github.com/future-architect/uzomuzo-oss/internal/infrastructure/pypi"
)

// Evaluator implements domain.EOLEvaluatorPort by querying primary sources.
// --- Minimal client seam interfaces (Infrastructure local) ---
// These interfaces allow injecting fakes in tests without exporting new types.
// They purposefully expose only the evaluator-needed methods to keep surface small.
type packagistAbandonedClient interface {
	GetAbandoned(ctx context.Context, vendor, name string) (bool, string, error)
}
type nugetDeprecationClient interface {
	GetDeprecation(ctx context.Context, packageID string) (*nuget.DeprecationInfo, bool, error)
}
type mavenRelocationClient interface {
	GetRelocation(ctx context.Context, groupID, artifactID, version string) (*maven.RelocationInfo, bool, error)
}
type npmDeprecationClient interface {
	GetDeprecation(ctx context.Context, namespace, name, version string) (*npmjs.DeprecationInfo, bool, error)
}

type Evaluator struct {
	pg     packagistAbandonedClient
	ng     nugetDeprecationClient
	mvn    mavenRelocationClient
	npm    npmDeprecationClient
	pypi   *pypi.Client
	crates *crates.Client
	hex    *hex.Client
	// rule chain (rebuilt each EvaluateBatch)
	rules      []eolRuleFunc
	maxWorkers int
}

// eolRuleFunc represents a short-circuiting terminal rule that may decide final EOL status.
// Return true when the rule has conclusively set a terminal state and no further terminal rules
// should run (evidence adders will be skipped if short-circuited).
type eolRuleFunc func(ctx context.Context, key string, a *domain.Analysis, st *domain.EOLStatus) (done bool)

// NewEvaluator creates an EOL evaluator with registry-based rule chain.
func NewEvaluator(pg *packagist.Client) *Evaluator {
	var pgc packagistAbandonedClient = pg
	return &Evaluator{
		pg:         pgc,
		ng:         nuget.NewClient(),
		mvn:        maven.NewClient(),
		npm:        npmjs.NewClient(),
		pypi:       pypi.NewClient(),
		crates:     crates.NewClient(),
		hex:        hex.NewClient(),
		maxWorkers: 12,
	}
}

// SetMaxWorkers bounds parallelism (zero/negative => sequential).
func (e *Evaluator) SetMaxWorkers(n int) { e.maxWorkers = n }

// SetNuGetClient overrides the default NuGet client (useful for tests).
func (e *Evaluator) SetNuGetClient(ng *nuget.Client) { e.ng = ng }

// SetMavenClient overrides the default Maven client (useful for tests).
func (e *Evaluator) SetMavenClient(mv *maven.Client) { e.mvn = mv }

// SetNpmClient overrides the default npmjs client (useful for tests).
func (e *Evaluator) SetNpmClient(npm npmDeprecationClient) { e.npm = npm }

// SetPyPIClient overrides the default PyPI client (useful for tests).
func (e *Evaluator) SetPyPIClient(pc *pypi.Client) { e.pypi = pc }

// SetCratesClient overrides the default crates.io client (useful for tests).
func (e *Evaluator) SetCratesClient(cc *crates.Client) { e.crates = cc }

// SetHexClient overrides the default hex.pm client (shares the integration-phase cache; useful for tests).
func (e *Evaluator) SetHexClient(hc *hex.Client) { e.hex = hc }

// (Removed) suppressions support eliminated; heuristic-based evidence gathering removed.

// ensureRuleChain (re)builds the ordered terminal rules and evidence adders.
// Cheap enough to call every EvaluateBatch; keeps behavior in sync with feature flags.
func (e *Evaluator) ensureRuleChain() {
	// Terminal rules in priority order (first match wins / short-circuits)
	e.rules = []eolRuleFunc{
		func(ctx context.Context, key string, a *domain.Analysis, st *domain.EOLStatus) bool {
			return e.applyPackagistAbandoned(ctx, a, st)
		},
		func(ctx context.Context, key string, a *domain.Analysis, st *domain.EOLStatus) bool {
			return e.applyNuGetDeprecation(ctx, a, st)
		},
		func(ctx context.Context, key string, a *domain.Analysis, st *domain.EOLStatus) bool {
			return e.applyNpmStableDeprecation(ctx, a, st)
		},
		func(ctx context.Context, key string, a *domain.Analysis, st *domain.EOLStatus) bool {
			return e.applyNpmPURLDeprecation(ctx, a, st)
		},
		func(ctx context.Context, key string, a *domain.Analysis, st *domain.EOLStatus) bool { // PyPI classifier explicit inactivity
			return e.applyPyPIClassifier(ctx, a, st)
		},
		func(ctx context.Context, key string, a *domain.Analysis, st *domain.EOLStatus) bool { // PyPI version yanked
			return e.applyPyPIYanked(ctx, a, st)
		},
		func(ctx context.Context, key string, a *domain.Analysis, st *domain.EOLStatus) bool { // Cargo version yanked
			return e.applyCargoYanked(ctx, a, st)
		},
		func(ctx context.Context, key string, a *domain.Analysis, st *domain.EOLStatus) bool { // Hex release retired
			return e.applyHexRetired(ctx, a, st)
		},
		func(ctx context.Context, key string, a *domain.Analysis, st *domain.EOLStatus) bool {
			return e.applyMavenRelocation(ctx, a, st)
		},
		func(ctx context.Context, key string, a *domain.Analysis, st *domain.EOLStatus) bool { // deps.dev IsDeprecated fallback (LAST: only fires when no authoritative rule fired)
			return e.applyDepsDevDeprecated(ctx, a, st)
		},
	}
}

// applyPackagistAbandoned detects abandoned Composer/Packagist packages.
func (e *Evaluator) applyPackagistAbandoned(ctx context.Context, a *domain.Analysis, status *domain.EOLStatus) (done bool) {
	if status.State == domain.EOLEndOfLife || a == nil || a.Package == nil || e.pg == nil {
		return false
	}
	pp := purl.NewParser()
	parsed, err := pp.Parse(a.Package.PURL)
	if err != nil {
		return false
	}
	vendor, name := parseComposerFromPURL(parsed)
	if vendor == "" || name == "" {
		return false
	}
	abd, succ, err := e.pg.GetAbandoned(ctx, vendor, name)
	if err != nil {
		slog.Error("eol: packagist abandoned fetch failed", "vendor", vendor, "name", name, "error", err)
		return false
	}
	if !abd {
		return false
	}
	slog.Debug("eol: packagist package abandoned", "vendor", vendor, "name", name, "successor", succ)
	status.State = domain.EOLEndOfLife
	pkgUI := "https://packagist.org/packages/" + vendor + "/" + name
	pkgAPI := pkgUI + ".json"
	status.Evidences = append(status.Evidences, domain.EOLEvidence{
		Source:     "Packagist",
		Summary:    "Package marked abandoned. UI: " + pkgUI,
		Reference:  pkgAPI,
		Confidence: 1.0,
	})
	if succ != "" {
		status.Successor = succ
	}
	return true
}

// applyNuGetDeprecation checks NuGet deprecation metadata.
func (e *Evaluator) applyNuGetDeprecation(ctx context.Context, a *domain.Analysis, status *domain.EOLStatus) (done bool) {
	if status.State == domain.EOLEndOfLife || a == nil || a.Package == nil || e.ng == nil {
		return false
	}
	pp := purl.NewParser()
	parsed, err := pp.Parse(a.Package.PURL)
	if err != nil {
		return false
	}
	id := parseNuGetIDFromPURL(parsed)
	if id == "" {
		return false
	}
	info, found, err := e.ng.GetDeprecation(ctx, id)
	if err != nil {
		slog.Error("eol: nuget deprecation fetch failed", "id", id, "error", err)
		return false
	}
	if !found || info == nil {
		return false
	}
	slog.Debug("eol: nuget deprecation fetched", "id", id, "reasons", info.Reasons, "alt", info.AlternatePackageID)
	newState, succ, evs := decideNuGetEOL(id, info)
	if len(evs) > 0 {
		status.Evidences = append(status.Evidences, evs...)
	}
	if newState == domain.EOLEndOfLife {
		status.State = domain.EOLEndOfLife
		if succ != "" {
			status.Successor = succ
		}
		return true
	}
	return false
}

// applyNpmStableDeprecation checks if the stable requested version is deprecated.

func (e *Evaluator) applyNpmStableDeprecation(ctx context.Context, a *domain.Analysis, status *domain.EOLStatus) (done bool) {
	if status.State == domain.EOLEndOfLife || a == nil || a.EffectivePURL == "" || e.npm == nil || a.ReleaseInfo == nil || a.ReleaseInfo.StableVersion == nil || a.ReleaseInfo.StableVersion.Version == "" {
		return false
	}
	purlParser := purl.NewParser()
	parsed, err := purlParser.Parse(a.EffectivePURL)
	if err != nil || parsed.Ecosystem() != "npm" {
		return false
	}
	return e.checkNpmDeprecation(ctx, a, parsed.Namespace(), parsed.Name(), a.ReleaseInfo.StableVersion.Version, "npmjs_stable_version_is_eol", status)
}

// applyNpmPURLDeprecation is a fallback npm deprecation check that uses the version
// from EffectivePURL when ReleaseInfo.StableVersion is unavailable (e.g., deps.dev data lag).
// This addresses issue #218 where packages like vm2 are deprecated on npm but miss
// detection because the stable version data is absent.
func (e *Evaluator) applyNpmPURLDeprecation(ctx context.Context, a *domain.Analysis, status *domain.EOLStatus) (done bool) {
	if status.State == domain.EOLEndOfLife || a == nil || a.EffectivePURL == "" || e.npm == nil {
		return false
	}
	// Skip if applyNpmStableDeprecation already had a chance to run (StableVersion present).
	if a.ReleaseInfo != nil && a.ReleaseInfo.StableVersion != nil && a.ReleaseInfo.StableVersion.Version != "" {
		return false
	}
	purlParser := purl.NewParser()
	parsed, err := purlParser.Parse(a.EffectivePURL)
	if err != nil || parsed.Ecosystem() != "npm" {
		return false
	}
	ver := parsed.Version()
	if ver == "" {
		return false
	}
	return e.checkNpmDeprecation(ctx, a, parsed.Namespace(), parsed.Name(), ver, "npmjs_purl_version_is_eol", status)
}

// checkNpmDeprecation is the shared core for npm deprecation detection.
// It queries the npm registry for the given namespace/name/version and populates
// status on confirmed EOL. logEvent identifies the caller in structured log output.
// The packument it reads also records the registry existence on a (ADR-0043).
func (e *Evaluator) checkNpmDeprecation(ctx context.Context, a *domain.Analysis, ns, name, ver, logEvent string, status *domain.EOLStatus) (done bool) {
	// Guard against typed-nil interface (e.g., var c *npmjs.Client = nil passed to SetNpmClient).
	if isNilInterface(e.npm) {
		return false
	}
	// A cancelled context sends no request, so there is nothing to record.
	if ctx.Err() != nil {
		return false
	}
	info, found, err := e.npm.GetDeprecation(ctx, ns, name, ver)
	observeNpmExistence(a, links.JoinNpmName(strings.TrimSpace(ns), strings.TrimSpace(name)), info, found, err)
	if err != nil || !found || info == nil {
		if err != nil {
			slog.Error("eol: npmjs deprecation check failed", "event", logEvent, "error", err, "namespace", ns, "name", name, "version", ver)
		}
		return false
	}
	pkgID := name
	if ns != "" {
		pkgID = ns + "/" + name
	}
	state, successor, evidences := decideNpmEOL(pkgID, ver, info)
	if state == domain.EOLEndOfLife {
		status.State = state
		status.Successor = successor
		if len(evidences) > 0 {
			status.Evidences = append(status.Evidences, evidences...)
		}
		slog.Debug("eol: npmjs package is eol", "event", logEvent, "pkg", pkgID, "version", ver, "successor", successor)
		return true
	}
	return false
}

// observeNpmExistence records what one packument request said about the
// package: found only when the packument names it, not_found on a 404 (the client reports one only from the registry host it
// asked) or when every version was unpublished, unknown otherwise. An empty
// name sends no request, so it records nothing. See ADR-0043.
func observeNpmExistence(a *domain.Analysis, fullName string, info *npmjs.DeprecationInfo, found bool, err error) {
	if strings.TrimSpace(fullName) == "" {
		return
	}
	switch {
	case err != nil:
		a.ObserveExistence(domain.ExistenceUnknown, domain.ExistenceSourceNpm)
	case !found || info == nil:
		a.ObserveExistence(domain.ExistenceNotFound, domain.ExistenceSourceNpm)
	case info.FromOtherHost || !npmjs.SamePackage(info.Name, fullName):
		a.ObserveExistence(domain.ExistenceUnknown, domain.ExistenceSourceNpm)
	case info.PackageUnpublished:
		a.ObserveExistence(domain.ExistenceNotFound, domain.ExistenceSourceNpm)
	default:
		a.ObserveExistence(domain.ExistenceFound, domain.ExistenceSourceNpm)
	}
}

// isNilInterface reports whether v is nil or a typed-nil interface (e.g., a nil
// pointer wrapped in an interface). It safely handles non-nilable dynamic types
// (struct values with value receivers) by checking the reflected Kind before
// calling IsNil.
func isNilInterface(v any) bool {
	if v == nil {
		return true
	}
	rv := reflect.ValueOf(v)
	switch rv.Kind() {
	case reflect.Chan, reflect.Func, reflect.Interface, reflect.Map, reflect.Pointer, reflect.Slice:
		return rv.IsNil()
	default:
		return false
	}
}

// applyMavenRelocation detects Maven relocation metadata.
func (e *Evaluator) applyMavenRelocation(ctx context.Context, a *domain.Analysis, status *domain.EOLStatus) (done bool) {
	if status.State != domain.EOLEndOfLife && a != nil && a.Package != nil && e.mvn != nil {
		p := purl.NewParser()
		parsed, err := p.Parse(a.Package.PURL)
		if err != nil {
			return false
		}
		slog.Debug("eol: maven branch entered", "purl", a.Package.PURL)
		g, art, v := parseMavenFromPURL(parsed)
		if g == "" || art == "" || v == "" {
			return false
		}
		slog.Debug("eol: maven parsed", "group", g, "artifact", art, "version", v)
		info, found, err := e.mvn.GetRelocation(ctx, g, art, v)
		if err != nil || !found || info == nil {
			return false
		}
		succGA := strings.Trim(info.GroupID+"/"+info.ArtifactID, "/")
		slog.Debug("eol: maven relocation detected", "g", g, "a", art, "v", v, "to", succGA, "message", info.Message)
		status.State = domain.EOLEndOfLife
		if succGA != "" {
			status.Successor = succGA
		}
		ui := "https://search.maven.org/artifact/" + g + "/" + art + "/" + v + "/jar"
		ref := info.POMURL
		if ref == "" {
			ref = ui
		}
		summary := "Artifact relocated"
		if info.Message != "" {
			summary = summary + ": " + info.Message
		}
		summary = summary + " UI: " + ui
		status.Evidences = append(status.Evidences, domain.EOLEvidence{
			Source:     "Maven",
			Summary:    summary,
			Reference:  ref,
			Confidence: 0.95,
		})
		return true
	}
	return false
}

// applyPyPIExplicit checks PyPI project metadata for explicit deprecation/EOL phrases.
// Short-circuits on confirmed EOL. This is a primary-source registry signal.
// applyPyPIClassifier: terminal rule – only classifier-based explicit inactivity.
// It also records the requested version's earliest upload time (ADR-0031), the
// package history (ADR-0042) and the registry existence (ADR-0043) from the
// project response, before the classifier check.
func (e *Evaluator) applyPyPIClassifier(ctx context.Context, a *domain.Analysis, status *domain.EOLStatus) (done bool) {
	if status.State == domain.EOLEndOfLife || a == nil || a.Package == nil || a.Package.PURL == "" || e.pypi == nil {
		return false
	}
	pp := purl.NewParser()
	parsed, err := pp.Parse(a.Package.PURL)
	if err != nil || parsed.Ecosystem() != "pypi" {
		return false
	}
	name := strings.ToLower(parsed.Name())
	// A cancelled context sends no request, so nothing is recorded or fetched.
	if ctx.Err() != nil {
		return false
	}
	info, found, err := e.pypi.GetProject(ctx, name)
	// A namespaced pypi PURL names no PyPI project, and an empty name sends no
	// request, so registry-state enrichment skips both; skip them here too.
	// See ADR-0042 and ADR-0043.
	observe := parsed.Namespace() == "" && strings.TrimSpace(name) != ""
	if err != nil {
		slog.Error("eol: pypi fetch failed", "name", name, "error", err)
		if observe {
			a.ObserveExistence(domain.ExistenceUnknown, domain.ExistenceSourcePyPI)
		}
		return false
	}
	if !found || info == nil {
		if observe {
			a.ObserveExistence(domain.ExistenceNotFound, domain.ExistenceSourcePyPI)
		}
		return false
	}
	a.ObservePyPIPublishedAt(info.ReleasePublishedAt[a.Package.Version])
	if observe {
		// A response for another project does not show that this one exists.
		if !info.FromOtherHost && pypi.SameProject(name, info.Name) {
			a.ObserveExistence(domain.ExistenceFound, domain.ExistenceSourcePyPI)
		} else {
			a.ObserveExistence(domain.ExistenceUnknown, domain.ExistenceSourcePyPI)
		}
		a.ObservePackageHistory(domain.PyPIPackageHistory(info.ReleasePublishedAt))
	}
	if hasPyPIInactiveClassifier(info.Classifiers) { // explicit EOL
		status.State = domain.EOLEndOfLife
		status.Evidences = append(status.Evidences, domain.EOLEvidence{
			Source:     domain.RegistryPyPI,
			Summary:    "Classifier: Development Status :: 7 - Inactive",
			Reference:  "https://pypi.org/project/" + info.Name + "/",
			Confidence: 1.0,
		})
		slog.Debug("eol: pypi inactive classifier explicit EOL", "name", name)
		return true
	}
	return false
}

// applyRegistryYanked is the shared core for yanked-version rules.
//
// The coordinate it reads is OriginalPURL — the version the caller actually asked
// about. It parses that for the given ecosystem, optionally lowercases the name,
// then calls fetch to determine whether that version is yanked. On confirmation it
// appends the evidence (using source and confidence) and promotes status to
// EOLEndOfLife.
//
// An OriginalPURL that is unversioned, empty, unparsable, or of another ecosystem
// is a no-op. See ADR-0021.
//
// EffectivePURL and Package.PURL are deliberately NOT read here — on the GitHub URL
// entry path they carry a version uzomuzo picked, not one the caller pinned.
// applyNpmPURLDeprecation still reads EffectivePURL and so does not yet honour this
// distinction; see ADR-0021 "Not addressed here".
//
// Parameters:
//   - eco: PURL ecosystem type to match (e.g. "pypi", "cargo")
//   - source: EOLEvidence.Source string (e.g. "PyPI", "crates.io")
//   - lowercaseName: if true, the package name is lowercased before passing to fetch
//   - fetch: closure that calls the registry client and returns
//     (yanked, summary, reference, found, err)
//   - confidence: EOLEvidence.Confidence value
//   - logEvent: slog event name emitted on yanked confirmation
func (e *Evaluator) applyRegistryYanked(
	ctx context.Context,
	a *domain.Analysis,
	status *domain.EOLStatus,
	eco, source string,
	lowercaseName bool,
	fetch func(ctx context.Context, name, version string) (yanked bool, summary, reference string, found bool, err error),
	confidence float64,
	logEvent string,
) bool {
	if status.State == domain.EOLEndOfLife || a == nil || a.OriginalPURL == "" {
		return false
	}
	pp := purl.NewParser()
	parsed, err := pp.Parse(a.OriginalPURL)
	if err != nil || parsed.Ecosystem() != eco {
		return false
	}
	name := parsed.Name()
	if lowercaseName {
		name = strings.ToLower(name)
	}
	version := parsed.Version()
	if name == "" || version == "" {
		return false
	}
	yanked, summary, reference, found, fetchErr := fetch(ctx, name, version)
	if fetchErr != nil {
		slog.Error("eol: registry yanked fetch failed", "event", logEvent, "name", name, "version", version, "error", fetchErr)
		return false
	}
	if !found || !yanked {
		return false
	}
	status.State = domain.EOLEndOfLife
	status.Evidences = append(status.Evidences, domain.EOLEvidence{
		Source:     source,
		Summary:    summary,
		Reference:  reference,
		Confidence: confidence,
	})
	slog.Debug(logEvent, "name", name, "version", version)
	return true
}

// applyPyPIYanked checks whether the PyPI version the caller requested (the version
// in OriginalPURL) is yanked on PyPI and promotes to EOL on confirmation. An
// unversioned OriginalPURL is a no-op. See ADR-0021.
//
// Yanked semantics: see pypi.Client.GetVersion (info.yanked OR all urls[].yanked).
// A fetched version response also records its earliest upload time on the
// analysis (ADR-0031).
func (e *Evaluator) applyPyPIYanked(ctx context.Context, a *domain.Analysis, status *domain.EOLStatus) bool {
	if e.pypi == nil {
		return false
	}
	return e.applyRegistryYanked(ctx, a, status, "pypi", domain.RegistryPyPI, true,
		func(ctx context.Context, name, version string) (bool, string, string, bool, error) {
			// GetVersion can answer from its cache without a request, so a
			// cancelled scan must stop here or it would record found.
			if ctx.Err() != nil {
				return false, "", "", false, nil
			}
			info, found, err := e.pypi.GetVersion(ctx, name, version)
			if err != nil || !found || info == nil {
				return false, "", "", found, err
			}
			// A version PyPI serves shows its project exists, even when the
			// project request failed or answered 404. A version 404 says
			// nothing about the project, so it records nothing (ADR-0043).
			if unnamespacedPURL(a.OriginalPURL) && !info.FromOtherHost && pypi.SameProject(name, info.Name) {
				a.ObserveExistence(domain.ExistenceFound, domain.ExistenceSourcePyPI)
			}
			a.ObservePyPIPublishedAt(info.PublishedAt)
			summary := "Version yanked on PyPI"
			if info.YankedReason != "" {
				summary = summary + ": " + info.YankedReason
			}
			ref := "https://pypi.org/project/" + url.PathEscape(info.Name) + "/" + url.PathEscape(info.Version) + "/"
			return info.Yanked, summary, ref, true, nil
		},
		0.95, "eol: pypi version yanked")
}

// unnamespacedPURL reports whether raw parses as a PURL without a namespace.
func unnamespacedPURL(raw string) bool {
	parsed, err := purl.NewParser().Parse(raw)
	return err == nil && parsed.Namespace() == ""
}

// applyCargoYanked checks whether the Cargo version the caller requested (the
// version in OriginalPURL) is yanked on crates.io. An unversioned OriginalPURL is
// a no-op, as in applyPyPIYanked. See ADR-0021.
// crates.io yanks have no upstream successor, so status.Successor is left untouched.
func (e *Evaluator) applyCargoYanked(ctx context.Context, a *domain.Analysis, status *domain.EOLStatus) bool {
	if e.crates == nil {
		return false
	}
	return e.applyRegistryYanked(ctx, a, status, "cargo", domain.RegistryCrates, false,
		func(ctx context.Context, name, version string) (bool, string, string, bool, error) {
			info, found, err := e.crates.GetVersion(ctx, name, version)
			if err != nil || !found || info == nil {
				return false, "", "", found, err
			}
			ref := "https://crates.io/crates/" + url.PathEscape(name) + "/" + url.PathEscape(version)
			return info.Yanked, "Version yanked on crates.io", ref, true, nil
		},
		1.0, "eol: cargo version yanked")
}

// applyHexRetired checks whether the Hex release the caller requested (the version
// in OriginalPURL) is retired on hex.pm (reasons: deprecated, security, renamed,
// invalid, other). Retirement is per release, so an unversioned OriginalPURL is a
// no-op, as in applyCargoYanked. See ADR-0021.
func (e *Evaluator) applyHexRetired(ctx context.Context, a *domain.Analysis, status *domain.EOLStatus) bool {
	if e.hex == nil || a == nil {
		return false
	}
	// A namespaced PURL is a private Hex organization package. hex.pm's public
	// endpoint would return the public package of the same name, whose
	// retirements say nothing about the private one.
	if parsed, err := purl.NewParser().Parse(a.OriginalPURL); err == nil && parsed.Namespace() != "" {
		return false
	}
	return e.applyRegistryYanked(ctx, a, status, "hex", domain.RegistryHex, true,
		func(ctx context.Context, name, version string) (bool, string, string, bool, error) {
			r, err := e.hex.GetRetirement(ctx, name, version)
			if err != nil || r == nil {
				return false, "", "", err == nil, err
			}
			summary := "Release retired on hex.pm (" + r.Reason + ")"
			if m := strings.TrimSpace(r.Message); m != "" {
				summary += ": " + m
			}
			return true, summary, "https://hex.pm/packages/" + url.PathEscape(name) + "/" + url.PathEscape(version), true, nil
		},
		1.0, "eol: hex release retired")
}

// ecosystemsWithAuthoritativeRules enumerates PURL ecosystems for which an
// ecosystem-specific terminal rule already runs earlier in the rule chain.
// applyDepsDevDeprecated skips these ecosystems so deps.dev's aggregated signal
// never overrides an authoritative source.
//
// IMPORTANT: When adding a new ecosystem-specific authoritative rule, add the
// PURL ecosystem to this set so the deps.dev fallback yields to it.
var ecosystemsWithAuthoritativeRules = map[string]struct{}{
	"npm":       {}, // applyNpmStableDeprecation / applyNpmPURLDeprecation
	"nuget":     {}, // applyNuGetDeprecation
	"composer":  {}, // applyPackagistAbandoned
	"packagist": {}, // applyPackagistAbandoned (alias)
	"maven":     {}, // applyMavenRelocation
	"pypi":      {}, // applyPyPIClassifier / applyPyPIYanked
	"cargo":     {}, // applyCargoYanked
	"hex":       {}, // applyHexRetired
}

// applyDepsDevDeprecated is a fallback rule that promotes to EOL when deps.dev
// reports Version.IsDeprecated for ecosystems lacking an ecosystem-specific
// authoritative rule. Confidence is 0.95 (deps.dev aggregates from each
// registry's upstream metadata for ecosystems it hosts). Placed LAST in the
// rule chain so any ecosystem-specific rule short-circuits before this runs.
//
// Fires only when:
//  1. The ecosystem is NOT in ecosystemsWithAuthoritativeRules, AND
//  2. deps.dev hosts the ecosystem (links.BuildDepsDevVersionURL returns a non-empty URL).
//
// In effect this currently means Go modules and RubyGems (deps.dev hosts both
// without us having authoritative rules for them).
func (e *Evaluator) applyDepsDevDeprecated(_ context.Context, a *domain.Analysis, status *domain.EOLStatus) (done bool) {
	if status.State == domain.EOLEndOfLife || a == nil || a.Package == nil || a.Package.PURL == "" {
		return false
	}
	if a.ReleaseInfo == nil || a.ReleaseInfo.StableVersion == nil || a.ReleaseInfo.StableVersion.Version == "" || !a.ReleaseInfo.StableVersion.IsDeprecated {
		return false
	}
	pp := purl.NewParser()
	parsed, err := pp.Parse(a.Package.PURL)
	if err != nil {
		return false
	}
	eco := strings.ToLower(parsed.Ecosystem())
	if _, hasAuthRule := ecosystemsWithAuthoritativeRules[eco]; hasAuthRule {
		return false
	}
	ref := links.BuildDepsDevVersionURL(eco, parsed.Name(), a.ReleaseInfo.StableVersion.Version)
	if ref == "" {
		// deps.dev does not host this ecosystem; no useful evidence URL to emit.
		return false
	}
	status.State = domain.EOLEndOfLife
	status.Evidences = append(status.Evidences, domain.EOLEvidence{
		Source:     "deps.dev",
		Summary:    "Marked deprecated in deps.dev",
		Reference:  ref,
		Confidence: 0.95,
	})
	slog.Debug("eol: deps.dev deprecated fallback", "ecosystem", eco, "name", parsed.Name(), "version", a.ReleaseInfo.StableVersion.Version)
	return true
}

// EvaluateBatch computes EOL status for the given analyses keyed by input key.
// PyPI rules also record the publish time they observe on each analysis
// (Analysis.ObservePyPIPublishedAt).
func (e *Evaluator) EvaluateBatch(ctx context.Context, analyses map[string]*domain.Analysis) (map[string]domain.EOLStatus, error) {
	out := make(map[string]domain.EOLStatus, len(analyses))
	type job struct {
		key string
		a   *domain.Analysis
	}
	jobs := make(chan job, len(analyses))
	var mu sync.Mutex
	var wg sync.WaitGroup

	workers := e.maxWorkers
	if workers <= 0 || workers > len(analyses) {
		workers = len(analyses)
	}
	if workers == 0 {
		return out, nil
	}

	// Build rule chain each batch (lightweight) so feature flag toggles are honored.
	e.ensureRuleChain()

	worker := func() {
		defer wg.Done()
		for j := range jobs {
			status := domain.EOLStatus{State: domain.EOLNotEOL}
			for _, rule := range e.rules {
				if rule(ctx, j.key, j.a, &status) {
					break
				}
			}
			mu.Lock()
			out[j.key] = status
			mu.Unlock()
		}
	}
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go worker()
	}
	for k, a := range analyses {
		jobs <- job{key: k, a: a}
	}
	close(jobs)
	wg.Wait()
	return out, nil
}
