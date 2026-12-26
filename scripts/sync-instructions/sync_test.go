// Package syncinstructions tests the `make sync-instructions` recipe, which has
// no Go code of its own.
package syncinstructions

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

const (
	learnedSource = ".github/instructions/copilot-learned-coding.instructions.md"
	learnedCopy   = ".claude/rules/copilot-learned-coding.md"

	learnedRules = `# Learned

Rules from reviews.

- **Colon Outside**: text with **bold: words** inside
- **Colon Inside:** text
`
	pendingRules = `
## Pending Copilot Patterns

- pending entry, not a rule

# Example inside the pending section
`
)

// newRepo creates a directory holding the real Makefile and small rule files.
func newRepo(t *testing.T, learned string) string {
	t.Helper()
	if _, err := exec.LookPath("make"); err != nil {
		t.Fatalf("this test runs the real recipe and needs make: %v", err)
	}
	makefile, err := os.ReadFile(filepath.Join("..", "..", "Makefile"))
	if err != nil {
		t.Fatalf("read Makefile: %v", err)
	}
	dir := t.TempDir()
	for name, content := range map[string]string{
		"Makefile":               string(makefile),
		".github/AGENTS.base.md": "# Agents\n\n<!-- INSTRUCTION-INDEX -->\n",
		learnedSource:            learned,
		learnedCopy:              "previous copy\n",
		".github/instructions/test-design.instructions.md":                    "# Test design\n",
		".github/instructions/language-policy.instructions.md":                "# Language\n",
		".github/instructions/agent-orchestration.instructions.md":            "# Agents\n",
		".github/instructions/base/core/error-handling.instructions.md":       "# Errors\n",
		".github/instructions/base/core/testing-performance.instructions.md":  "# Testing\n",
		".github/instructions/base/arch-ddd/ddd-architecture.instructions.md": "# DDD\n",
	} {
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatalf("create directory for %s: %v", name, err)
		}
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatalf("write %s: %v", name, err)
		}
	}
	return dir
}

func syncInstructions(dir string) (string, error) {
	cmd := exec.Command("make", "sync-instructions")
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func read(t *testing.T, dir, name string) string {
	t.Helper()
	content, err := os.ReadFile(filepath.Join(dir, name))
	if err != nil {
		t.Fatalf("read %s: %v", name, err)
	}
	return string(content)
}

func TestSyncInstructions_AcceptsCRLFSource(t *testing.T) {
	dir := newRepo(t, strings.ReplaceAll(learnedRules+pendingRules, "\n", "\r\n"))
	if out, err := syncInstructions(dir); err != nil {
		t.Fatalf("make sync-instructions: %v\n%s", err, out)
	}
	index := read(t, dir, learnedCopy)
	for _, name := range []string{learnedCopy, "AGENTS.md"} {
		if content := read(t, dir, name); strings.Contains(content, "\r") {
			t.Errorf("%s contains carriage returns: %q", name, content)
		}
	}
	if want := "\n\n- Colon Outside\n- Colon Inside\n"; !strings.HasSuffix(index, want) {
		t.Errorf("index = %q, want it to end with %q", index, want)
	}
}

func TestSyncInstructions_GeneratesCopies(t *testing.T) {
	dir := newRepo(t, learnedRules+pendingRules)
	if out, err := syncInstructions(dir); err != nil {
		t.Fatalf("make sync-instructions: %v\n%s", err, out)
	}

	index := read(t, dir, learnedCopy)
	if !strings.Contains(index, "\n# Learned\n") {
		t.Errorf("index lost the source heading:\n%s", index)
	}
	if want := "\n\n- Colon Outside\n- Colon Inside\n"; !strings.HasSuffix(index, want) {
		t.Errorf("index = %q, want it to end with %q", index, want)
	}

	goOnly := "---\npaths:\n  - \"**/*.go\"\n---\n"
	goAndTestdata := "---\npaths:\n  - \"**/*.go\"\n  - \"**/testdata/**\"\n---\n"
	for name, prefix := range map[string]string{
		"ddd-architecture":    goOnly,
		"error-handling":      goOnly,
		"test-design":         goAndTestdata,
		"testing-performance": goAndTestdata,
		"language-policy":     "<!-- Generated from ",
		"agents":              "<!-- Generated from ",
	} {
		if got := read(t, dir, ".claude/rules/"+name+".md"); !strings.HasPrefix(got, prefix) {
			t.Errorf("%s starts with %q, want %q", name, got, prefix)
		}
	}
}

func TestSyncInstructions_RefusesUnreadableRulesAndKeepsPreviousCopy(t *testing.T) {
	tests := []struct {
		name    string
		learned string
	}{
		{"plain bullet", learnedRules + "- plain\n"},
		{"star bullet", learnedRules + "* **Star**: text\n"},
		{"indented bullet", learnedRules + "  - **Indented**: text\n"},
		{"numbered item", learnedRules + "1. **Numbered**: text\n"},
		{"no bullet", learnedRules + "**Title**: text\n"},
		{"no bullet before the first rule", "# Learned\n\n**Title**: text\n\n- **Rule**: text\n"},
		{"quoted rule", learnedRules + "> - **Title**: text\n"},
		{"continuation line", learnedRules + "more text\n"},
		{"title without colon", learnedRules + "- **Next** prose with **Example**: text\n"},
		{"empty title", learnedRules + "- ****: text\n"},
		{"blank title", learnedRules + "- ** **: text\n"},
		{"no text, colon outside", learnedRules + "- **Title**:\n"},
		{"no text, colon inside", learnedRules + "- **Title:**\n"},
		{"glob in the title", learnedRules + "- **Use `**/testdata/**` here**: text\n"},
		{"unclosed title", learnedRules + "- **Title: text\n"},
		{"similar pending heading", learnedRules + "\n## Pending changes\n\n- **Later**: text\n"},
		{"rule after the pending heading", learnedRules + pendingRules + "\n- **Later**: text\n"},
		{"rule between differently spaced pending headings", learnedRules + pendingRules + "\n- **Later**: text\n\n##  Pending Copilot Patterns\n"},
		{"indented rule between pending headings", learnedRules + "\n## Pending Copilot Patterns\n  - **Later**: text\n" + pendingRules},
		{"pending items between pending headings", learnedRules + pendingRules + pendingRules},
		{"missing heading", strings.TrimPrefix(learnedRules, "# Learned\n") + pendingRules},
		{"blank heading", strings.Replace(learnedRules, "# Learned", "# ", 1)},
		{"second heading", learnedRules + "# Another\n"},
		{"no rules", "# Learned\n" + pendingRules},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := newRepo(t, tt.learned)
			out, err := syncInstructions(dir)
			if err == nil {
				t.Errorf("make sync-instructions succeeded, want failure\n%s", out)
			}
			if !strings.Contains(out, "ERROR: ") {
				t.Errorf("output does not explain the failure:\n%s", out)
			}
			if got := read(t, dir, learnedCopy); got != "previous copy\n" {
				t.Errorf("previous copy was replaced with %q", got)
			}
		})
	}
}
