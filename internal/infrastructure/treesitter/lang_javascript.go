//go:build cgo

package treesitter

import (
	"slices"
	"strings"

	sitter "github.com/tree-sitter/go-tree-sitter"
	tree_sitter_javascript "github.com/tree-sitter/tree-sitter-javascript/bindings/go"
	tree_sitter_typescript "github.com/tree-sitter/tree-sitter-typescript/bindings/go"
)

// registerJavaScriptConfig registers the JavaScript language configuration on the Analyzer.
func registerJavaScriptConfig(a *Analyzer) {
	a.configs[langJavaScript] = newJSLikeConfig(loadLanguage(tree_sitter_javascript.Language()), true, false)
}

// registerTypeScriptConfig registers the TypeScript language configuration on the Analyzer.
// The official tree-sitter-typescript package exports two grammars from one
// module: LanguageTypescript and LanguageTSX, so each registrar selects the
// matching binding.
func registerTypeScriptConfig(a *Analyzer) {
	a.configs[langTypeScript] = newJSLikeConfig(loadLanguage(tree_sitter_typescript.LanguageTypescript()), false, true)
}

// registerTSXConfig registers the TSX language configuration on the Analyzer.
func registerTSXConfig(a *Analyzer) {
	a.configs[langTSX] = newJSLikeConfig(loadLanguage(tree_sitter_typescript.LanguageTSX()), true, true)
}

// newJSLikeConfig creates a langConfig for JS-family languages (JS, TS, TSX).
// When includeJSX is true, the call query also matches JSX element syntax
// (e.g., <Camera /> and <Icon size={24}>) so that component usage is counted
// as call sites. Pass true for languages whose grammar supports JSX nodes
// (JavaScript and TSX). TypeScript-only import patterns are added only for
// TypeScript and TSX; the JavaScript grammar does not define those nodes.
func newJSLikeConfig(lang *sitter.Language, includeJSX, isTypeScript bool) *langConfig {
	importPatterns := []string{
		`(import_statement source: (string) @import)`,
		`(call_expression function: (identifier) @func (#eq? @func "require") arguments: (arguments (string) @import))`,
		// A ${} part makes the module path known only at runtime; do not guess a package from a partly fixed path.
		// Match only a template with a single fixed fragment.
		`(call_expression function: (identifier) @func (#eq? @func "require") arguments: (arguments (template_string . (string_fragment) .) @import))`,
		// require.resolve('pkg') needs the package installed, though it only returns a path.
		`(call_expression function: (member_expression object: (identifier) @resolver (#eq? @resolver "require") property: (property_identifier) @method (#eq? @method "resolve")) arguments: (arguments [(string) (template_string . (string_fragment) .)] @import))`,
		// Re-exports: export { foo } from "pkg", export * from "pkg"
		`(export_statement source: (string) @import)`,
		// Dynamic import(): const mod = await import("pkg")
		`(call_expression function: (import) arguments: (arguments (string) @import))`,
	}
	if isTypeScript {
		importPatterns = append(importPatterns, `(import_require_clause source: (string) @import)`)
	}
	importQ := strings.Join(importPatterns, "\n")
	callPatterns := []string{
		`(member_expression object: (identifier) @obj property: (property_identifier) @prop)`,
		// obj.alias.method() — nested member access where a qualified alias such as
		// `obj.alias` was assigned via `obj.alias = require('pkg')`. Capture the full
		// inner member_expression as @obj so chained property access is keyed by
		// its qualified receiver instead of only the trailing property name.
		`(member_expression object: (member_expression) @obj property: (property_identifier) @prop)`,
		// foo() — bare function call on an imported named binding
		`(call_expression function: (identifier) @func)`,
		// obj.alias() — direct call on a qualified require binding. Capture the full
		// member_expression so aliases remain qualified and do not collide with
		// unrelated plain identifiers that share the same property name.
		`(call_expression function: (member_expression) @func)`,
		// new Foo() — constructor call on an imported named binding
		`(new_expression constructor: (identifier) @func)`,
		// { [ATTR]: val } — imported constant used as computed property key
		`(computed_property_name (identifier) @func)`,
		// Bare identifier usage patterns for constant-only packages (#278).
		// These detect imported identifiers used as values rather than in calls.
		// countCallSites filters matches by aliasMap, so this is limited to identifiers
		// whose names match imported aliases. This is name-based matching and does
		// not resolve lexical scope, so shadowed locals with the same name may also match.
		// if (DEV) { ... }
		`(if_statement condition: (parenthesized_expression (identifier) @func))`,
		// DEV ? x : y (condition, consequence, or alternative)
		`(ternary_expression condition: (identifier) @func)`,
		`(ternary_expression consequence: (identifier) @func)`,
		`(ternary_expression alternative: (identifier) @func)`,
		// DEV && x, x || DEV
		`(binary_expression left: (identifier) @func)`,
		`(binary_expression right: (identifier) @func)`,
		// const x = DEV
		`(variable_declarator value: (identifier) @func)`,
		// return DEV
		`(return_statement (identifier) @func)`,
		// x = DEV
		`(assignment_expression right: (identifier) @func)`,

		// Framework decorator/registration patterns (#262).
		// Angular @NgModule/@Component: identifiers in decorator array arguments
		// (imports, declarations, exports) are module/component registrations that
		// prove the dependency is used, even though actual usage happens in HTML
		// templates outside the TypeScript AST.
		// Constrained to NgModule/Component decorators and imports/declarations/exports
		// keys to avoid false positives from unrelated decorators (e.g., providers).
		`((decorator
			(call_expression
				function: (identifier) @decorator
				arguments: (arguments
					(object
						(pair
							key: (property_identifier) @metaKey
							value: (array (identifier) @func))))))
			(#match? @decorator "^(NgModule|Component)$")
			(#match? @metaKey "^(imports|declarations|exports)$"))`,
		// Vue defineComponent / Options API: shorthand property identifiers inside
		// the `components` option object (e.g., components: { MyChild }) register
		// components for template use. Constrained to defineComponent({ components: { ... } })
		// to avoid false positives from unrelated nested object literals.
		`(call_expression
			function: (identifier) @vueCallee
			(#eq? @vueCallee "defineComponent")
			arguments: (arguments
				(object
					(pair
						key: (property_identifier) @vueComponentsKey
						(#eq? @vueComponentsKey "components")
						value: (object (shorthand_property_identifier) @func)))))`,
	}
	if includeJSX {
		callPatterns = append(callPatterns,
			`(jsx_self_closing_element name: (identifier) @func)`,
			`(jsx_opening_element name: (identifier) @func)`,
		)
	}
	callQ := strings.Join(callPatterns, "\n")

	cfg := &langConfig{
		language:    lang,
		importQuery: importQ,
		callQuery:   callQ,
		stripQuotes: true,
		aliasFromPkg: func(importPath string) string {
			return importPath
		},
	}

	return cfg
}

// handleJSImport processes a JS/TS module specifier with subpath prefix matching.
// node is the @import capture node (the string or template_string argument); src is the file source.
func (a *Analyzer) handleJSImport(
	node *sitter.Node,
	src []byte,
	importPath string,
	importToPURL map[string][]string,
	aliasMap map[string][]string,
	exportNames map[boundAlias]string,
	cfg *langConfig,
) {
	// Lowercase the import path for matching — importToPURL keys are already lowercased
	// to handle PURL case-insensitivity (see AnalyzeCoupling).
	lowerPath := strings.ToLower(importPath)
	purls, ok := importToPURL[lowerPath]
	if !ok {
		// Pick the longest matching prefix to handle scoped packages
		// (e.g., prefer "@scope/pkg/sub" over "@scope/pkg").
		bestLen := 0
		for ip, p := range importToPURL {
			if strings.HasPrefix(lowerPath, ip+"/") && len(ip) > bestLen {
				purls = p
				ok = true
				bestLen = len(ip)
			}
		}
	}
	if !ok {
		return
	}

	// Re-exports (export { foo } from "pkg", export * from "pkg") introduce no
	// local binding. The re-exporting file IS consuming the dependency at the
	// module boundary. Treat like a side-effect import.
	if isReExport(node) {
		// Skip TypeScript type-only re-exports (export type { Foo } from "pkg").
		if isTypeOnlyReExport(node) {
			return
		}
		key := blankImportAlias + importPath
		aliasMap[key] = appendUniquePURLs(aliasMap[key], purls)
		return
	}

	// Dynamic import(): bind the awaited module like a default import. Other
	// forms (.then callbacks, React.lazy) are not followed, so the import itself
	// is always recorded as a use.
	if isDynamicImport(node) {
		for _, b := range extractDynamicImportBindings(node, src) {
			aliasMap[b.local] = appendUniquePURLs(aliasMap[b.local], purls)
			if b.exported == "" {
				continue
			}
			for _, purl := range purls {
				exportNames[boundAlias{b.local, purl}] = b.exported
			}
		}
		key := blankImportAlias + importPath
		aliasMap[key] = appendUniquePURLs(aliasMap[key], purls)
		return
	}

	// The result is a path string, so no name holds the package. Not a blank
	// import: that would lower the effort of a package that is also imported in a
	// way whose calls are not counted.
	if isRequireResolve(node, src) {
		if isFirstArgument(node) {
			aliasMap[unboundAlias] = appendUniquePURLs(aliasMap[unboundAlias], purls)
		}
		return
	}

	// Side-effect imports (`import 'reflect-metadata'`) have no import_clause,
	// meaning no bindings are introduced. Treat them like Go blank imports:
	// record the import file so the dep is not misclassified as "unused", but
	// skip call-site counting.
	if isSideEffectImport(node) {
		key := blankImportAlias + importPath
		aliasMap[key] = appendUniquePURLs(aliasMap[key], purls)
		return
	}

	// Extract the JS/TS binding names from the AST (e.g., "cloud" from
	// `import cloud from '@strapi/plugin-cloud'`). Falls back to aliasFromPkg
	// for patterns we cannot resolve from the AST.
	aliases := extractJSBindings(node, src)
	// When require() is followed by member access, extractJSBindings returns
	// only a name found above the member chain, so aliases plus a member chain
	// means the member read was bound to a name.
	boundMember := len(aliases) > 0 && startsRequireMemberChain(node)
	if len(aliases) == 0 {
		// No variable binding — check for inline require patterns:
		//   require('x')()          — immediate invocation
		//   require('x').method()   — chained property access
		//   require('x')('arg')     — factory pattern
		//   require('x');           — bare side-effect require
		// These are used without binding to a variable, so call-site queries
		// cannot match them. Register with the blank-import sentinel to treat
		// the require itself as proof of usage.
		if isInlineRequireUsage(node) {
			key := blankImportAlias + importPath
			aliasMap[key] = appendUniquePURLs(aliasMap[key], purls)
			return
		}
		aliases = []string{cfg.aliasFromPkg(importPath)}
	}
	for _, alias := range aliases {
		aliasMap[alias] = appendUniquePURLs(aliasMap[alias], purls)
	}
	// The member read itself (`require('pkg').version`) is a use even when the
	// bound name is only passed around or exported afterwards, which the
	// call-site queries cannot see. Keep the side-effect baseline as evidence
	// instead of reporting zero calls.
	if boundMember {
		key := blankImportAlias + importPath
		aliasMap[key] = appendUniquePURLs(aliasMap[key], purls)
	}
}

// extractJSBindings walks the AST from an import source node to find all JS binding names.
//
// ESM: import_statement → import_clause → identifier / namespace_import
// CJS (variable): string or template_string → arguments → call_expression → variable_declarator → name
// CJS (property): string or template_string → arguments → call_expression → assignment_expression → member_expression → property
// CJS (member): string or template_string → arguments → call_expression → member_expression... → variable_declarator / assignment_expression
// TS (import = require): string → import_require_clause → identifier
//
// Combined imports (e.g., `import def, * as ns from "pkg"`) produce multiple bindings.
func extractJSBindings(node *sitter.Node, src []byte) []string {
	if node == nil {
		return nil
	}
	parent := node.Parent()
	if parent == nil {
		return nil
	}

	// ESM: node is `source: (string)` inside `import_statement`
	if parent.Kind() == "import_statement" {
		return extractESMBindings(parent, src)
	}
	if parent.Kind() == "import_require_clause" {
		for i := uint(0); i < parent.NamedChildCount(); i++ {
			child := parent.NamedChild(i)
			if child != nil && child.Kind() == "identifier" {
				return []string{child.Utf8Text(src)}
			}
		}
		return nil
	}

	// CJS: node is `(string)` or `(template_string)` inside `(arguments)` inside `(call_expression)`
	// Pattern: const pkg = require('@scope/pkg')
	// Also handles compound patterns like: var X = root.X || require('pkg')
	// where binary_expression sits between call_expression and variable_declarator.
	if parent.Kind() == "arguments" {
		callExpr := parent.Parent()
		if callExpr != nil && callExpr.Kind() == "call_expression" {
			// `const x = require('pkg').member` binds x just like
			// `const { member: x } = require('pkg')`. Without this, the
			// require falls through to isInlineRequireUsage and every call
			// through x is lost (#543).
			if top := requireMemberChainTop(callExpr); top != callExpr {
				return extractRequireMemberBinding(top, src)
			}

			// Check for variable declarator: const x = require('pkg')
			declarator := findAncestorVariableDeclarator(callExpr)
			if declarator != nil {
				nameNode := declarator.ChildByFieldName("name")
				if nameNode == nil {
					return nil
				}
				switch nameNode.Kind() {
				case "identifier":
					return []string{nameNode.Utf8Text(src)}
				case "object_pattern":
					// Destructured: const { X, Y } = require('pkg')
					return extractDestructuredRequireNames(node, callExpr, declarator, nameNode, src)
				}
			}

			// Check for property assignment: obj.prop = require('pkg')
			// The qualified member expression becomes the binding alias (for example, `file.glob`)
			// to avoid collisions and so that call sites like obj.prop.method() or obj.prop() can be tracked.
			if binding := extractPropertyAssignBinding(callExpr, src); binding != "" {
				return []string{binding}
			}
		}
	}

	return nil
}

// unboundAlias records an import whose value no local name holds. It matches no
// identifier, so the file is counted as importing the package without any call.
const unboundAlias = "\x00unbound"

// extractDestructuredRequireNames returns the names that hold the package, or a
// member of it, in `const { ... } = <expression with require('pkg')>`.
// specifier is the string argument of callExpr, the require() call.
func extractDestructuredRequireNames(specifier, callExpr, declarator, pattern *sitter.Node, src []byte) []string {
	reaches, assigned := valueReachesDeclarator(callExpr, declarator, src)
	if !reaches {
		if len(assigned) > 0 {
			return assigned
		}
		// Not nil: the caller would then assume a variable named like the package.
		return []string{unboundAlias}
	}
	var names []string
	for _, b := range extractCJSDestructuredBindings(pattern, src) {
		names = append(names, b.local)
	}
	// Without a plain top-level name, the package may also be held by a name
	// not extracted here, such as an array element or `dep` in
	// `const { x = 1 } = (dep = require('dep'))`. Assume it is named like the
	// package, as for other unresolved bindings.
	if !hasPlainDestructuredName(pattern) {
		names = append(names, strings.Trim(specifier.Utf8Text(src), `"'`+"`"))
	}
	return names
}

// hasPlainDestructuredName reports whether pattern has a top-level `{ x }` or
// `{ x: y }` without a default value.
func hasPlainDestructuredName(pattern *sitter.Node) bool {
	for i := uint(0); i < pattern.NamedChildCount(); i++ {
		child := pattern.NamedChild(i)
		switch child.Kind() {
		case "shorthand_property_identifier_pattern":
			return true
		case "pair_pattern":
			if v := child.ChildByFieldName("value"); v != nil && v.Kind() == "identifier" {
				return true
			}
		}
	}
	return false
}

// jsBinding is a local name bound to a package. exported is the package's own
// name for the member it holds: the last name on the path, so that
// `(await import('pkg')).utils.run` and `u.run()` on a bound `utils` agree. It is
// empty when the local name holds the whole module or the member is not known.
type jsBinding struct {
	local, exported string
}

// extractDynamicImportBindings returns the names that receive the module, or a
// member of it, from an awaited import(). It returns nil when import() is not
// awaited directly: the value is then a promise, whose then/catch calls are not
// uses of the package.
func extractDynamicImportBindings(node *sitter.Node, src []byte) []jsBinding {
	value := node.Parent().Parent().Parent() // string → arguments → import() call → its user
	for value != nil && value.Kind() == "parenthesized_expression" {
		value = value.Parent()
	}
	if value == nil || value.Kind() != "await_expression" {
		return nil
	}
	for {
		parent := value.Parent()
		if parent == nil {
			return nil
		}
		if parent.Kind() == "variable_declarator" {
			if name := parent.ChildByFieldName("name"); name != nil && name.Kind() == "object_pattern" {
				return extractCJSDestructuredBindings(name, src)
			}
		}
		if parent.Kind() != "parenthesized_expression" {
			break
		}
		value = parent
	}
	top := requireMemberChainTop(value)
	exported := ""
	if top != value {
		if prop := top.ChildByFieldName("property"); prop != nil {
			exported = prop.Utf8Text(src)
		}
	}
	names := extractRequireMemberBinding(top, src)
	// Lazy loading often assigns to a variable declared outside the function.
	if parent := top.Parent(); parent != nil && parent.Kind() == "assignment_expression" {
		if left := parent.ChildByFieldName("left"); left != nil && left.Kind() == "identifier" {
			names = []string{left.Utf8Text(src)}
		}
	}
	bindings := make([]jsBinding, 0, len(names))
	for _, name := range names {
		bindings = append(bindings, jsBinding{local: name, exported: exported})
	}
	return bindings
}

// extractRequireMemberBinding finds the variable or object property that
// receives the value of `require('pkg').member`, or of an awaited import()
// (see extractDynamicImportBindings). Unlike the plain-require
// walk, it only climbs through nodes that pass the value on unchanged, so
// `const x = require('pkg').flag ? a : b` and `require('pkg').y = v` do not
// make x or the left-hand side an alias of the package.
func extractRequireMemberBinding(top *sitter.Node, src []byte) []string {
	child := top
	for depth := 0; depth < maxAncestorWalkDepth; depth++ {
		parent := child.Parent()
		if parent == nil {
			return nil
		}
		switch parent.Kind() {
		case "variable_declarator":
			value := parent.ChildByFieldName("value")
			name := parent.ChildByFieldName("name")
			if value == nil || value.Id() != child.Id() || name == nil || name.Kind() != "identifier" {
				return nil
			}
			return []string{name.Utf8Text(src)}
		case "assignment_expression":
			right := parent.ChildByFieldName("right")
			left := parent.ChildByFieldName("left")
			if right == nil || right.Id() != child.Id() || left == nil || left.Kind() != "member_expression" {
				return nil
			}
			return []string{left.Utf8Text(src)}
		default:
			if !canYieldOperand(parent, child) {
				return nil
			}
		}
		child = parent
	}
	return nil
}

// canYieldOperand reports whether expr can evaluate to its operand unchanged.
func canYieldOperand(expr, operand *sitter.Node) bool {
	switch expr.Kind() {
	case "parenthesized_expression":
		return true
	case "binary_expression":
		op := expr.ChildByFieldName("operator")
		if op == nil {
			return false
		}
		switch op.Kind() {
		case "||", "??":
			// Either operand can be the result.
			return true
		case "&&":
			// `a && require('pkg').y` yields the member, but
			// `require('pkg').y && other` yields other when the member is truthy.
			right := expr.ChildByFieldName("right")
			return right != nil && right.Id() == operand.Id()
		}
	case "ternary_expression":
		// Either branch can be the result; the condition is only tested.
		cond := expr.ChildByFieldName("condition")
		return cond == nil || cond.Id() != operand.Id()
	}
	return false
}

// valueReachesDeclarator reports whether the value of node can be the one that
// declarator, an ancestor of node, binds. It is false when node is only tested,
// as in `const { x } = require('pkg') ? a : b`.
//
// The value arrives directly or through a variable or property assigned on the
// way, as in `(c = require('pkg')) && c`. Both follow one rule: the package has
// to appear where the initializer takes its value from (see canYield), not
// where it only tests something.
//
// assigned holds the source text of the targets that receive node itself.
func valueReachesDeclarator(node, declarator *sitter.Node, src []byte) (reaches bool, assigned []string) {
	initializer := declarator.ChildByFieldName("value")
	if initializer == nil {
		return false, nil
	}
	isNode := func(n *sitter.Node) bool { return n.Id() == node.Id() }
	var holders []*sitter.Node // targets that hold the package or a value read from it
	usesPackage := func(n *sitter.Node) bool {
		return isNode(n) || slices.ContainsFunc(holders, func(h *sitter.Node) bool {
			return containsReference(n, h, src)
		})
	}
	// Source order is evaluation order here, so one pass also follows
	// `(c = require('pkg')) && (d = c) && d`.
	for _, a := range assignmentsIn(initializer) {
		left, right := a.ChildByFieldName("left"), a.ChildByFieldName("right")
		if left == nil || right == nil || !canYield(right, usesPackage) {
			continue
		}
		holders = append(holders, left)
		if canYield(right, isNode) {
			assigned = append(assigned, left.Utf8Text(src))
		}
	}
	return canYield(initializer, usesPackage), assigned
}

// canYield reports whether expr can evaluate to a subexpression that satisfies
// match. It looks only where a value can come from: both branches of a ternary,
// either side of || and ??, the right side of && and of an assignment.
func canYield(expr *sitter.Node, match func(*sitter.Node) bool) bool {
	switch expr.Kind() {
	case "parenthesized_expression", "binary_expression", "ternary_expression":
		for i := uint(0); i < expr.NamedChildCount(); i++ {
			if child := expr.NamedChild(i); canYieldOperand(expr, child) && canYield(child, match) {
				return true
			}
		}
		return false
	case "assignment_expression":
		right := expr.ChildByFieldName("right")
		return right != nil && canYield(right, match)
	case "unary_expression":
		return false // !x, typeof x: never x itself
	}
	return match(expr)
}

// assignmentsIn returns the assignment expressions under node in source order.
func assignmentsIn(node *sitter.Node) []*sitter.Node {
	var found []*sitter.Node
	if node.Kind() == "assignment_expression" {
		found = append(found, node)
	}
	for i := uint(0); i < node.NamedChildCount(); i++ {
		found = append(found, assignmentsIn(node.NamedChild(i))...)
	}
	return found
}

// containsReference reports whether node or a descendant reads the variable or
// property that target names.
func containsReference(node, target *sitter.Node, src []byte) bool {
	switch node.Kind() {
	case "identifier", "shorthand_property_identifier", "member_expression", "subscript_expression":
		if sameReference(node, target, src) {
			return true
		}
	}
	for i := uint(0); i < node.NamedChildCount(); i++ {
		if containsReference(node.NamedChild(i), target, src) {
			return true
		}
	}
	return false
}

// sameReference reports whether a and b name the same variable or property.
// `o.k` and `o['k']` are the same.
func sameReference(a, b *sitter.Node, src []byte) bool {
	aObj, aKey := splitPropertyAccess(a, src)
	bObj, bKey := splitPropertyAccess(b, src)
	if aObj == nil || bObj == nil {
		return aObj == nil && bObj == nil && a.Utf8Text(src) == b.Utf8Text(src)
	}
	return aKey == bKey && sameReference(aObj, bObj, src)
}

// splitPropertyAccess returns the object and key of `o.k` or `o[k]`, or a nil
// object for any other node. A key that is not a plain name keeps its brackets,
// so that `o[k]` differs from `o.k`.
func splitPropertyAccess(n *sitter.Node, src []byte) (object *sitter.Node, key string) {
	switch n.Kind() {
	case "member_expression":
		if prop := n.ChildByFieldName("property"); prop != nil {
			return n.ChildByFieldName("object"), prop.Utf8Text(src)
		}
	case "subscript_expression":
		index := n.ChildByFieldName("index")
		if index == nil {
			return nil, ""
		}
		if index.Kind() == "string" {
			if name := jsPropertyKeyName(index, src); name != "" {
				return n.ChildByFieldName("object"), name
			}
		}
		return n.ChildByFieldName("object"), "[" + index.Utf8Text(src) + "]"
	}
	return nil, ""
}

// startsRequireMemberChain reports whether node (the string or template_string inside
// require()) is followed by member access, as in `require('pkg').member`.
func startsRequireMemberChain(node *sitter.Node) bool {
	args := node.Parent()
	if args == nil || args.Kind() != "arguments" {
		return false
	}
	callExpr := args.Parent()
	if callExpr == nil || callExpr.Kind() != "call_expression" {
		return false
	}
	return requireMemberChainTop(callExpr) != callExpr
}

// requireMemberChainTop returns the outermost member_expression whose object
// chain starts at module, the expression that yields the package
// (`require('pkg').a.b` returns the `.b` node), or module itself when no
// member access follows it.
func requireMemberChainTop(module *sitter.Node) *sitter.Node {
	top := module
	for {
		parent := top.Parent()
		if parent == nil || parent.Kind() != "member_expression" {
			return top
		}
		obj := parent.ChildByFieldName("object")
		if obj == nil || obj.Id() != top.Id() {
			return top
		}
		top = parent
	}
}

// isInlineRequireUsage checks whether a CJS require() call is used inline without
// a variable binding. The node is the string or template_string argument inside require().
//
// Inline patterns detected:
//   - require('x')()        — immediate invocation (parent call_expression is the function of an outer call)
//   - require('x').method() — chained property access (parent call_expression is the object of a member_expression)
//   - require('x')('arg')   — factory pattern (same AST shape as immediate invocation)
//   - require('x');          — bare side-effect require (parent call_expression is inside expression_statement)
//   - require('x').prop      — member access without call (parent call_expression is object of member_expression)
//     when the value is not bound to a name; `const v = require('x').prop` is
//     handled by extractRequireMemberBinding and does not reach this function.
//
// AST walk: string or template_string → arguments → call_expression(require) → check parent type.
func isInlineRequireUsage(node *sitter.Node) bool {
	if node == nil {
		return false
	}
	// node is the string or template_string argument; its parent should be arguments.
	args := node.Parent()
	if args == nil || args.Kind() != "arguments" {
		return false
	}
	// arguments' parent should be the require() call_expression.
	requireCall := args.Parent()
	if requireCall == nil || requireCall.Kind() != "call_expression" {
		return false
	}
	// Check what uses the require() call_expression.
	parent := requireCall.Parent()
	if parent == nil {
		return false
	}
	switch parent.Kind() {
	case "call_expression":
		// require('x')() or require('x')('arg') — the require call is the function of an outer call.
		return true
	case "member_expression":
		// require('x').method or require('x').prop — chained property access.
		return true
	case "expression_statement":
		// require('x'); — bare side-effect require.
		return true
	case "arguments":
		// f(require('x')) — passed as argument to another function.
		return true
	default:
		return false
	}
}

// jsExpressionTypes contains AST node types that can sit between a call_expression
// and a variable_declarator in compound require() patterns.
var jsExpressionTypes = map[string]bool{
	"binary_expression":        true,
	"ternary_expression":       true,
	"parenthesized_expression": true,
	"assignment_expression":    true,
}

// findAncestorVariableDeclarator walks up from node looking for a variable_declarator,
// traversing intermediate expression nodes (e.g., binary_expression for patterns like
// `var X = root.X || require('pkg')`). Stops at statement-level nodes or after
// maxAncestorWalkDepth hops to avoid false matches.
func findAncestorVariableDeclarator(node *sitter.Node) *sitter.Node {
	current := node.Parent()
	for depth := 0; current != nil && depth < maxAncestorWalkDepth; depth++ {
		if current.Kind() == "variable_declarator" {
			return current
		}
		if !jsExpressionTypes[current.Kind()] {
			// Reached a non-expression node without finding a variable_declarator.
			return nil
		}
		current = current.Parent()
	}
	return nil
}

// extractESMBindings extracts all binding identifiers from an ESM import_statement.
// Combined imports (e.g., `import def, * as ns from "pkg"`) return both bindings
// so that call sites via either identifier are counted.
func extractESMBindings(importStmt *sitter.Node, src []byte) []string {
	var bindings []string
	for i := uint(0); i < importStmt.ChildCount(); i++ {
		child := importStmt.Child(i)
		if child == nil || child.Kind() != "import_clause" {
			continue
		}
		// import_clause children: identifier (default), namespace_import (* as foo), named_imports ({ foo })
		for j := uint(0); j < child.ChildCount(); j++ {
			gc := child.Child(j)
			if gc == nil {
				continue
			}
			switch gc.Kind() {
			case "identifier":
				// Default import: import foo from "pkg" → "foo"
				bindings = append(bindings, gc.Utf8Text(src))
			case "namespace_import":
				// import * as foo from "pkg" → "foo"
				for k := uint(0); k < gc.ChildCount(); k++ {
					n := gc.Child(k)
					if n != nil && n.Kind() == "identifier" {
						bindings = append(bindings, n.Utf8Text(src))
					}
				}
			case "named_imports":
				// import { foo, bar as baz } from "pkg" → ["foo", "baz"]
				// Each import_specifier has a "name" field and optional "alias" field.
				bindings = append(bindings, extractNamedImportBindings(gc, src)...)
			}
		}
	}
	return bindings
}

// extractNamedImportBindings extracts binding names from a named_imports node.
// For `import { foo, bar as baz } from "pkg"`, it returns ["foo", "baz"].
// If an alias is present, the alias is used (that is the local binding name).
func extractNamedImportBindings(namedImports *sitter.Node, src []byte) []string {
	var bindings []string
	for k := uint(0); k < namedImports.ChildCount(); k++ {
		spec := namedImports.Child(k)
		if spec == nil || spec.Kind() != "import_specifier" {
			continue
		}
		// Use alias if present (import { x as y } → "y"), otherwise name.
		aliasNode := spec.ChildByFieldName("alias")
		if aliasNode != nil {
			bindings = append(bindings, aliasNode.Utf8Text(src))
			continue
		}
		nameNode := spec.ChildByFieldName("name")
		if nameNode != nil {
			bindings = append(bindings, nameNode.Utf8Text(src))
		}
	}
	return bindings
}

// extractCJSDestructuredBindings extracts the bindings of a destructured
// require() or awaited import(). For `const { foo, bar: baz } = require("pkg")`, the AST has
// an object_pattern with children:
//   - shorthand_property_identifier_pattern for `{ foo }` (name == foo, local binding == foo)
//   - pair_pattern for `{ bar: baz }` (key == bar, value == baz, local binding == baz)
//
// A default value (`{ foo = x }`, `{ bar: baz = x }`) wraps the local name in a
// pattern node whose left side is that name. A nested pattern
// (`{ foo: { bar } }`) yields its inner names. A rest element (`...others`)
// holds several members, so its exported name is empty.
//
// This mirrors extractNamedImportBindings for ESM named imports.
func extractCJSDestructuredBindings(objectPattern *sitter.Node, src []byte) []jsBinding {
	var bindings []jsBinding
	for i := uint(0); i < objectPattern.ChildCount(); i++ {
		child := objectPattern.Child(i)
		if child == nil {
			continue
		}
		switch child.Kind() {
		case "shorthand_property_identifier_pattern":
			// { X } — the identifier itself is the local binding.
			name := child.Utf8Text(src)
			bindings = append(bindings, jsBinding{local: name, exported: name})
		case "object_assignment_pattern":
			// { X = fallback }
			left := child.ChildByFieldName("left")
			if left != nil && left.Kind() == "shorthand_property_identifier_pattern" {
				name := left.Utf8Text(src)
				bindings = append(bindings, jsBinding{local: name, exported: name})
			}
		case "rest_pattern":
			// { X, ...others }
			for j := uint(0); j < child.NamedChildCount(); j++ { // a comment can come first
				if rest := child.NamedChild(j); rest.Kind() == "identifier" {
					bindings = append(bindings, jsBinding{local: rest.Utf8Text(src)})
				}
			}
		case "pair_pattern":
			// { X: alias } — the value side is the local binding.
			valueNode := child.ChildByFieldName("value")
			if valueNode != nil && valueNode.Kind() == "assignment_pattern" {
				valueNode = valueNode.ChildByFieldName("left") // { X: alias = fallback }
			}
			if valueNode == nil {
				continue
			}
			switch valueNode.Kind() {
			case "identifier":
				bindings = append(bindings, jsBinding{
					local:    valueNode.Utf8Text(src),
					exported: jsPropertyKeyName(child.ChildByFieldName("key"), src),
				})
			case "object_pattern":
				bindings = append(bindings, extractCJSDestructuredBindings(valueNode, src)...)
			}
		}
	}
	return bindings
}

// jsPropertyKeyName returns the property named by an object pattern key, or ""
// when the name is not plain in the source: a computed key (`[expr]`) that is
// not a string literal, or a string with escape sequences.
func jsPropertyKeyName(key *sitter.Node, src []byte) string {
	if key != nil && key.Kind() == "computed_property_name" {
		key = key.NamedChild(0)
		if key == nil || key.Kind() != "string" {
			return ""
		}
	}
	if key == nil {
		return ""
	}
	if key.Kind() == "string" {
		content := key.NamedChild(0)
		if key.NamedChildCount() != 1 || content.Kind() != "string_fragment" {
			return ""
		}
		return content.Utf8Text(src)
	}
	return key.Utf8Text(src)
}

// extractPropertyAssignBinding extracts the full member_expression text from a
// CJS require() assigned to an object property. For `obj.prop = require('pkg')`,
// the AST is:
//
//	assignment_expression
//	  left: member_expression
//	    object: identifier (obj)
//	    property: property_identifier (prop)
//	  right: call_expression (require('pkg'))
//
// This function walks up from the call_expression through intermediate
// expression nodes (e.g., binary_expression) to find the assignment_expression,
// then extracts the full member_expression text from the left side (for example,
// `obj.prop` rather than only `prop`). Returns empty string if the pattern does
// not match.
func extractPropertyAssignBinding(callExpr *sitter.Node, src []byte) string {
	current := callExpr.Parent()
	for depth := 0; current != nil && depth < maxAncestorWalkDepth; depth++ {
		if current.Kind() == "assignment_expression" {
			left := current.ChildByFieldName("left")
			if left != nil && left.Kind() == "member_expression" {
				return left.Utf8Text(src)
			}
			return ""
		}
		if !jsExpressionTypes[current.Kind()] {
			return ""
		}
		current = current.Parent()
	}
	return ""
}

// isTypeOnlyImport checks whether the enclosing import_statement is a
// TypeScript `import type` (no runtime coupling).
func isTypeOnlyImport(node *sitter.Node) bool {
	parent := node.Parent()
	if parent != nil && parent.Kind() == "import_require_clause" {
		parent = parent.Parent()
	}
	if parent == nil || parent.Kind() != "import_statement" {
		return false
	}
	for i := uint(0); i < parent.ChildCount(); i++ {
		if parent.Child(i).Kind() == "type" {
			return true
		}
	}
	return false
}

// isReExport checks if a JS/TS module specifier is inside an export_statement
// (re-export pattern like `export { foo } from "pkg"` or `export * from "pkg"`).
// Plain `export { foo }` (local re-export without source) has no source field
// and will not be captured by the import query.
func isReExport(node *sitter.Node) bool {
	parent := node.Parent()
	return parent != nil && parent.Kind() == "export_statement"
}

// isTypeOnlyReExport checks if a re-export is a TypeScript type-only re-export
// (`export type { Foo } from "bar"` — no runtime coupling). The "type" keyword
// appears as a direct child of the export_statement node.
func isTypeOnlyReExport(node *sitter.Node) bool {
	parent := node.Parent()
	if parent == nil || parent.Kind() != "export_statement" {
		return false
	}
	for i := uint(0); i < parent.ChildCount(); i++ {
		if parent.Child(i).Kind() == "type" {
			return true
		}
	}
	return false
}

// isDynamicImport checks if a string literal is the argument of a dynamic
// import() call expression.
// AST: string -> arguments -> call_expression(function: import).
func isDynamicImport(node *sitter.Node) bool {
	args := node.Parent()
	if args == nil || args.Kind() != "arguments" {
		return false
	}
	callExpr := args.Parent()
	if callExpr == nil || callExpr.Kind() != "call_expression" {
		return false
	}
	fnNode := callExpr.ChildByFieldName("function")
	return fnNode != nil && fnNode.Kind() == "import"
}

// isRequireResolve reports whether node is an argument of require.resolve().
func isRequireResolve(node *sitter.Node, src []byte) bool {
	args := node.Parent()
	if args == nil || args.Kind() != "arguments" {
		return false
	}
	fn := args.Parent().ChildByFieldName("function")
	if fn == nil || fn.Kind() != "member_expression" {
		return false
	}
	obj, prop := fn.ChildByFieldName("object"), fn.ChildByFieldName("property")
	return obj != nil && obj.Utf8Text(src) == "require" && prop != nil && prop.Utf8Text(src) == "resolve"
}

// isFirstArgument reports whether node is the first argument of its call.
func isFirstArgument(node *sitter.Node) bool {
	args := node.Parent()
	for i := uint(0); i < args.NamedChildCount(); i++ {
		if c := args.NamedChild(i); c.Kind() != "comment" {
			return c.Id() == node.Id()
		}
	}
	return false
}

// isSideEffectImport checks if a JS/TS import is a bare side-effect import
// with no bindings (e.g., `import 'reflect-metadata'`). These imports have an
// import_statement parent but no import_clause child — only the source string.
// This helper only classifies bare ESM `import "x"` statements as side-effect
// imports; it does not attempt to classify CommonJS `require()` usage.
func isSideEffectImport(node *sitter.Node) bool {
	parent := node.Parent()
	if parent == nil || parent.Kind() != "import_statement" {
		return false
	}
	for i := uint(0); i < parent.ChildCount(); i++ {
		if parent.Child(i).Kind() == "import_clause" {
			return false
		}
	}
	return true
}
