package licenses

import (
	"fmt"
	"strings"
)

// DenySet is a set of SPDX license IDs that a license expression must not
// resolve to. The zero value is an empty set that denies nothing.
// See ADR-0039.
type DenySet struct {
	keys map[string]struct{}
}

// NewDenySet builds a DenySet from SPDX IDs. Each entry is parsed like an
// expression leaf, so "+" and deprecated names are handled the same way as in
// Denies. Blank entries are skipped. An entry that is a compound expression,
// has a WITH clause, is NOASSERTION/NONE, or is not an SPDX ID returns an error.
func NewDenySet(ids []string) (DenySet, error) {
	var d DenySet
	for _, raw := range ids {
		entry := strings.TrimSpace(raw)
		if entry == "" {
			continue
		}
		root := ParseExpression(entry).Root
		if root == nil || root.License == nil {
			return DenySet{}, fmt.Errorf("invalid deny license %q: must be a single SPDX license ID, not an expression", entry)
		}
		leaf := root.License
		if leaf.Exception != "" {
			return DenySet{}, fmt.Errorf("invalid deny license %q: WITH exception %q is not supported, list the base license ID instead", entry, leaf.Exception)
		}
		if leaf.Identifier == "" {
			return DenySet{}, fmt.Errorf("invalid deny license %q: not a recognized SPDX license ID", entry)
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
		// Why not match an ID already spelled "-or-later" plus "+": it keys to
		// "<id>+" and never matches; rare, and it can only fail to deny.
		base := strings.TrimSuffix(id, "-only")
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
