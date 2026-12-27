//go:build cgo

package treesitter

import (
	"slices"
	"strings"

	sitter "github.com/tree-sitter/go-tree-sitter"
	tree_sitter_python "github.com/tree-sitter/tree-sitter-python/bindings/go"
)

// registerPythonConfig registers the Python language configuration on the Analyzer.
func registerPythonConfig(a *Analyzer) {
	a.configs[langPython] = &langConfig{
		language: loadLanguage(tree_sitter_python.Language()),
		importQuery: strings.Join([]string{
			`(import_statement name: (dotted_name) @import)`,
			`(import_statement name: (aliased_import name: (dotted_name) @import))`,
			`(import_from_statement module_name: (dotted_name) @import)`,
		}, "\n"),
		callQuery: strings.Join([]string{
			`(attribute object: (identifier) @pkg attribute: (identifier) @attr)`,
			`(call function: (identifier) @func)`,
			// Bare decorator: @fixture (no parens, from-imported name used directly)
			`(decorator (identifier) @func)`,
		}, "\n"),
		stripQuotes: false,
		aliasFromPkg: func(importPath string) string {
			parts := strings.Split(importPath, ".")
			return parts[0]
		},
	}
}

// handlePythonImport handles matching Python imports.
// For from-imports (e.g., "from requests import get, post"), it also registers
// each imported name as an alias so that bare calls like get() are counted.
func (a *Analyzer) handlePythonImport(
	node *sitter.Node,
	src []byte,
	importPath string,
	importToPURL map[string][]string,
	aliasMap map[string][]string,
	cfg *langConfig,
) {
	// Resolve the module's PURLs via exact match, top-level name, or prefix matching.
	purls := a.resolvePythonPURLs(importPath, importToPURL)

	parent := node.Parent()
	if parent == nil {
		return
	}
	if len(purls) == 0 && parent.Kind() != "import_from_statement" {
		return
	}

	// Skip imports inside `if TYPE_CHECKING:` blocks — they are type-only and
	// never execute at runtime, so they should not count toward IBNC.
	if isPythonTypeCheckingImport(parent, src) {
		return
	}

	if parent.Kind() == "import_from_statement" {
		// For from-imports, register each imported name as an alias.
		// "from requests import get" does NOT bind "requests" in scope,
		// so we only register the individual imported names.
		purls = a.registerFromImportNames(node, src, importPath, purls, importToPURL, aliasMap)
		if len(purls) == 0 {
			return
		}
	}

	// Check if this import is inside a try/except ImportError block.
	// This is often a Python feature-detection pattern where the import itself
	// signals optional dependency detection. Record that fact like a Go blank
	// import, but still register the actual binding so later call-site counting
	// can attribute usage such as "cryptography.*" or "fernet()".
	if isPythonTryExceptImport(parent, src) {
		key := blankImportAlias + importPath
		aliasMap[key] = appendUniquePURLs(aliasMap[key], purls)
	}

	switch parent.Kind() {
	case "import_statement":
		// Regular import (e.g., "import requests") — register module name as alias.
		alias := cfg.aliasFromPkg(importPath)
		aliasMap[alias] = appendUniquePURLs(aliasMap[alias], purls)
	case "aliased_import":
		// Aliased import (e.g., "import requests as r") — the captured dotted_name's
		// parent is aliased_import. Register the explicit alias, not the module name.
		grandparent := parent.Parent()
		if grandparent != nil && grandparent.Kind() == "import_statement" {
			aliasNode := parent.ChildByFieldName("alias")
			if aliasNode != nil {
				key := aliasNode.Utf8Text(src)
				aliasMap[key] = appendUniquePURLs(aliasMap[key], purls)
			} else {
				// Fallback: no alias found, use module name.
				alias := cfg.aliasFromPkg(importPath)
				aliasMap[alias] = appendUniquePURLs(aliasMap[alias], purls)
			}
		}
	}
}

// isPythonTryExceptImport checks if a Python import-related node is inside the
// try body of a try/except block that catches ImportError or
// ModuleNotFoundError. This is a common feature-detection pattern where the
// import itself is the usage (checking if the package is installed).
//
// importStmt may be an import_statement, import_from_statement, aliased_import,
// or another import-related descendant node. src is the file source for
// reading node content.
func isPythonTryExceptImport(importStmt *sitter.Node, src []byte) bool {
	// Walk up from the import statement to find the nearest enclosing
	// try_statement while tracking the child path. Only imports contained in the
	// try_statement's body field should be treated as feature-detection imports;
	// imports in except/else/finally blocks are fallback or cleanup logic and
	// must not be classified as blank imports.
	child := importStmt
	current := importStmt.Parent()
	for depth := 0; current != nil && depth < maxAncestorWalkDepth; depth++ {
		if current.Kind() == "try_statement" {
			tryBody := current.ChildByFieldName("body")
			// The official binding returns a freshly allocated *Node from each
			// AST navigation call, so Go pointer equality cannot identify the
			// same underlying tree node. Compare by Id (the C-side TSNode
			// identifier) instead, which is stable across navigation calls.
			if tryBody == nil || tryBody.Id() != child.Id() {
				return false
			}
			return hasPythonImportErrorHandler(current, src)
		}
		child = current
		current = current.Parent()
	}
	return false
}

// hasPythonImportErrorHandler checks whether a try_statement has an except_clause
// that catches ImportError, ModuleNotFoundError, or is a bare except (no type).
func hasPythonImportErrorHandler(tryStmt *sitter.Node, src []byte) bool {
	for i := uint(0); i < tryStmt.ChildCount(); i++ {
		child := tryStmt.Child(i)
		if child.Kind() != "except_clause" {
			continue
		}

		// Check each child of the except_clause for exception type identifiers.
		// Exception types may appear as direct identifier children (single type)
		// or inside a tuple child (multiple types, e.g., "except (ImportError, ValueError)").
		hasExceptionType := false
		for j := uint(0); j < child.ChildCount(); j++ {
			gc := child.Child(j)
			switch gc.Kind() {
			case "identifier":
				hasExceptionType = true
				name := gc.Utf8Text(src)
				if name == "ImportError" || name == "ModuleNotFoundError" {
					return true
				}
			case "tuple":
				// except (ExcA, ExcB): — identifiers are inside the tuple node.
				for k := uint(0); k < gc.ChildCount(); k++ {
					tc := gc.Child(k)
					if tc.Kind() == "identifier" {
						hasExceptionType = true
						name := tc.Utf8Text(src)
						if name == "ImportError" || name == "ModuleNotFoundError" {
							return true
						}
					}
				}
			}
		}

		// Bare except (no exception type specified) catches everything
		// including ImportError.
		if !hasExceptionType {
			return true
		}
	}
	return false
}

// isPythonTypeCheckingImport checks if a Python import-related node is inside an
// `if TYPE_CHECKING:` or `if typing.TYPE_CHECKING:` block. Python's
// typing.TYPE_CHECKING constant is False at runtime, so imports guarded by it
// are type-only and never execute. These imports should not count toward IBNC.
//
// importStmt may be an import_statement, import_from_statement, or another
// import-related node. src is the file source for reading node content.
func isPythonTypeCheckingImport(importStmt *sitter.Node, src []byte) bool {
	// Walk up from the import statement through enclosing ancestors, tracking the
	// child path to ensure the import remains within an if body (consequence), not
	// an else/elif branch. Keep walking past non-TYPE_CHECKING if-statements so
	// nested imports inside a TYPE_CHECKING block are still detected.
	child := importStmt
	current := importStmt.Parent()
	for depth := 0; current != nil && depth < maxAncestorWalkDepth; depth++ {
		if current.Kind() == "if_statement" || current.Kind() == "elif_clause" {
			// Only consider if/elif nodes whose consequence directly contains the
			// current child path. If this node is reached through an else path,
			// continue walking upward without matching. Use Id-based comparison
			// because the official binding allocates a fresh *Node per call.
			body := current.ChildByFieldName("consequence")
			if body != nil && body.Id() == child.Id() && isTypeCheckingCondition(current, src) {
				return true
			}
		}
		child = current
		current = current.Parent()
	}
	return false
}

// isTypeCheckingCondition checks if an if_statement or elif_clause's condition is
// `TYPE_CHECKING` (bare identifier) or `typing.TYPE_CHECKING` (attribute access).
func isTypeCheckingCondition(ifStmt *sitter.Node, src []byte) bool {
	cond := ifStmt.ChildByFieldName("condition")
	if cond == nil {
		return false
	}

	switch cond.Kind() {
	case "identifier":
		// `if TYPE_CHECKING:`
		return cond.Utf8Text(src) == "TYPE_CHECKING"
	case "attribute":
		// `if typing.TYPE_CHECKING:`
		obj := cond.ChildByFieldName("object")
		attr := cond.ChildByFieldName("attribute")
		if obj != nil && attr != nil {
			return obj.Utf8Text(src) == "typing" && attr.Utf8Text(src) == "TYPE_CHECKING"
		}
	}
	return false
}

// resolvePythonPURLs resolves a Python import path to its PURLs.
// Matching is case-insensitive because importToPURL keys are already lowercased.
// Multiple PURLs can be returned when different versions of the same library are present.
func (a *Analyzer) resolvePythonPURLs(
	importPath string,
	importToPURL map[string][]string,
) []string {
	lowerPath := strings.ToLower(importPath)

	// Try exact match first.
	if purls, ok := importToPURL[lowerPath]; ok {
		return purls
	}

	// Try top-level module name.
	topLevel := strings.Split(lowerPath, ".")[0]
	if purls, ok := importToPURL[topLevel]; ok {
		return purls
	}

	// Try prefix matching — pick the longest matching prefix to handle
	// overlapping package names (e.g., prefer "google.cloud" over "google").
	bestIP := ""
	var bestPURLs []string
	for ip, purls := range importToPURL {
		if (lowerPath == ip || strings.HasPrefix(lowerPath, ip+".")) && len(ip) > len(bestIP) {
			bestIP = ip
			bestPURLs = purls
		}
	}
	return bestPURLs
}

// fromImportKey is the import path that matches only "from pkg import name".
func fromImportKey(pkg, name string) string {
	return pkg + ":" + name
}

// registerFromImportNames registers imported names from "from x import y, z" statements.
// The node must be a dotted_name captured from the module_name field of an import_from_statement.
// Each name is credited to purls, the PURLs of x, and to the PURLs that have
// fromImportKey(x, y). It returns every PURL credited.
func (a *Analyzer) registerFromImportNames(
	node *sitter.Node,
	src []byte,
	importPath string,
	purls []string,
	importToPURL map[string][]string,
	aliasMap map[string][]string,
) []string {
	parent := node.Parent()
	if parent == nil || parent.Kind() != "import_from_statement" {
		return purls
	}

	credited := slices.Clone(purls)
	register := func(name, alias string) {
		submodule := importToPURL[strings.ToLower(fromImportKey(importPath, name))]
		if len(purls)+len(submodule) == 0 {
			return
		}
		aliasMap[alias] = appendUniquePURLs(appendUniquePURLs(aliasMap[alias], purls), submodule)
		credited = appendUniquePURLs(credited, submodule)
	}

	for i := uint(0); i < parent.ChildCount(); i++ {
		child := parent.Child(i)
		switch child.Kind() {
		case "dotted_name":
			// Only process named imports (field "name"), not the module_name field.
			if parent.FieldNameForChild(uint32(i)) != "name" {
				continue
			}
			// from x import y → register "y" -> purls
			name := child.Utf8Text(src)
			register(name, name)
		case "aliased_import":
			// from x import y as z → register "z" -> purls
			nameNode, aliasNode := child.ChildByFieldName("name"), child.ChildByFieldName("alias")
			if nameNode != nil && aliasNode != nil {
				register(nameNode.Utf8Text(src), aliasNode.Utf8Text(src))
			}
		case "wildcard_import":
			// from x import * — cannot track individual names.
			// Register a unique sentinel per PURL so ImportFileCount is correct,
			// but bare calls will be undercounted.
			for _, purl := range purls {
				key := wildcardImportAlias + purl
				aliasMap[key] = appendUniquePURLs(aliasMap[key], []string{purl})
			}
		}
	}
	return credited
}
