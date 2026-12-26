//go:build cgo

// Package treesitter implements source code coupling analysis using tree-sitter.
package treesitter

import (
	"context"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"unsafe"

	domaindiet "github.com/future-architect/uzomuzo-oss/internal/domain/diet"
	sitter "github.com/tree-sitter/go-tree-sitter"
)

// loadLanguage wraps a grammar package's `Language() unsafe.Pointer` call
// in `sitter.NewLanguage`, producing a *sitter.Language usable by Parser/Query.
// Centralized here so each lang_*.go file can call it without repeating the
// `sitter.NewLanguage(...)` import.
func loadLanguage(ptr unsafe.Pointer) *sitter.Language {
	return sitter.NewLanguage(ptr)
}

// skipDirs contains directory names that should be skipped during walking.
var skipDirs = map[string]bool{
	"vendor":       true,
	"node_modules": true,
	".git":         true,
	"testdata":     true,
	"__pycache__":  true,
}

// buildOutputManifests maps each directory name that build tools use for
// their output to the manifests of the tools that write there. Such a
// directory is skipped only when its parent holds one of those manifests (see
// isBuildOutputDir), because the same names are also real package names:
// Go internal/build, Java com/example/build, Python src/build (#546). A
// manifest only marks the directories its own tool writes: Cargo and sbt
// write target/, so a build/ next to Cargo.toml is still read. go.mod is not
// listed: Go build output (binaries, goreleaser dist/) contains no .go source,
// so reading it adds no imports, while a build/ directory next to go.mod
// usually holds hand-written code or scripts.
var buildOutputManifests = map[string][]string{
	"build": {
		"package.json",
		"build.gradle", "build.gradle.kts", "settings.gradle", "settings.gradle.kts",
		"build.xml",
		"pyproject.toml", "setup.py", "setup.cfg",
	},
	"dist": {
		"package.json",
		"build.xml",
		"pyproject.toml", "setup.py", "setup.cfg",
	},
	"target": {
		"pom.xml",
		"Cargo.toml",
		"build.sbt",
	},
}

// largeFileBytes is the size above which a file is not fully parsed.
// largeFilePrefixBytes is how much of such a file is still parsed for imports,
// so that a large generated file (e.g. a .pb.go) that is the only importer of a
// dependency does not make that dependency look unused (#546). Imports sit at
// the top of the file in Go and Java and usually in Python and JS/TS.
const (
	largeFileBytes       = 1 << 20
	largeFilePrefixBytes = 64 << 10
)

// langID identifies a programming language for parsing.
type langID int

const (
	langGo langID = iota
	langPython
	langJavaScript
	langTypeScript
	langTSX
	langJava
)

// dotImportAlias is a sentinel alias for Go dot imports (import . "pkg").
// Dot-imported symbols are called without a package prefix, so selector_expression
// queries cannot track them. We mark them as "used but uncountable."
const dotImportAlias = "\x00dot"

// blankImportAlias is a sentinel alias for imports whose use the call-site
// queries cannot follow: side-effect imports (Go: import _ "pkg", JS: import 'x'),
// inline require() and dynamic import(), re-exports, and Python
// feature-detection imports. A file with no counted call counts as one.
const blankImportAlias = "\x00blank"

// wildcardImportAlias is a sentinel alias for wildcard imports (Python: from x import *,
// Java: import com.example.*). Wildcard-imported symbols are called without a package
// prefix, so bare identifier queries cannot attribute them. We mark them as "used but
// uncountable."
const wildcardImportAlias = "\x00wildcard"

// langConfig holds the tree-sitter language and query patterns.
//
// Must not be copied: compileOnce carries a sync.Once. Configs are always held
// and passed as pointers via Analyzer.configs.
type langConfig struct {
	language       *sitter.Language
	importQuery    string
	callQuery      string
	namesQuery     string // Go only; see goNamesQuery
	compileOnce    sync.Once
	compiledImport *sitter.Query // nil until ensureCompiled runs
	compiledCall   *sitter.Query // nil until ensureCompiled runs
	compiledNames  *sitter.Query // nil until ensureCompiled runs, or when namesQuery is empty
	stripQuotes    bool
	aliasFromPkg   func(importPath string) string
}

// ensureCompiled compiles this language's queries on first use.
//
// Why not compile eagerly in NewAnalyzer: compiling all six languages costs
// ~190ms, and a repository written in one language needs exactly one of them.
// The cost is paid per analyzer construction, which uzomuzo-diet does once per
// invocation before reading any file.
//
// Safe under the worker pool: several workers may reach the same language
// simultaneously, and sync.Once serializes exactly one compilation.
func (cfg *langConfig) ensureCompiled() {
	cfg.compileOnce.Do(func() { compileQueries(cfg) })
}

// Analyzer implements SourceAnalyzer using tree-sitter for multi-language parsing.
type Analyzer struct {
	configs map[langID]*langConfig
}

// compileQueries compiles the import and call queries for a langConfig, and
// the names query when namesQuery is set (Go only). Call this after setting
// importQuery, callQuery and namesQuery.
//
// Argument order in tree_sitter.NewQuery is (language, source string) — the
// inverse of smacker/go-tree-sitter, which took ([]byte, language). Source is
// also string (not []byte). The error type is *QueryError, which implements
// the error interface; slog renders it via its Error() method automatically.
func compileQueries(cfg *langConfig) {
	q, qErr := sitter.NewQuery(cfg.language, cfg.importQuery)
	if qErr != nil {
		slog.Warn("failed to compile import query", "error", qErr)
	}
	cfg.compiledImport = q

	q2, qErr2 := sitter.NewQuery(cfg.language, cfg.callQuery)
	if qErr2 != nil {
		slog.Warn("failed to compile call query", "error", qErr2)
	}
	cfg.compiledCall = q2

	if cfg.namesQuery != "" {
		q3, qErr3 := sitter.NewQuery(cfg.language, cfg.namesQuery)
		if qErr3 != nil {
			slog.Warn("failed to compile names query", "error", qErr3)
		}
		cfg.compiledNames = q3
	}
}

// Close releases the C-side resources held by compiled queries. Callers must
// invoke Close when the Analyzer is no longer needed; the official
// tree-sitter Go bindings do not use runtime finalizers due to known CGO
// interactions, so explicit cleanup is required. Multiple calls are safe.
//
// Close is idempotent: a nil compiledImport, compiledCall or compiledNames
// (compilation failure, a language never used, or no names query) is treated
// as already-released, and calling Close twice is safe because each compiled
// query is set to nil after release.
//
// Close must NOT be called concurrently with AnalyzeCoupling; the Analyzer
// holds no internal mutex. After Close returns, subsequent AnalyzeCoupling
// calls will not panic but return a nil result because every per-language
// query is nil-guarded by the extractImports/countCallSites entry checks.
func (a *Analyzer) Close() {
	for _, cfg := range a.configs {
		// Retire the compile latch without compiling. Without this, a language
		// never used before Close would still have an unfired Once, and a later
		// AnalyzeCoupling would compile fresh queries and return real results —
		// contradicting the nil-result contract stated above.
		cfg.compileOnce.Do(func() {})

		if cfg.compiledImport != nil {
			cfg.compiledImport.Close()
			cfg.compiledImport = nil
		}
		if cfg.compiledCall != nil {
			cfg.compiledCall.Close()
			cfg.compiledCall = nil
		}
		if cfg.compiledNames != nil {
			cfg.compiledNames.Close()
			cfg.compiledNames = nil
		}
	}
}

// NewAnalyzer creates a new tree-sitter based Analyzer.
func NewAnalyzer() *Analyzer {
	a := &Analyzer{
		configs: make(map[langID]*langConfig),
	}

	registerGoConfig(a)
	registerPythonConfig(a)
	registerJavaScriptConfig(a)
	registerTypeScriptConfig(a)
	registerTSXConfig(a)
	registerJavaConfig(a)

	return a
}

// extToLang maps file extensions to language IDs.
func extToLang(ext string) (langID, bool) {
	switch ext {
	case ".go":
		return langGo, true
	case ".py":
		return langPython, true
	case ".js", ".jsx", ".mjs", ".cjs":
		return langJavaScript, true
	case ".ts", ".mts", ".cts":
		return langTypeScript, true
	case ".tsx":
		return langTSX, true
	case ".java":
		return langJava, true
	default:
		return 0, false
	}
}

// AnalyzeCoupling walks sourceRoot, parses source files, and returns coupling analysis per PURL.
//
// The walk only collects paths; parsing runs across a worker pool. Tree-sitter
// parsing is CGO-bound and independent per file, so a single-threaded walk left
// every core but one idle. Each worker owns its parser — SetLanguage mutates it —
// and its own accumulator map, merged once after the pool drains. The compiled
// queries are shared rather than duplicated per worker because a *sitter.Query is
// never written after NewQuery; all mutable match state lives in the per-file
// QueryCursor.
//
// Why the result stays deterministic even though completion order is not: every
// accumulator field is order-independent (two set unions, two counter sums, three
// OR-ed flags), and buildCouplingResults sorts the slices it emits. The one
// state workers share besides the queries, the Go directory index used to
// infer package names, is built from a directory's files alone, whichever
// worker builds it.
func (a *Analyzer) AnalyzeCoupling(
	ctx context.Context,
	sourceRoot string,
	importPaths map[string][]string,
) (map[string]*domaindiet.CouplingAnalysis, error) {
	return a.analyzeCoupling(ctx, sourceRoot, importPaths, func(string) bool { return true })
}

// AnalyzePythonModuleCoupling is AnalyzeCoupling for Python files only. modules
// maps PURL to dotted module names; "a.b" also matches "from a import b".
func (a *Analyzer) AnalyzePythonModuleCoupling(
	ctx context.Context,
	sourceRoot string,
	modules map[string][]string,
) (map[string]*domaindiet.CouplingAnalysis, error) {
	importPaths := make(map[string][]string, len(modules))
	for purl, names := range modules {
		for _, name := range names {
			importPaths[purl] = append(importPaths[purl], name)
			if i := strings.LastIndexByte(name, '.'); i >= 0 {
				importPaths[purl] = append(importPaths[purl], fromImportKey(name[:i], name[i+1:]))
			}
		}
	}
	return a.analyzeCoupling(ctx, sourceRoot, importPaths, onlyLang(langPython))
}

// AnalyzeJavaPackageCoupling is AnalyzeCoupling for Java files only. packages
// maps PURL to package or class names. A class name "a.B" also matches
// "import a.*", because that import can be how B is used.
// "import lombok.*", a one-word package, is matched only here.
func (a *Analyzer) AnalyzeJavaPackageCoupling(
	ctx context.Context,
	sourceRoot string,
	packages map[string][]string,
) (map[string]*domaindiet.CouplingAnalysis, error) {
	importPaths := make(map[string][]string, len(packages))
	for purl, names := range packages {
		for _, name := range names {
			importPaths[purl] = append(importPaths[purl], name)
			if i := strings.LastIndexByte(name, '.'); i < 0 {
				importPaths[purl] = append(importPaths[purl], javaWildcardKey(name))
			} else if isJavaClassName(name[i+1:]) {
				importPaths[purl] = append(importPaths[purl], javaWildcardKey(name[:i]))
			}
		}
	}
	return a.analyzeCoupling(ctx, sourceRoot, importPaths, onlyLang(langJava))
}

// onlyLang returns a file filter that accepts source files of one language.
func onlyLang(want langID) func(path string) bool {
	return func(path string) bool {
		lid, ok := extToLang(filepath.Ext(path))
		return ok && lid == want
	}
}

// analyzeCoupling implements AnalyzeCoupling for the files that include accepts.
func (a *Analyzer) analyzeCoupling(
	ctx context.Context,
	sourceRoot string,
	importPaths map[string][]string,
	include func(path string) bool,
) (map[string]*domaindiet.CouplingAnalysis, error) {
	importToPURL := buildImportToPURL(importPaths)
	goDirs := newGoDirIndex(ctx, a.configs[langGo])

	type fileJob struct{ path, relPath string }
	var jobs []fileJob

	err := filepath.WalkDir(sourceRoot, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil // skip unreadable entries
		}

		if d.IsDir() {
			if skipDirs[d.Name()] {
				return filepath.SkipDir
			}
			if path != sourceRoot && isBuildOutputDir(path) {
				return filepath.SkipDir
			}
			return nil
		}

		if ctx.Err() != nil {
			return ctx.Err()
		}

		if !include(path) {
			return nil
		}

		relPath, _ := filepath.Rel(sourceRoot, path)
		if relPath == "" {
			relPath = path
		}

		jobs = append(jobs, fileJob{path: path, relPath: relPath})

		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("walking source tree: %w", err)
	}

	if len(jobs) == 0 {
		return nil, nil
	}

	workers := min(runtime.GOMAXPROCS(0), len(jobs))

	partials := make([]map[string]*accumulator, workers)
	jobCh := make(chan fileJob)
	var wg sync.WaitGroup

	for w := range workers {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			parser := sitter.NewParser()
			defer parser.Close()
			local := make(map[string]*accumulator)
			for j := range jobCh {
				a.analyzeFile(j.path, j.relPath, parser, importToPURL, goDirs, local)
			}
			partials[idx] = local
		}(w)
	}

dispatch:
	for _, j := range jobs {
		select {
		case <-ctx.Done():
			break dispatch
		case jobCh <- j:
		}
	}
	close(jobCh)
	wg.Wait()

	if err := ctx.Err(); err != nil {
		return nil, fmt.Errorf("analyzing source files: %w", err)
	}

	accum := mergeAccumulators(partials)

	// No coupling data collected — return nil so callers treat coupling as unavailable
	// rather than misclassifying every dependency as unused.
	if len(accum) == 0 {
		return nil, nil
	}

	return buildCouplingResults(accum), nil
}

// mergeAccumulators folds the per-worker accumulator maps into one.
//
// Every field is order-independent — set union, counter sum, flag OR — so the
// merged result does not depend on which worker happened to see which file.
// The first accumulator for a PURL is adopted by reference and mutated in place;
// the partial maps are not read after merging.
func mergeAccumulators(partials []map[string]*accumulator) map[string]*accumulator {
	merged := make(map[string]*accumulator)
	for _, part := range partials {
		for purl, src := range part {
			dst, ok := merged[purl]
			if !ok {
				merged[purl] = src
				continue
			}
			for f := range src.importFiles {
				dst.importFiles[f] = true
			}
			for s := range src.symbols {
				dst.symbols[s] = true
			}
			dst.callSites += src.callSites
			dst.placeholderCalls += src.placeholderCalls
			dst.hasDotImport = dst.hasDotImport || src.hasDotImport
			dst.hasBlankImport = dst.hasBlankImport || src.hasBlankImport
			dst.hasWildcardImport = dst.hasWildcardImport || src.hasWildcardImport
		}
	}
	return merged
}

// buildImportToPURL builds the reverse map from import path to []PURL.
// Keys are lowercased because PURL namespace is case-insensitive (PURL spec)
// while Go import paths are case-sensitive. SBOM generators may produce
// lowercased PURLs (e.g., "github.com/masterminds/semver") for imports that
// use mixed case (e.g., "github.com/Masterminds/semver").
//
// Multiple PURLs can map to the same import path (e.g., two versions of gson).
// We store all of them so coupling data is attributed to every matching PURL
// rather than silently dropping all but the last-written entry.
func buildImportToPURL(importPaths map[string][]string) map[string][]string {
	importToPURL := make(map[string][]string, len(importPaths))
	for purl, paths := range importPaths {
		for _, p := range paths {
			key := strings.ToLower(p)
			importToPURL[key] = append(importToPURL[key], purl)
		}
	}
	// Sort and deduplicate each PURL slice for deterministic behavior when iterating.
	for key, purls := range importToPURL {
		slices.Sort(purls)
		importToPURL[key] = slices.Compact(purls)
	}
	return importToPURL
}

// analyzeFile parses a single source file and updates the coupling accumulators.
// It handles size gating, language detection, parsing, import extraction, and
// call-site counting. The cursor and tree are created and closed within this
// function to avoid accumulation across the WalkDir loop.
func (a *Analyzer) analyzeFile(
	path, relPath string,
	parser *sitter.Parser,
	importToPURL map[string][]string,
	goDirs *goDirIndex,
	accum map[string]*accumulator,
) {
	info, err := os.Stat(path)
	if err != nil {
		return // skip
	}
	importsOnly := info.Size() > largeFileBytes

	ext := filepath.Ext(path)
	lid, ok := extToLang(ext)
	isSFC := ext == ".vue" || ext == ".svelte"
	if !ok && !isSFC {
		return
	}

	var src []byte
	if importsOnly {
		slog.Debug("large_file_imports_only", "path", path, "size", info.Size(), "prefix_bytes", largeFilePrefixBytes)
		src, err = readPrefix(path, largeFilePrefixBytes)
	} else {
		src, err = os.ReadFile(path)
	}
	if err != nil {
		slog.Debug("failed to read file", "path", path, "error", err)
		return
	}
	if isSFC {
		src, lid, ok = scriptContents(src, ext == ".vue")
		if !ok {
			return
		}
	}
	cfg, ok := a.configs[lid]
	if !ok {
		return
	}
	cfg.ensureCompiled()

	if err := parser.SetLanguage(cfg.language); err != nil {
		slog.Debug("failed to set language", "path", path, "lang", lid, "error", err)
		return
	}
	// Parse returns *Tree directly (no error). A nil tree indicates parse
	// failure; we skip the file. The official binding's ParseCtx is
	// deprecated and will be removed in v0.26 — file-level context
	// cancellation is already enforced by the ctx.Err() guard at the top
	// of the WalkDir callback, and per-file parsing is bounded (large files
	// are cut to largeFilePrefixBytes), so dropping mid-parse cancellation
	// here is safe.
	tree := parser.Parse(src, nil)
	if tree == nil {
		slog.Debug("failed to parse file", "path", path, "lang", lid)
		return
	}

	root := tree.RootNode()
	cursor := sitter.NewQueryCursor()

	// Phase 1: Extract imports and build alias->PURL map for this file.
	var goNames map[string]string
	if lid == langGo && !importsOnly {
		goNames = inferGoNames(root, src, path, importToPURL, goDirs, cursor)
	}
	exportNames := make(map[boundAlias]string)
	fileAliases := a.extractImports(cfg, root, src, importToPURL, goNames, exportNames, lid, cursor)

	// Record import files. uncounted holds, for each PURL this file imports in a
	// way the call-site queries cannot follow, its call count before this file.
	uncounted := make(map[string]int)
	for alias, purls := range fileAliases {
		for _, purl := range purls {
			acc, ok := accum[purl]
			if !ok {
				acc = &accumulator{
					importFiles: make(map[string]bool),
					symbols:     make(map[string]bool),
				}
				accum[purl] = acc
			}
			if !acc.importFiles[relPath] {
				acc.importFiles[relPath] = true
			}
			if strings.HasPrefix(alias, dotImportAlias) {
				acc.hasDotImport = true
				uncounted[purl] = acc.callSites
			}
			if strings.HasPrefix(alias, blankImportAlias) {
				acc.hasBlankImport = true
				uncounted[purl] = acc.callSites
			}
			if strings.HasPrefix(alias, wildcardImportAlias) {
				acc.hasWildcardImport = true
			}
		}
	}

	// Phase 2: Count call sites using alias->PURL mapping. A large file is cut
	// at largeFilePrefixBytes, so its calls are not counted.
	if !importsOnly {
		a.countCallSites(cfg, root, src, fileAliases, exportNames, accum, cursor)
	}

	// Count one call for each such PURL that got none from this file. Per file,
	// not per project: otherwise a dependency used this way in many files looks
	// used once, and a single counted call elsewhere hides all of them (#550).
	for purl, before := range uncounted {
		if acc := accum[purl]; acc.callSites == before {
			acc.callSites++
			acc.placeholderCalls++
		}
	}

	// Close immediately — defer in WalkDir callback accumulates across all files.
	cursor.Close()
	tree.Close()
}

// buildCouplingResults converts coupling accumulators to the CouplingAnalysis result map.
func buildCouplingResults(accum map[string]*accumulator) map[string]*domaindiet.CouplingAnalysis {
	results := make(map[string]*domaindiet.CouplingAnalysis, len(accum))
	for purl, acc := range accum {
		files := make([]string, 0, len(acc.importFiles))
		for f := range acc.importFiles {
			files = append(files, f)
		}
		slices.Sort(files)

		symbols := make([]string, 0, len(acc.symbols))
		for s := range acc.symbols {
			symbols = append(symbols, s)
		}
		slices.Sort(symbols)

		results[purl] = &domaindiet.CouplingAnalysis{
			ImportFileCount:   len(acc.importFiles),
			CallSiteCount:     acc.callSites,
			APIBreadth:        len(acc.symbols),
			ImportFiles:       files,
			Symbols:           symbols,
			IsUnused:          len(acc.importFiles) == 0,
			HasBlankImport:    acc.hasBlankImport,
			HasDotImport:      acc.hasDotImport,
			HasWildcardImport: acc.hasWildcardImport,

			PlaceholderCallCount: acc.placeholderCalls,
		}
	}
	return results
}

// boundAlias identifies a local name bound to a dependency in one file.
type boundAlias struct {
	alias, purl string
}

// extractImports finds import statements in the AST and returns alias->[]PURL mapping.
// Multiple PURLs per alias can occur when two versions of the same library are present.
// For names bound by an awaited import(), it records in exportNames the name the
// package gives the member when the binding holds one rather than the whole module.
//
// The official binding exposes query results via the iterator returned from
// QueryCursor.Matches. Matches.Next() applies text predicates (e.g.,
// `#eq? @func "require"`) internally and returns nil at end-of-stream, so an
// explicit FilterPredicates call is not needed — only matches that satisfy
// every predicate are surfaced. QueryCapture.Node is a value (not *Node) in
// the official API; helper functions still accept *sitter.Node, so we take the
// capture's address per iteration.
func (a *Analyzer) extractImports(
	cfg *langConfig,
	root *sitter.Node,
	src []byte,
	importToPURL map[string][]string,
	goNames map[string]string,
	exportNames map[boundAlias]string,
	lid langID,
	cursor *sitter.QueryCursor,
) map[string][]string {
	aliasMap := make(map[string][]string) // alias -> []PURL

	query := cfg.compiledImport
	if query == nil {
		slog.Debug("import query not compiled")
		return aliasMap
	}
	// CaptureNames returns the query's pre-built capture-name slice (cached
	// by the official binding); hoist once outside the match loop so
	// per-match access is a plain slice index.
	names := query.CaptureNames()

	matches := cursor.Matches(query, root, src)
	for {
		match := matches.Next()
		if match == nil {
			break
		}
		for _, capture := range match.Captures {
			// Only process @import captures; skip auxiliary captures like @func.
			if int(capture.Index) >= len(names) || names[capture.Index] != "import" {
				continue
			}
			node := &capture.Node
			value := node.Utf8Text(src)

			if cfg.stripQuotes {
				value = strings.Trim(value, `"'`+"`")
			}

			if value == "" {
				continue
			}

			// For Go, check for explicit alias.
			if lid == langGo {
				a.handleGoImport(node, src, value, importToPURL, goNames, aliasMap)
				continue
			}

			// For Python: match against top-level module or full dotted name.
			if lid == langPython {
				a.handlePythonImport(node, src, value, importToPURL, aliasMap, cfg)
				continue
			}

			// For Java: match as prefix of the full import path.
			if lid == langJava {
				a.handleJavaImport(node, value, importToPURL, aliasMap)
				continue
			}

			// Skip TypeScript `import type` statements (no runtime coupling).
			if lid == langTypeScript || lid == langTSX {
				if isTypeOnlyImport(node) {
					continue
				}
			}
			// For JS/TS: exact match or subpath prefix match (e.g., "lodash/fp" → "lodash").
			a.handleJSImport(node, src, value, importToPURL, aliasMap, exportNames, cfg)
		}
	}

	return aliasMap
}

// maxAncestorWalkDepth limits how far ancestor-walking functions (e.g.,
// findAncestorVariableDeclarator, isPythonTryExceptImport,
// isPythonTypeCheckingImport) traverse the AST.
// Prevents false matches against distant, unrelated ancestors in pathological
// nesting.
const maxAncestorWalkDepth = 5

// callSiteCaptureNames lists the tree-sitter capture names used for call-site
// counting across all language configs. Captures not in this set (e.g., @decorator,
// @metaKey used only for predicate filtering) are excluded from counting logic.
var callSiteCaptureNames = map[string]bool{
	"func":   true, // JS/TS/Python/Java: bare function or constructor call
	"obj":    true, // JS: member_expression object
	"prop":   true, // JS: member_expression property
	"pkg":    true, // Go/Python: package or module identifier
	"attr":   true, // Python: attribute access
	"field":  true, // Go/Java: field or member access
	"method": true, // Java: method invocation or reference
}

// countCallSites counts selector/member expressions matching known aliases.
//
// Uses the same iterator pattern as extractImports: Matches.Next() returns
// only matches whose text predicates are satisfied, so we can iterate
// captures directly without invoking FilterPredicates explicitly.
func (a *Analyzer) countCallSites(
	cfg *langConfig,
	root *sitter.Node,
	src []byte,
	aliasMap map[string][]string,
	exportNames map[boundAlias]string,
	accum map[string]*accumulator,
	cursor *sitter.QueryCursor,
) {
	if len(aliasMap) == 0 {
		return
	}

	query := cfg.compiledCall
	if query == nil {
		slog.Debug("call query not compiled")
		return
	}
	names := query.CaptureNames()

	matches := cursor.Matches(query, root, src)
	for {
		match := matches.Next()
		if match == nil {
			break
		}

		// Extract only the captures relevant to call-site counting, skipping
		// auxiliary captures used solely for predicate filtering (e.g., @decorator, @metaKey).
		// Use a fixed array to avoid per-match heap allocation.
		var relevant [2]sitter.QueryCapture
		nRelevant := 0
		for _, c := range match.Captures {
			if int(c.Index) >= len(names) {
				continue
			}
			if callSiteCaptureNames[names[c.Index]] {
				if nRelevant < len(relevant) {
					relevant[nRelevant] = c
				}
				nRelevant++
			}
		}

		if nRelevant >= 2 {
			// Two-capture match: pkg.field pattern (e.g., requests.get)
			pkg := relevant[0].Node.Utf8Text(src)
			field := relevant[1].Node.Utf8Text(src)

			purls, ok := aliasMap[pkg]
			if !ok {
				continue
			}
			for _, purl := range purls {
				acc := accum[purl]
				if acc == nil {
					continue
				}
				acc.callSites++
				acc.symbols[field] = true
			}
		} else if nRelevant == 1 {
			// Single-capture match: bare identifier call (e.g., get() from "from x import get")
			funcName := relevant[0].Node.Utf8Text(src)

			purls, ok := aliasMap[funcName]
			if !ok {
				continue
			}
			for _, purl := range purls {
				acc := accum[purl]
				if acc == nil {
					continue
				}
				acc.callSites++
				symbol := funcName
				if exported, ok := exportNames[boundAlias{funcName, purl}]; ok {
					symbol = exported
				}
				acc.symbols[symbol] = true
			}
		}
	}
}

// appendUniquePURLs appends PURLs to existing, skipping duplicates.
func appendUniquePURLs(existing, newPURLs []string) []string {
	for _, p := range newPURLs {
		if !slices.Contains(existing, p) {
			existing = append(existing, p)
		}
	}
	return existing
}

// accumulator is used internally; re-declared here for the countCallSites method receiver.
type accumulator struct {
	importFiles       map[string]bool
	callSites         int
	placeholderCalls  int // part of callSites; see CouplingAnalysis.PlaceholderCallCount
	symbols           map[string]bool
	hasDotImport      bool // true if any file uses dot import for this PURL
	hasBlankImport    bool // true if any file uses blank import for this PURL
	hasWildcardImport bool // true if any file uses wildcard import for this PURL
}

// isBuildOutputDir reports whether dir is a build output directory: its name
// is in buildOutputManifests and its parent contains a manifest file of a tool
// that writes there.
func isBuildOutputDir(dir string) bool {
	parent := filepath.Dir(dir)
	for _, m := range buildOutputManifests[filepath.Base(dir)] {
		if fi, err := os.Stat(filepath.Join(parent, m)); err == nil && fi.Mode().IsRegular() {
			return true
		}
	}
	return false
}

// readPrefix reads at most n bytes from the start of the file at path.
func readPrefix(path string, n int64) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("read file prefix: %w", err)
	}
	defer func() { _ = f.Close() }() // read-only handle; a close error loses no data
	b, err := io.ReadAll(io.LimitReader(f, n))
	if err != nil {
		return nil, fmt.Errorf("read file prefix: %w", err)
	}
	return b, nil
}
