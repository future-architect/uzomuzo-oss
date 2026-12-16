package licenses

import (
	"fmt"
	"strings"
)

// DenySet is a set of SPDX license IDs that a license expression must not
// resolve to. The zero value is an empty set that denies nothing.
// See ADR-0040.
type DenySet struct {
	keys map[string]struct{}
}

// NewDenySet builds a DenySet from SPDX IDs. Each entry is parsed like an
// expression leaf, so "+" and deprecated names are handled the same way as in
// Denies. Blank entries are skipped. An entry that is anything other than one
// SPDX ID (optionally with "+") returns an error naming it: an expression, a
// WITH clause, parentheses, extra words, NOASSERTION/NONE, or a non-SPDX name.
func NewDenySet(ids []string) (DenySet, error) {
	var d DenySet
	for _, raw := range ids {
		entry := strings.TrimSpace(raw)
		if entry == "" {
			continue
		}
		// Why not rely on ParseExpression alone: it recovers from malformed
		// input, so "GPL-3.0-only OR" or "(MIT) (GPL-3.0-only)" would parse to
		// a single leaf and silently drop the rest of the entry.
		toks := lex(entry)
		if len(toks) != 1 || toks[0].kind != tokIdent {
			return DenySet{}, fmt.Errorf("%q must be a single SPDX license ID, not an expression", entry)
		}
		leaf := makeLeaf(toks[0].text).License
		if leaf.Identifier == "" {
			return DenySet{}, fmt.Errorf("%q is not an SPDX license ID (license family names are not supported; list exact IDs such as GPL-3.0-only)", entry)
		}
		// Why not accept whatever Normalize maps to an SPDX ID: it also maps
		// common names ("MIT License", "Apache 2.0") and stray characters
		// ("Apache-2.0++"), so a typo in the deny list would silently become
		// a different entry instead of an error.
		base := toks[0].text
		if leaf.OrLater {
			base = strings.TrimSuffix(base, "+")
		}
		if !strings.EqualFold(base, leaf.Normalization.CanonicalID) {
			return DenySet{}, fmt.Errorf("%q is not an SPDX license ID (did you mean %s?)", entry, leaf.Identifier)
		}
		if d.keys == nil {
			d.keys = make(map[string]struct{}, len(ids))
		}
		d.keys[denyKey(leaf.Identifier, leaf.OrLater)] = struct{}{}
	}
	return d, nil
}

// IsEmpty reports whether the set contains no entries.
func (d DenySet) IsEmpty() bool {
	return len(d.keys) == 0
}

// Denies reports whether the parsed expression is denied: an OR expression is
// denied only when every operand is denied, an AND expression when any operand
// is denied. Leaves that are not SPDX IDs are never denied, and a WITH
// exception is ignored (the leaf compares by its base license).
func (d DenySet) Denies(r ExpressionResult) bool {
	if r.Root == nil || d.IsEmpty() {
		return false
	}
	return d.deniesNode(r.Root)
}

func (d DenySet) deniesNode(n *ExprNode) bool {
	if n == nil {
		return false
	}
	if n.License != nil {
		if n.License.Identifier == "" {
			return false
		}
		_, ok := d.keys[denyKey(n.License.Identifier, n.License.OrLater)]
		return ok
	}
	if n.Compound == nil {
		return false
	}
	if n.Compound.Operator == opOR {
		for _, op := range n.Compound.Operands {
			if !d.deniesNode(op) {
				return false
			}
		}
		return len(n.Compound.Operands) > 0
	}
	for _, op := range n.Compound.Operands {
		if d.deniesNode(op) {
			return true
		}
	}
	return false
}

// deprecatedWithException maps deprecated SPDX IDs that bundle an exception
// to the base license they stand for (lower-case key). The bool is true when
// SPDX defines the replacement as "or later".
var deprecatedWithException = map[string]struct {
	base    string
	orLater bool
}{
	"gpl-2.0-with-gcc-exception":       {"GPL-2.0", false},
	"gpl-2.0-with-autoconf-exception":  {"GPL-2.0", false},
	"gpl-2.0-with-bison-exception":     {"GPL-2.0", false},
	"gpl-2.0-with-classpath-exception": {"GPL-2.0", false},
	"gpl-2.0-with-font-exception":      {"GPL-2.0", false},
	"gpl-3.0-with-gcc-exception":       {"GPL-3.0", false},
	"gpl-3.0-with-autoconf-exception":  {"GPL-3.0", false},
	"ecos-2.0":                         {"GPL-2.0", true},
	"wxwindows":                        {"LGPL-2.0", true},
}

// denyKey maps a leaf's SPDX ID and or-later flag to the current SPDX ID used
// for exact comparison. Deprecated GPL-family names map to their -only /
// -or-later successors; an or-later ID with no "-or-later" form (for example
// Apache-2.0+) keeps a trailing "+" so it never equals the plain ID.
func denyKey(id string, orLater bool) string {
	if w, ok := deprecatedWithException[strings.ToLower(id)]; ok {
		id = w.base
		orLater = orLater || w.orLater
	}
	if strings.HasSuffix(id, "+") {
		id = strings.TrimSuffix(id, "+")
		orLater = true
	}
	if orLater {
		base := strings.TrimSuffix(strings.TrimSuffix(id, "-only"), "-or-later")
		if spdxIDExists(base + "-or-later") {
			return base + "-or-later"
		}
		return id + "+"
	}
	if m, ok := spdxCanonical[strings.ToUpper(id)]; ok && m.Deprecated && spdxIDExists(id+"-only") {
		return id + "-only"
	}
	return id
}

// spdxIDExists reports whether id is an exact SPDX ID in the generated table
// (case-insensitive, aliases not consulted).
func spdxIDExists(id string) bool {
	_, ok := spdxCanonical[strings.ToUpper(id)]
	return ok
}
