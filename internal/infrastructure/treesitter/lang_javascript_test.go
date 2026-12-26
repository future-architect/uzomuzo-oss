//go:build cgo

package treesitter

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"testing"

	domaindiet "github.com/future-architect/uzomuzo-oss/internal/domain/diet"
)

func TestAnalyzer_JSTSSourceExtensions(t *testing.T) {
	const controlPURL = "pkg:npm/p-control@1.0.0"
	tests := []struct {
		name         string
		filename     string
		code         string
		purl         string
		importPath   string
		typeOnlyPURL string
		typeOnlyPath string
		wantRead     bool
	}{
		{"CommonJS file", "index.cjs", "const p = require('p-cjs'); p.run();", "pkg:npm/p-cjs@1.0.0", "p-cjs", "", "", true},
		{"TypeScript ES module file", "index.mts", "import p from 'p-mts'; p.run();", "pkg:npm/p-mts@1.0.0", "p-mts", "", "", true},
		{"TypeScript CommonJS file", "index.cts", "const p = require('p-cts'); p.run();", "pkg:npm/p-cts@1.0.0", "p-cts", "", "", true},
		{"unsupported text file", "index.txt", "const p = require('p-text'); p.run();", "pkg:npm/p-text@1.0.0", "p-text", "", "", false},
		{"type-only import in TypeScript ES module file", "mixed.mts", "import type { T } from 'p-type'; import q from 'p-run'; q.run();", "pkg:npm/p-run@1.0.0", "p-run", "pkg:npm/p-type@1.0.0", "p-type", true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			if err := os.WriteFile(filepath.Join(dir, tt.filename), []byte(tt.code), 0o644); err != nil {
				t.Fatal(err)
			}
			importPaths := map[string][]string{tt.purl: {tt.importPath}}
			if tt.typeOnlyPURL != "" {
				importPaths[tt.typeOnlyPURL] = []string{tt.typeOnlyPath}
			}
			if !tt.wantRead {
				if err := os.WriteFile(filepath.Join(dir, "control.js"), []byte("const q = require('p-control'); q.run();"), 0o644); err != nil {
					t.Fatal(err)
				}
				importPaths[controlPURL] = []string{"p-control"}
			}
			analyzer := NewAnalyzer()
			t.Cleanup(analyzer.Close)
			result, err := analyzer.AnalyzeCoupling(context.Background(), dir, importPaths)
			if err != nil {
				t.Fatal(err)
			}
			if !tt.wantRead {
				if _, ok := result[tt.purl]; ok {
					t.Errorf("unexpected coupling for unsupported file %s", tt.filename)
				}
				if _, ok := result[controlPURL]; !ok {
					t.Error("expected coupling for supported control file")
				}
				return
			}
			ca, ok := result[tt.purl]
			if !ok {
				t.Fatalf("expected coupling for %s", tt.purl)
			}
			if ca.ImportFileCount != 1 || ca.CallSiteCount != 1 || ca.IsUnused {
				t.Errorf("coupling = (files %d, calls %d, unused %v), want (1, 1, false)", ca.ImportFileCount, ca.CallSiteCount, ca.IsUnused)
			}
			if tt.typeOnlyPURL != "" {
				if _, ok := result[tt.typeOnlyPURL]; ok {
					t.Errorf("unexpected coupling for type-only import %s", tt.typeOnlyPURL)
				}
			}
		})
	}
}

func TestAnalyzer_VueSvelteScriptBlocks(t *testing.T) {
	const controlPURL = "pkg:npm/p-control@1.0.0"
	// keptPURL is imported by the real script block of the "not read" cases,
	// so each also checks that skipping the markup did not drop that block.
	const keptPURL = "pkg:npm/p-kept@1.0.0"
	tests := []struct {
		name        string
		filename    string
		code        string
		purl        string
		importPath  string
		wantPresent bool
		wantFiles   int
		wantCalls   int
		wantUnused  bool
	}{
		{
			name:     "Vue script ignores template and style",
			filename: "App.vue",
			code:     "<template><div>{{ x }}</div></template><script>import p from 'p-vue'; export default { mounted() { p.run(); } }</script><style>.a{}</style>",
			purl:     "pkg:npm/p-vue@1.0.0", importPath: "p-vue", wantPresent: true, wantFiles: 1, wantCalls: 1,
		},
		{
			name:     "Vue TypeScript setup script",
			filename: "App.vue",
			code:     "<script setup lang=\"ts\">import { ref } from 'vue'; import p from 'p-vue-ts'; p.run();</script>",
			purl:     "pkg:npm/p-vue-ts@1.0.0", importPath: "p-vue-ts", wantPresent: true, wantFiles: 1, wantCalls: 1,
		},
		{
			name:     "Vue alias crosses script blocks",
			filename: "App.vue",
			code:     "<script lang=\"ts\">import p from 'p-both';</script><script setup lang=\"ts\">p.run();</script>",
			purl:     "pkg:npm/p-both@1.0.0", importPath: "p-both", wantPresent: true, wantFiles: 1, wantCalls: 1,
		},
		{
			name:     "Vue type-only import has no runtime coupling",
			filename: "App.vue",
			code:     "<script setup lang=\"ts\">import type { T } from 'p-type-only'; import q from 'p-kept'; const a: T = q.run();</script>",
			purl:     "pkg:npm/p-type-only@1.0.0", importPath: "p-type-only",
		},
		{
			name:     "Svelte alias crosses module and instance scripts",
			filename: "Comp.svelte",
			code:     "<script context=\"module\">import p from 'p-svelte-mod';</script><script>p.run();</script><h1>hi</h1>",
			purl:     "pkg:npm/p-svelte-mod@1.0.0", importPath: "p-svelte-mod", wantPresent: true, wantFiles: 1, wantCalls: 1,
		},
		{
			name:     "Svelte TypeScript require with single-quoted attribute",
			filename: "Comp.svelte",
			code:     "<script lang='ts'>const p = require('p-svelte-req'); p.run();</script>",
			purl:     "pkg:npm/p-svelte-req@1.0.0", importPath: "p-svelte-req", wantPresent: true, wantFiles: 1, wantCalls: 1,
		},
		{
			name:     "uppercase tag with unquoted language",
			filename: "Upper.vue",
			code:     "<SCRIPT LANG=ts>import p from 'p-upper'; p.run();</SCRIPT>",
			purl:     "pkg:npm/p-upper@1.0.0", importPath: "p-upper", wantPresent: true, wantFiles: 1, wantCalls: 1,
		},
		{
			name:     "unclosed script reads to file end",
			filename: "Open.vue",
			code:     "<template></template>\n<script>\nimport p from 'p-open';\np.run();\n",
			purl:     "pkg:npm/p-open@1.0.0", importPath: "p-open", wantPresent: true, wantFiles: 1, wantCalls: 1,
		},
		{
			name:     "script inside an HTML comment is not read",
			filename: "Commented.vue",
			code:     "<!-- <script>import p from 'p-commented'; p.run();</script> --><script>import q from 'p-kept'; q.run();</script>",
			purl:     "pkg:npm/p-commented@1.0.0", importPath: "p-commented",
		},
		{
			name:     "closing tag needs a delimiter after script",
			filename: "Scripture.vue",
			code:     "<script>const text = '</scripture>'; import p from 'p-scripture'; p.run();</script>",
			purl:     "pkg:npm/p-scripture@1.0.0", importPath: "p-scripture", wantPresent: true, wantFiles: 1, wantCalls: 1,
		},
		{
			name:     "line comment does not swallow the next script block",
			filename: "Adjacent.svelte",
			code:     "<script context=\"module\">// module comment</script><script>import p from 'p-adjacent'; p.run();</script>",
			purl:     "pkg:npm/p-adjacent@1.0.0", importPath: "p-adjacent", wantPresent: true, wantFiles: 1, wantCalls: 1,
		},
		{
			name:     "comment opener inside a quoted attribute does not hide scripts",
			filename: "QuotedAttr.vue",
			code:     "<template><div title=\"<!--\">text</div></template><script>import p from 'p-quoted-attr'; p.run();</script>",
			purl:     "pkg:npm/p-quoted-attr@1.0.0", importPath: "p-quoted-attr", wantPresent: true, wantFiles: 1, wantCalls: 1,
		},
		{
			name:     "script text inside a style body is not read",
			filename: "Styled.vue",
			code:     "<style>.a::before { content: \"<script>require('p-style')</script>\"; }</style><script>import q from 'p-kept'; q.run();</script>",
			purl:     "pkg:npm/p-style@1.0.0", importPath: "p-style",
		},
		{
			name:     "adjacent blocks stay separate statements",
			filename: "Statements.svelte",
			code:     "<script context=\"module\">import p from 'p-statements'; export const x = p</script><script>[1].forEach(() => {});</script>",
			purl:     "pkg:npm/p-statements@1.0.0", importPath: "p-statements", wantPresent: true, wantFiles: 1, wantCalls: 1,
		},
		{
			name:     "comment opener inside a Vue interpolation does not hide scripts",
			filename: "Interp.vue",
			code:     "<template><p>{{ '<!--' }}</p></template><script>import p from 'p-interp'; p.run();</script>",
			purl:     "pkg:npm/p-interp@1.0.0", importPath: "p-interp", wantPresent: true, wantFiles: 1, wantCalls: 1,
		},
		{
			name:     "script text inside a Svelte expression is not read",
			filename: "Expr.svelte",
			code:     "<script>import q from 'p-kept'; q.run();</script><p>{\"<script>require('p-expr')</script>\"}</p>",
			purl:     "pkg:npm/p-expr@1.0.0", importPath: "p-expr",
		},
		{
			name:     "comparison inside a Svelte attribute expression does not end the tag",
			filename: "Attr.svelte",
			code:     "<p title={1 > 0 ? '<!--' : ''}>t</p><p title={'it\\'s'}>u</p><script>import p from 'p-attr-expr'; p.run();</script>",
			purl:     "pkg:npm/p-attr-expr@1.0.0", importPath: "p-attr-expr", wantPresent: true, wantFiles: 1, wantCalls: 1,
		},
		{
			name:     "script text inside textarea and title is not read",
			filename: "Raw.vue",
			code:     "<template><textarea><script>require('p-raw')</script></textarea><title><script>require('p-raw')</script></title></template><script>import q from 'p-kept'; q.run();</script>",
			purl:     "pkg:npm/p-raw@1.0.0", importPath: "p-raw",
		},
		{
			name:     "literal brace in Vue template text is not an expression",
			filename: "LiteralBrace.vue",
			code:     "<template><p>{</p></template><script>import p from 'p-literal-brace'; p.run();</script><style>/* } */</style>",
			purl:     "pkg:npm/p-literal-brace@1.0.0", importPath: "p-literal-brace", wantPresent: true, wantFiles: 1, wantCalls: 1,
		},
		{
			name:     "Vue interpolation after an unmatched literal brace is still skipped",
			filename: "BraceThenInterp.vue",
			code:     "<template><p>{</p><p>{{ '<!--' }}</p></template><script>import p from 'p-brace-interp'; p.run();</script>",
			purl:     "pkg:npm/p-brace-interp@1.0.0", importPath: "p-brace-interp", wantPresent: true, wantFiles: 1, wantCalls: 1,
		},
		{
			name:     "Svelte block closer before a script",
			filename: "Blocks.svelte",
			code:     "<ul>{#if ok}<li>yes</li>{/if}</ul>\n<script>\n  import p from 'p-blocks';\n  p.run();\n</script>\n<p><b>ratio</b> {a / b}</p>",
			purl:     "pkg:npm/p-blocks@1.0.0", importPath: "p-blocks", wantPresent: true, wantFiles: 1, wantCalls: 1,
		},
		{
			name:     "postfix increment then division before a script",
			filename: "Divide.svelte",
			code:     "{n++ / 2}<script>import p from 'p-divide'; function f() { const x = 1 / 2; p.run(); }</script>",
			purl:     "pkg:npm/p-divide@1.0.0", importPath: "p-divide", wantPresent: true, wantFiles: 1, wantCalls: 1,
		},
		{
			name:     "Vue upper-case TITLE component with a closing tag in an interpolation",
			filename: "VueUpperTitle.vue",
			code:     "<template><TITLE>{{ \"</TITLE><!--\" }}</TITLE></template> <script setup>import TITLE from \"p-vue-upper-title\";</script> <!-- end -->",
			purl:     "pkg:npm/p-vue-upper-title@1.0.0", importPath: "p-vue-upper-title", wantPresent: true, wantFiles: 1, wantCalls: 0,
		},
		{
			name:     "Vue v-pre textarea followed by a comment holding its closing tag",
			filename: "VPreComment.vue",
			code:     "<template><textarea v-pre>{{</textarea><p>}}</p><!-- </textarea>{{ --></template><script setup>import p from \"p-vpre-comment\"; p.run(); const s = \"}}\";</script>",
			purl:     "pkg:npm/p-vpre-comment@1.0.0", importPath: "p-vpre-comment", wantPresent: true, wantFiles: 1, wantCalls: 1,
		},
		{
			name:     "Svelte title string then a regular expression with a brace",
			filename: "TitleThenRegex.svelte",
			code:     "<svelte:head><title>{\"</title>{\"}</title></svelte:head><p>{(/[{]/).test(\"\")}</p><script>import p from \"p-title-then-regex\"; p.run(); const r = /[}]/;</script>",
			purl:     "pkg:npm/p-title-then-regex@1.0.0", importPath: "p-title-then-regex", wantPresent: true, wantFiles: 1, wantCalls: 1,
		},
		{
			name:     "Vue v-pre textarea keeps its {{ as text",
			filename: "VPre.vue",
			code:     "<template><textarea v-pre>{{</textarea></template>\n<script setup>import p from \"p-vpre\"; p.run(); const s = \"}}\";</script>",
			purl:     "pkg:npm/p-vpre@1.0.0", importPath: "p-vpre", wantPresent: true, wantFiles: 1, wantCalls: 1,
		},
		{
			name:     "Svelte title expression with a brace in a regular expression",
			filename: "TitleRegex.svelte",
			code:     "<svelte:head><title>{(/[{]/).test(\"\")}</title></svelte:head>\n<script>import p from \"p-title-regex\";p.run();const r=/[}]/;</script>",
			purl:     "pkg:npm/p-title-regex@1.0.0", importPath: "p-title-regex", wantPresent: true, wantFiles: 1, wantCalls: 1,
		},
		{
			name:     "Svelte nested template literal with a backtick inside ${}",
			filename: "NestedTemplate.svelte",
			code:     "{`outer ${`}<!--`}`}\n<script>import p from \"p-nested-template\"; p.run();</script>\n<!-- end -->",
			purl:     "pkg:npm/p-nested-template@1.0.0", importPath: "p-nested-template", wantPresent: true, wantFiles: 1, wantCalls: 1,
		},
		{
			name:     "template literals nested past the depth bound",
			filename: "DeepTemplate.svelte",
			code:     "{" + strings.Repeat("`x${", 65) + "'ok'" + strings.Repeat("}`", 65) + "}\n{'<!--'}\n<script>import p from \"p-deep-template\"; p.run();</script>\n<!-- end -->",
			purl:     "pkg:npm/p-deep-template@1.0.0", importPath: "p-deep-template", wantPresent: true, wantFiles: 1, wantCalls: 1,
		},
		{
			name:     "brace in a string at the center of 65 nested template literals",
			filename: "BraceInDeepTemplate65.svelte",
			code:     "{" + strings.Repeat("`x${", 65) + "'{'" + strings.Repeat("}`", 65) + "}\n<script>import p from \"p-brace-deep\"; p.run();</script>\n{`}`}",
			purl:     "pkg:npm/p-brace-deep@1.0.0", importPath: "p-brace-deep", wantPresent: true, wantFiles: 1, wantCalls: 1,
		},
		{
			name:     "brace in a string at the center of 10000 nested template literals",
			filename: "BraceInDeepTemplate10000.svelte",
			code:     "{" + strings.Repeat("`x${", 10000) + "'{'" + strings.Repeat("}`", 10000) + "}\n<script>import p from \"p-brace-deep\"; p.run();</script>\n{`}`}",
			purl:     "pkg:npm/p-brace-deep@1.0.0", importPath: "p-brace-deep", wantPresent: true, wantFiles: 1, wantCalls: 1,
		},
		{
			name:     "line comment in ${} ends at CR",
			filename: "CRComment.svelte",
			code:     "{`outer ${ // comment\r 'ok' }`}\n{'<!--'}\n<script>import p from \"p-cr-comment\"; p.run();</script>\n<!-- end -->",
			purl:     "pkg:npm/p-cr-comment@1.0.0", importPath: "p-cr-comment", wantPresent: true, wantFiles: 1, wantCalls: 1,
		},
		{
			name:     "upper-case style closing tag hides its CSS",
			filename: "UpperStyle.vue",
			code:     "<style>.a{content:\"<script>require('p-upper-style')</script>\"}</STYLE>\n<script>import q from 'p-kept'; q.run();</script>",
			purl:     "pkg:npm/p-upper-style@1.0.0", importPath: "p-upper-style",
		},
		{
			name:     "script tag with an unclosed quote does not hide later scripts",
			filename: "BrokenScript.vue",
			code:     "<script lang=\"ts</script><script>import p from 'p-broken-script'; p.run()</script>",
			purl:     "pkg:npm/p-broken-script@1.0.0", importPath: "p-broken-script", wantPresent: true, wantFiles: 1, wantCalls: 1,
		},
		{
			name:     "brace in a comment does not end a Svelte expression",
			filename: "BlockComment.svelte",
			code:     "<p>{/* } */ '<!--'}</p>\n<script>import p from 'p-block-comment'; p.run();</script><!-- end -->",
			purl:     "pkg:npm/p-block-comment@1.0.0", importPath: "p-block-comment", wantPresent: true, wantFiles: 1, wantCalls: 1,
		},
		{
			name:     "tag with no closing bracket does not hide later scripts",
			filename: "Broken.vue",
			code:     "<p>x <y don't</p><script>import p from 'p-broken'; p.run()</script>",
			purl:     "pkg:npm/p-broken@1.0.0", importPath: "p-broken", wantPresent: true, wantFiles: 1, wantCalls: 1,
		},
		{
			name:     "Svelte upper-case TITLE is a component, not a raw-text tag",
			filename: "UpperTitle.svelte",
			code:     "<TITLE>{\"</TITLE><!--\"}</TITLE>\n<script>import TITLE from \"p-upper-title\";</script>\n<!-- end -->",
			purl:     "pkg:npm/p-upper-title@1.0.0", importPath: "p-upper-title", wantPresent: true, wantFiles: 1, wantCalls: 0,
		},
		{
			name:     "quoted self-closing marker after a quote with no close",
			filename: "QuotedSlash.vue",
			code:     "<x '<script data-x=\"/>\">import p from \"p-quoted-slash\";p.run()</script>",
			purl:     "pkg:npm/p-quoted-slash@1.0.0", importPath: "p-quoted-slash", wantPresent: true, wantFiles: 1, wantCalls: 1,
		},
		{
			name:     "quoted comment opener after a quote with no close",
			filename: "QuotedComment.vue",
			code:     "<x '<div title=\"<!--\"></div><script>import p from \"p-quoted-comment\";p.run()</script><!-- end -->",
			purl:     "pkg:npm/p-quoted-comment@1.0.0", importPath: "p-quoted-comment", wantPresent: true, wantFiles: 1, wantCalls: 1,
		},
		{
			name:     "markup outside script has no coupling",
			filename: "Markup.vue",
			code:     "<template><div>require('p-markup')</div></template><script>import q from 'p-kept'; q.run();</script>",
			purl:     "pkg:npm/p-markup@1.0.0", importPath: "p-markup",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			if err := os.WriteFile(filepath.Join(dir, tt.filename), []byte(tt.code), 0o644); err != nil {
				t.Fatal(err)
			}
			importPaths := map[string][]string{tt.purl: {tt.importPath}}
			if !tt.wantPresent {
				if err := os.WriteFile(filepath.Join(dir, "control.js"), []byte("const p = require('p-control'); p.run();"), 0o644); err != nil {
					t.Fatal(err)
				}
				importPaths[controlPURL] = []string{"p-control"}
				importPaths[keptPURL] = []string{"p-kept"}
			}

			analyzer := NewAnalyzer()
			t.Cleanup(analyzer.Close)
			result, err := analyzer.AnalyzeCoupling(context.Background(), dir, importPaths)
			if err != nil {
				t.Fatal(err)
			}
			if !tt.wantPresent {
				if _, ok := result[tt.purl]; ok {
					t.Errorf("unexpected coupling for %s", tt.purl)
				}
				control, ok := result[controlPURL]
				if !ok {
					t.Fatalf("missing control coupling for %s", controlPURL)
				}
				if control.ImportFileCount != 1 || control.CallSiteCount != 1 || control.IsUnused {
					t.Errorf("control coupling = (files %d, calls %d, unused %v), want (1, 1, false)", control.ImportFileCount, control.CallSiteCount, control.IsUnused)
				}
				kept, ok := result[keptPURL]
				if !ok {
					t.Fatalf("missing coupling for the real script's %s", keptPURL)
				}
				if kept.ImportFileCount != 1 || kept.CallSiteCount != 1 || kept.IsUnused {
					t.Errorf("kept coupling = (files %d, calls %d, unused %v), want (1, 1, false)", kept.ImportFileCount, kept.CallSiteCount, kept.IsUnused)
				}
				return
			}
			coupling, ok := result[tt.purl]
			if !ok {
				t.Fatalf("missing coupling for %s", tt.purl)
			}
			if coupling.ImportFileCount != tt.wantFiles {
				t.Errorf("ImportFileCount = %d, want %d", coupling.ImportFileCount, tt.wantFiles)
			}
			if coupling.CallSiteCount != tt.wantCalls {
				t.Errorf("CallSiteCount = %d, want %d", coupling.CallSiteCount, tt.wantCalls)
			}
			if coupling.IsUnused != tt.wantUnused {
				t.Errorf("IsUnused = %v, want %v", coupling.IsUnused, tt.wantUnused)
			}
		})
	}
}

// TestAnalyzer_SFCKnownLimitation pins documented limitations on valid
// input, where a used dependency is reported unused. See docs/diet.md.
func TestAnalyzer_SFCKnownLimitation(t *testing.T) {
	tests := []struct {
		name, filename, code, purl, importPath string
	}{
		{
			// The title body ends at the `</title>` inside the string, and the
			// `<!--` after it runs to the `-->` after the script.
			name:       "closing tag inside a title expression",
			filename:   "SvelteHeadTitle.svelte",
			code:       "<svelte:head><title>{\"</title><!--\"}</title></svelte:head> <script>import p from \"p-head-title\";p.run()</script> <!-- end -->",
			purl:       "pkg:npm/p-head-title@1.0.0",
			importPath: "p-head-title",
		},
		{
			// A `"` inside an expression in a quoted Svelte attribute ends the
			// attribute; the `<!--` after it runs to the `-->` after the script.
			name:       "Svelte quoted attribute holding an expression with a quote",
			filename:   "QuotedExprAttr.svelte",
			code:       "<div title=\"{ '\"> <!--' }\">x</div>\n<script>import p from \"p-quoted-expr-attr\"; p.run();</script>\n<!-- end -->",
			purl:       "pkg:npm/p-quoted-expr-attr@1.0.0",
			importPath: "p-quoted-expr-attr",
		},
		{
			// v-pre is not tracked: the `{{` is read as an interpolation that
			// ends at the `}}` inside the script.
			name:       "Vue v-pre {{ before a script holding }}",
			filename:   "VPre.vue",
			code:       "<template><p v-pre>{{</p></template>\n<script setup>import p from \"p-vpre-limit\"; p.run(); const s = \"}}\";</script>",
			purl:       "pkg:npm/p-vpre-limit@1.0.0",
			importPath: "p-vpre-limit",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			if err := os.WriteFile(filepath.Join(dir, tt.filename), []byte(tt.code), 0o644); err != nil {
				t.Fatal(err)
			}
			analyzer := NewAnalyzer()
			t.Cleanup(analyzer.Close)
			result, err := analyzer.AnalyzeCoupling(context.Background(), dir, map[string][]string{tt.purl: {tt.importPath}})
			if err != nil {
				t.Fatal(err)
			}
			if _, ok := result[tt.purl]; ok {
				t.Errorf("coupling found for %s; the limitation is gone, so update docs/diet.md and this test", tt.purl)
			}
		})
	}
}

func TestAnalyzer_JavaScript(t *testing.T) {
	dir := t.TempDir()
	err := os.WriteFile(filepath.Join(dir, "index.js"), []byte(`import axios from "axios";
import { readFile } from "fs";

axios.get("https://example.com");
axios.post("https://example.com");
`), 0644)
	if err != nil {
		t.Fatal(err)
	}

	analyzer := NewAnalyzer()
	t.Cleanup(analyzer.Close)
	importPaths := map[string][]string{
		"pkg:npm/axios@1.6.0": {"axios"},
	}
	result, err := analyzer.AnalyzeCoupling(context.Background(), dir, importPaths)
	if err != nil {
		t.Fatal(err)
	}

	ca, ok := result["pkg:npm/axios@1.6.0"]
	if !ok {
		t.Fatal("expected coupling analysis for axios")
	}

	if ca.ImportFileCount != 1 {
		t.Errorf("ImportFileCount = %d, want 1", ca.ImportFileCount)
	}
	if ca.CallSiteCount != 2 {
		t.Errorf("CallSiteCount = %d, want 2", ca.CallSiteCount)
	}
	if ca.APIBreadth != 2 {
		t.Errorf("APIBreadth = %d, want 2", ca.APIBreadth)
	}
}

func TestAnalyzer_TSXJSXComponentUsage(t *testing.T) {
	dir := t.TempDir()
	// Mix self-closing tags (<Camera />, <Camera />) and non-self-closing
	// tags (<ArrowRight>...</ArrowRight>) to cover both jsx_self_closing_element
	// and jsx_opening_element patterns. The closing tag should NOT be counted
	// as a separate call site.
	err := os.WriteFile(filepath.Join(dir, "App.tsx"), []byte(`import { Camera, ArrowRight } from "lucide-react";

function App() {
  return (
    <div>
      <Camera size={24} />
      <ArrowRight className="h-5">
        <span>Next</span>
      </ArrowRight>
      <Camera />
    </div>
  );
}
`), 0644)
	if err != nil {
		t.Fatal(err)
	}

	analyzer := NewAnalyzer()
	t.Cleanup(analyzer.Close)
	importPaths := map[string][]string{
		"pkg:npm/lucide-react@0.300.0": {"lucide-react"},
	}
	result, err := analyzer.AnalyzeCoupling(context.Background(), dir, importPaths)
	if err != nil {
		t.Fatal(err)
	}

	ca, ok := result["pkg:npm/lucide-react@0.300.0"]
	if !ok {
		t.Fatal("expected coupling analysis for lucide-react")
	}

	if ca.ImportFileCount != 1 {
		t.Errorf("ImportFileCount = %d, want 1", ca.ImportFileCount)
	}
	// 3 JSX usages: <Camera .../>, <ArrowRight>...</ArrowRight>, <Camera />
	// The non-self-closing <ArrowRight> counts once (opening element only).
	if ca.CallSiteCount != 3 {
		t.Errorf("CallSiteCount = %d, want 3", ca.CallSiteCount)
	}
	if ca.APIBreadth != 2 {
		t.Errorf("APIBreadth = %d, want 2", ca.APIBreadth)
	}
	wantSymbols := []string{"ArrowRight", "Camera"}
	sort.Strings(ca.Symbols)
	if len(ca.Symbols) != len(wantSymbols) {
		t.Errorf("Symbols = %v, want %v", ca.Symbols, wantSymbols)
	} else {
		for i, s := range ca.Symbols {
			if s != wantSymbols[i] {
				t.Errorf("Symbols[%d] = %q, want %q", i, s, wantSymbols[i])
			}
		}
	}
}

func TestAnalyzer_JSXComponentInJSX(t *testing.T) {
	dir := t.TempDir()
	err := os.WriteFile(filepath.Join(dir, "App.jsx"), []byte(`import { HiArrowUp } from "react-icons/hi";

function App() {
  return <HiArrowUp className="icon" />;
}
`), 0644)
	if err != nil {
		t.Fatal(err)
	}

	analyzer := NewAnalyzer()
	t.Cleanup(analyzer.Close)
	importPaths := map[string][]string{
		"pkg:npm/react-icons@4.0.0": {"react-icons"},
	}
	result, err := analyzer.AnalyzeCoupling(context.Background(), dir, importPaths)
	if err != nil {
		t.Fatal(err)
	}

	ca, ok := result["pkg:npm/react-icons@4.0.0"]
	if !ok {
		t.Fatal("expected coupling analysis for react-icons")
	}

	if ca.CallSiteCount != 1 {
		t.Errorf("CallSiteCount = %d, want 1", ca.CallSiteCount)
	}
	if ca.APIBreadth != 1 {
		t.Errorf("APIBreadth = %d, want 1", ca.APIBreadth)
	}
}

func TestAnalyzer_JSXMemberExpression(t *testing.T) {
	dir := t.TempDir()
	src := `import * as Icons from "lucide-react";
import Form from "react-bootstrap";

function App() {
    return (
        <div>
            <Icons.Camera size={24} />
            <Icons.Arrow>text</Icons.Arrow>
            <Form.Control type="text" />
        </div>
    );
}
`
	err := os.WriteFile(filepath.Join(dir, "App.tsx"), []byte(src), 0644)
	if err != nil {
		t.Fatal(err)
	}

	analyzer := NewAnalyzer()
	t.Cleanup(analyzer.Close)
	importPaths := map[string][]string{
		"pkg:npm/lucide-react@0.300.0":   {"lucide-react"},
		"pkg:npm/react-bootstrap@2.10.0": {"react-bootstrap"},
	}
	result, err := analyzer.AnalyzeCoupling(context.Background(), dir, importPaths)
	if err != nil {
		t.Fatal(err)
	}

	icons, ok := result["pkg:npm/lucide-react@0.300.0"]
	if !ok {
		t.Fatal("expected coupling analysis for lucide-react")
	}
	// Icons.Camera (self-closing, 1 member_expression) + Icons.Arrow (opening
	// + closing, 2 member_expression nodes) = 3 call sites via the generic
	// member_expression pattern. 2 distinct symbols: Camera, Arrow.
	if icons.CallSiteCount != 3 {
		t.Errorf("lucide-react CallSiteCount = %d, want 3", icons.CallSiteCount)
	}
	if icons.APIBreadth != 2 {
		t.Errorf("lucide-react APIBreadth = %d, want 2", icons.APIBreadth)
	}

	form, ok := result["pkg:npm/react-bootstrap@2.10.0"]
	if !ok {
		t.Fatal("expected coupling analysis for react-bootstrap")
	}
	// Form.Control (self-closing) = 1 call site, 1 symbol.
	if form.CallSiteCount != 1 {
		t.Errorf("react-bootstrap CallSiteCount = %d, want 1", form.CallSiteCount)
	}
	if form.APIBreadth != 1 {
		t.Errorf("react-bootstrap APIBreadth = %d, want 1", form.APIBreadth)
	}
}

func TestAnalyzer_JSCaseInsensitivePURL(t *testing.T) {
	dir := t.TempDir()
	// Source code uses mixed-case import path, but PURL (and hence importToPURL key)
	// is lowercased. The lookup must be case-insensitive.
	err := os.WriteFile(filepath.Join(dir, "index.ts"), []byte(`import MyLib from "MyLib";

MyLib.doSomething();
MyLib.doOther();
`), 0644)
	if err != nil {
		t.Fatal(err)
	}

	analyzer := NewAnalyzer()
	t.Cleanup(analyzer.Close)
	importPaths := map[string][]string{
		"pkg:npm/mylib@1.0.0": {"mylib"},
	}
	result, err := analyzer.AnalyzeCoupling(context.Background(), dir, importPaths)
	if err != nil {
		t.Fatal(err)
	}

	ca, ok := result["pkg:npm/mylib@1.0.0"]
	if !ok {
		t.Fatal("expected coupling analysis for case-mismatched JS import")
	}

	if ca.ImportFileCount != 1 {
		t.Errorf("ImportFileCount = %d, want 1", ca.ImportFileCount)
	}
	if ca.CallSiteCount != 2 {
		t.Errorf("CallSiteCount = %d, want 2", ca.CallSiteCount)
	}
	if ca.IsUnused {
		t.Error("IsUnused = true, want false")
	}
}

func TestAnalyzer_TypeScriptScopedNamespaceImport(t *testing.T) {
	dir := t.TempDir()
	err := os.WriteFile(filepath.Join(dir, "index.ts"), []byte(`import * as S3 from "@aws-sdk/client-s3";

S3.GetObjectCommand();
`), 0644)
	if err != nil {
		t.Fatal(err)
	}

	analyzer := NewAnalyzer()
	t.Cleanup(analyzer.Close)
	importPaths := map[string][]string{
		"pkg:npm/%40aws-sdk/client-s3@3.0.0": {"@aws-sdk/client-s3"},
	}
	result, err := analyzer.AnalyzeCoupling(context.Background(), dir, importPaths)
	if err != nil {
		t.Fatal(err)
	}

	ca, ok := result["pkg:npm/%40aws-sdk/client-s3@3.0.0"]
	if !ok {
		t.Fatal("expected coupling analysis for @aws-sdk/client-s3")
	}
	if ca.CallSiteCount != 1 {
		t.Errorf("CallSiteCount = %d, want 1", ca.CallSiteCount)
	}
}

func TestAnalyzer_JavaScriptNamedImport(t *testing.T) {
	dir := t.TempDir()
	// Named imports bring individual bindings into scope.
	// "import { useState, useEffect } from 'react'" allows bare calls like useState().
	err := os.WriteFile(filepath.Join(dir, "app.js"), []byte(`import { useState, useEffect, useCallback } from "react";
import axios from "axios";

const [count, setCount] = useState(0);
useEffect(() => { console.log("mounted"); });
useCallback(() => {}, []);

axios.get("https://api.example.com");
axios.post("https://api.example.com");
`), 0644)
	if err != nil {
		t.Fatal(err)
	}

	analyzer := NewAnalyzer()
	t.Cleanup(analyzer.Close)
	importPaths := map[string][]string{
		"pkg:npm/react@18.2.0": {"react"},
		"pkg:npm/axios@1.6.0":  {"axios"},
	}
	result, err := analyzer.AnalyzeCoupling(context.Background(), dir, importPaths)
	if err != nil {
		t.Fatal(err)
	}

	// React: 3 named import calls (useState, useEffect, useCallback)
	reactCA, ok := result["pkg:npm/react@18.2.0"]
	if !ok {
		t.Fatal("expected coupling analysis for react")
	}
	if reactCA.ImportFileCount != 1 {
		t.Errorf("react ImportFileCount = %d, want 1", reactCA.ImportFileCount)
	}
	if reactCA.CallSiteCount != 3 {
		t.Errorf("react CallSiteCount = %d, want 3", reactCA.CallSiteCount)
	}
	if reactCA.APIBreadth != 3 {
		t.Errorf("react APIBreadth = %d, want 3 (useState, useEffect, useCallback)", reactCA.APIBreadth)
	}

	// Axios: 2 member calls (axios.get, axios.post) — regression check for default imports
	axiosCA, ok := result["pkg:npm/axios@1.6.0"]
	if !ok {
		t.Fatal("expected coupling analysis for axios")
	}
	if axiosCA.CallSiteCount != 2 {
		t.Errorf("axios CallSiteCount = %d, want 2", axiosCA.CallSiteCount)
	}
}

func TestAnalyzer_JavaScriptAliasedNamedImport(t *testing.T) {
	dir := t.TempDir()
	// Aliased named import: import { x as y } should register "y", not "x".
	err := os.WriteFile(filepath.Join(dir, "app.js"), []byte(`import { useEffect as ue } from "react";

ue(() => {});
`), 0644)
	if err != nil {
		t.Fatal(err)
	}

	analyzer := NewAnalyzer()
	t.Cleanup(analyzer.Close)
	importPaths := map[string][]string{
		"pkg:npm/react@18.2.0": {"react"},
	}
	result, err := analyzer.AnalyzeCoupling(context.Background(), dir, importPaths)
	if err != nil {
		t.Fatal(err)
	}

	ca, ok := result["pkg:npm/react@18.2.0"]
	if !ok {
		t.Fatal("expected coupling analysis for react")
	}
	if ca.CallSiteCount != 1 {
		t.Errorf("CallSiteCount = %d, want 1", ca.CallSiteCount)
	}
}

func TestAnalyzer_JavaScriptCombinedDefaultAndNamespaceImport(t *testing.T) {
	dir := t.TempDir()
	// Combined import: both default and namespace bindings should be registered.
	err := os.WriteFile(filepath.Join(dir, "index.js"), []byte(`import cloud, * as cloudNS from "@strapi/plugin-cloud";

cloud.deploy();
cloudNS.status();
cloudNS.teardown();
`), 0644)
	if err != nil {
		t.Fatal(err)
	}

	analyzer := NewAnalyzer()
	t.Cleanup(analyzer.Close)
	importPaths := map[string][]string{
		"pkg:npm/%40strapi/plugin-cloud@1.0.0": {"@strapi/plugin-cloud"},
	}
	result, err := analyzer.AnalyzeCoupling(context.Background(), dir, importPaths)
	if err != nil {
		t.Fatal(err)
	}

	ca, ok := result["pkg:npm/%40strapi/plugin-cloud@1.0.0"]
	if !ok {
		t.Fatal("expected coupling analysis for @strapi/plugin-cloud")
	}
	if ca.CallSiteCount != 3 {
		t.Errorf("CallSiteCount = %d, want 3 (1 via default + 2 via namespace)", ca.CallSiteCount)
	}
	if ca.APIBreadth != 3 {
		t.Errorf("APIBreadth = %d, want 3", ca.APIBreadth)
	}
}

func TestAnalyzer_JSRequireCompoundPatterns(t *testing.T) {
	tests := []struct {
		name        string
		filename    string
		code        string
		importPaths map[string][]string
		purl        string
		wantImports int
		wantCalls   int
		wantBreadth int
	}{
		{
			name:     "ES default import with property access",
			filename: "index.js",
			code: `import followRedirects from 'follow-redirects';

followRedirects.http;
followRedirects.https;
`,
			importPaths: map[string][]string{
				"pkg:npm/follow-redirects@1.15.0": {"follow-redirects"},
			},
			purl:        "pkg:npm/follow-redirects@1.15.0",
			wantImports: 1,
			wantCalls:   2,
			wantBreadth: 2,
		},
		{
			// new FormData() is counted via new_expression, FormData.prototype via member_expression.
			name:     "ES default import with new and member access",
			filename: "index.js",
			code: `import FormData from 'form-data';

new FormData();
FormData.prototype;
`,
			importPaths: map[string][]string{
				"pkg:npm/form-data@4.0.0": {"form-data"},
			},
			purl:        "pkg:npm/form-data@4.0.0",
			wantImports: 1,
			wantCalls:   2,
			wantBreadth: 2,
		},
		{
			name:     "require with property access",
			filename: "index.js",
			code: `const globals = require('lodash-doc-globals');

globals.use();
`,
			importPaths: map[string][]string{
				"pkg:npm/lodash-doc-globals@1.0.0": {"lodash-doc-globals"},
			},
			purl:        "pkg:npm/lodash-doc-globals@1.0.0",
			wantImports: 1,
			wantCalls:   1,
			wantBreadth: 1,
		},
		{
			name:     "require in logical OR expression",
			filename: "index.js",
			code: `var QUnit = root.QUnit || require('qunit-extras');

QUnit.test();
QUnit.module();
`,
			importPaths: map[string][]string{
				"pkg:npm/qunit-extras@1.0.0": {"qunit-extras"},
			},
			purl:        "pkg:npm/qunit-extras@1.0.0",
			wantImports: 1,
			wantCalls:   2,
			wantBreadth: 2,
		},
		{
			name:     "require in ternary expression",
			filename: "index.js",
			code: `var lib = typeof window !== 'undefined' ? window.lib : require('my-lib');

lib.init();
`,
			importPaths: map[string][]string{
				"pkg:npm/my-lib@1.0.0": {"my-lib"},
			},
			purl:        "pkg:npm/my-lib@1.0.0",
			wantImports: 1,
			wantCalls:   1,
			wantBreadth: 1,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			err := os.WriteFile(filepath.Join(dir, tt.filename), []byte(tt.code), 0644)
			if err != nil {
				t.Fatal(err)
			}

			analyzer := NewAnalyzer()
			t.Cleanup(analyzer.Close)
			result, err := analyzer.AnalyzeCoupling(context.Background(), dir, tt.importPaths)
			if err != nil {
				t.Fatal(err)
			}

			ca, ok := result[tt.purl]
			if !ok {
				t.Fatalf("expected coupling analysis for %s", tt.purl)
			}

			if ca.ImportFileCount != tt.wantImports {
				t.Errorf("ImportFileCount = %d, want %d", ca.ImportFileCount, tt.wantImports)
			}
			if ca.CallSiteCount != tt.wantCalls {
				t.Errorf("CallSiteCount = %d, want %d", ca.CallSiteCount, tt.wantCalls)
			}
			if ca.APIBreadth != tt.wantBreadth {
				t.Errorf("APIBreadth = %d, want %d", ca.APIBreadth, tt.wantBreadth)
			}
		})
	}
}

func TestAnalyzer_TypeScriptNamedImportCallSites(t *testing.T) {
	tests := []struct {
		name        string
		code        string
		purl        string
		pkg         string
		wantCalls   int
		wantBreadth int
		wantSymbols []string
	}{
		{
			name: "named class import with constructor",
			code: `import { Mutex } from "async-mutex";

const mutex = new Mutex();
mutex.acquire();
`,
			purl:        "pkg:npm/async-mutex@0.4.0",
			pkg:         "async-mutex",
			wantCalls:   1,
			wantBreadth: 1,
			wantSymbols: []string{"Mutex"},
		},
		{
			name: "named export import used as value",
			code: `import { ATTR_SERVICE_NAME } from "@opentelemetry/semantic-conventions";

const config = {
  [ATTR_SERVICE_NAME]: "my-service",
};
`,
			purl:        "pkg:npm/%40opentelemetry/semantic-conventions@1.0.0",
			pkg:         "@opentelemetry/semantic-conventions",
			wantCalls:   1,
			wantBreadth: 1,
			wantSymbols: []string{"ATTR_SERVICE_NAME"},
		},
		{
			name: "named class import with new and method",
			code: `import { PrismaPg } from "@prisma/adapter-pg";

const adapter = new PrismaPg(pool);
`,
			purl:        "pkg:npm/%40prisma/adapter-pg@1.0.0",
			pkg:         "@prisma/adapter-pg",
			wantCalls:   1,
			wantBreadth: 1,
			wantSymbols: []string{"PrismaPg"},
		},
		{
			name: "multiple named imports with mixed usage",
			code: `import { EventEmitter, Transform, Readable } from "stream-utils";

const emitter = new EventEmitter();
const t = new Transform();
const data = Readable.from([1, 2, 3]);
`,
			purl:        "pkg:npm/stream-utils@1.0.0",
			pkg:         "stream-utils",
			wantCalls:   3,
			wantBreadth: 3,
			// EventEmitter/Transform from new_expression, "from" from Readable.from() member_expression
			wantSymbols: []string{"EventEmitter", "Transform", "from"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			if err := os.WriteFile(filepath.Join(dir, "app.ts"), []byte(tt.code), 0644); err != nil {
				t.Fatal(err)
			}

			analyzer := NewAnalyzer()
			t.Cleanup(analyzer.Close)
			importPaths := map[string][]string{
				tt.purl: {tt.pkg},
			}
			result, err := analyzer.AnalyzeCoupling(context.Background(), dir, importPaths)
			if err != nil {
				t.Fatal(err)
			}

			ca, ok := result[tt.purl]
			if !ok {
				t.Fatalf("expected coupling analysis for %s", tt.purl)
			}
			if ca.ImportFileCount != 1 {
				t.Errorf("ImportFileCount = %d, want 1", ca.ImportFileCount)
			}
			if ca.CallSiteCount != tt.wantCalls {
				t.Errorf("CallSiteCount = %d, want %d", ca.CallSiteCount, tt.wantCalls)
			}
			if ca.APIBreadth != tt.wantBreadth {
				t.Errorf("APIBreadth = %d, want %d", ca.APIBreadth, tt.wantBreadth)
			}

			sort.Strings(tt.wantSymbols)
			if len(ca.Symbols) != len(tt.wantSymbols) {
				t.Errorf("Symbols = %v, want %v", ca.Symbols, tt.wantSymbols)
			} else {
				for i, s := range ca.Symbols {
					if s != tt.wantSymbols[i] {
						t.Errorf("Symbols[%d] = %q, want %q", i, s, tt.wantSymbols[i])
					}
				}
			}
		})
	}
}

// TestAnalyzer_TypeScriptDefaultImportCall verifies that a default import binding
// used as a direct function call is detected as a call site.
// e.g., `import _generate from '@babel/generator'; _generate(ast);`
func TestAnalyzer_TypeScriptDefaultImportCall(t *testing.T) {
	dir := t.TempDir()
	err := os.WriteFile(filepath.Join(dir, "codegen.ts"), []byte(`import _generate from '@babel/generator';

const result = _generate(ast, { comments: true });
`), 0644)
	if err != nil {
		t.Fatal(err)
	}

	analyzer := NewAnalyzer()
	t.Cleanup(analyzer.Close)
	importPaths := map[string][]string{
		"pkg:npm/%40babel/generator@7.0.0": {"@babel/generator"},
	}
	result, err := analyzer.AnalyzeCoupling(context.Background(), dir, importPaths)
	if err != nil {
		t.Fatal(err)
	}

	ca, ok := result["pkg:npm/%40babel/generator@7.0.0"]
	if !ok {
		t.Fatal("expected coupling analysis for @babel/generator")
	}
	if ca.ImportFileCount != 1 {
		t.Errorf("ImportFileCount = %d, want 1", ca.ImportFileCount)
	}
	if ca.CallSiteCount < 1 {
		t.Errorf("CallSiteCount = %d, want >= 1", ca.CallSiteCount)
	}
}

// TestAnalyzer_TypeScriptSideEffectImport verifies that a bare side-effect import
// (`import 'reflect-metadata'`) is tracked as used (not classified as unused).
func TestAnalyzer_TypeScriptSideEffectImport(t *testing.T) {
	dir := t.TempDir()
	err := os.WriteFile(filepath.Join(dir, "bootstrap.ts"), []byte(`import 'reflect-metadata';

// No bindings — this is a side-effect-only import (polyfill registration).
`), 0644)
	if err != nil {
		t.Fatal(err)
	}

	analyzer := NewAnalyzer()
	t.Cleanup(analyzer.Close)
	importPaths := map[string][]string{
		"pkg:npm/reflect-metadata@0.1.13": {"reflect-metadata"},
	}
	result, err := analyzer.AnalyzeCoupling(context.Background(), dir, importPaths)
	if err != nil {
		t.Fatal(err)
	}

	ca, ok := result["pkg:npm/reflect-metadata@0.1.13"]
	if !ok {
		t.Fatal("expected coupling analysis for reflect-metadata")
	}
	if ca.ImportFileCount != 1 {
		t.Errorf("ImportFileCount = %d, want 1", ca.ImportFileCount)
	}
	if ca.IsUnused {
		t.Error("IsUnused = true, want false (side-effect import should not be classified as unused)")
	}
	if !ca.HasBlankImport {
		t.Error("HasBlankImport = false, want true (side-effect import analogous to Go blank import)")
	}
}

// TestAnalyzer_TypeScriptImportTypeExclusion verifies that all forms of TypeScript
// `import type` statements are excluded from coupling analysis. Type-only imports
// are erased at compile time and produce no runtime code, so counting them inflates
// IBNC (imports-but-no-calls). Closes #268.
func TestAnalyzer_TypeScriptImportTypeExclusion(t *testing.T) {
	tests := []struct {
		name            string
		filename        string
		code            string
		importPaths     map[string][]string
		purlToCheck     string
		wantNoResult    bool // true if we expect no coupling result
		wantImportFiles int
		wantCallSites   int
	}{
		{
			name:     "import type with named imports excluded",
			filename: "types.ts",
			code: `import type { Foo, Bar } from "some-lib";

const x: Foo = {} as any;
`,
			importPaths: map[string][]string{
				"pkg:npm/some-lib@1.0.0": {"some-lib"},
			},
			purlToCheck:  "pkg:npm/some-lib@1.0.0",
			wantNoResult: true,
		},
		{
			// Exact pattern from strapi: import type { Core, UID } from '@strapi/types'
			name:     "import type scoped package excluded (strapi pattern)",
			filename: "register.ts",
			code: `import type { Core, UID } from "@strapi/types";

// Type-only — no runtime coupling
`,
			importPaths: map[string][]string{
				"pkg:npm/%40strapi/types@1.0.0": {"@strapi/types"},
			},
			purlToCheck:  "pkg:npm/%40strapi/types@1.0.0",
			wantNoResult: true,
		},
		{
			name:     "import type default import excluded",
			filename: "types.ts",
			code: `import type Foo from "some-lib";

const x: Foo = {} as any;
`,
			importPaths: map[string][]string{
				"pkg:npm/some-lib@1.0.0": {"some-lib"},
			},
			purlToCheck:  "pkg:npm/some-lib@1.0.0",
			wantNoResult: true,
		},
		{
			// Empty type import used for module augmentation
			name:     "import type empty braces excluded",
			filename: "augment.ts",
			code: `import type {} from "@strapi/types";
`,
			importPaths: map[string][]string{
				"pkg:npm/%40strapi/types@1.0.0": {"@strapi/types"},
			},
			purlToCheck:  "pkg:npm/%40strapi/types@1.0.0",
			wantNoResult: true,
		},
		{
			// Mixed import: `import { type X, Y }` has a runtime binding Y,
			// so the import should still count.
			name:     "mixed import with inline type specifier still counted",
			filename: "app.ts",
			code: `import { type Config, createApp } from "some-framework";

createApp();
`,
			importPaths: map[string][]string{
				"pkg:npm/some-framework@1.0.0": {"some-framework"},
			},
			purlToCheck:     "pkg:npm/some-framework@1.0.0",
			wantNoResult:    false,
			wantImportFiles: 1,
			wantCallSites:   1,
		},
		{
			name:     "regular named import unaffected",
			filename: "app.ts",
			code: `import { useState } from "react";

useState(0);
`,
			importPaths: map[string][]string{
				"pkg:npm/react@18.0.0": {"react"},
			},
			purlToCheck:     "pkg:npm/react@18.0.0",
			wantNoResult:    false,
			wantImportFiles: 1,
			wantCallSites:   1,
		},
		{
			// Type-only and regular import of different packages in the same file.
			// Only the runtime import should produce coupling.
			name:     "type-only and regular import coexist in same file",
			filename: "mixed.ts",
			code: `import type { Foo } from "type-only-pkg";
import { bar } from "runtime-pkg";

bar();
`,
			importPaths: map[string][]string{
				"pkg:npm/type-only-pkg@1.0.0": {"type-only-pkg"},
				"pkg:npm/runtime-pkg@1.0.0":   {"runtime-pkg"},
			},
			purlToCheck:  "pkg:npm/type-only-pkg@1.0.0",
			wantNoResult: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			err := os.WriteFile(filepath.Join(dir, tt.filename), []byte(tt.code), 0644)
			if err != nil {
				t.Fatal(err)
			}

			analyzer := NewAnalyzer()
			t.Cleanup(analyzer.Close)
			result, err := analyzer.AnalyzeCoupling(context.Background(), dir, tt.importPaths)
			if err != nil {
				t.Fatal(err)
			}

			if tt.wantNoResult {
				ca, ok := result[tt.purlToCheck]
				if ok {
					t.Errorf("expected no coupling for type-only import, got ImportFileCount=%d CallSiteCount=%d",
						ca.ImportFileCount, ca.CallSiteCount)
				}

				// Verify that other (runtime) imports in the same file still produce coupling.
				for purl := range tt.importPaths {
					if purl == tt.purlToCheck {
						continue
					}
					if rca, rok := result[purl]; !rok {
						t.Errorf("expected coupling for runtime import %s, got no result", purl)
					} else if rca.ImportFileCount == 0 {
						t.Errorf("expected ImportFileCount > 0 for runtime import %s, got 0", purl)
					}
				}
				return
			}

			ca, ok := result[tt.purlToCheck]
			if !ok {
				t.Fatalf("expected coupling analysis for %s", tt.purlToCheck)
			}
			if ca.ImportFileCount != tt.wantImportFiles {
				t.Errorf("ImportFileCount = %d, want %d", ca.ImportFileCount, tt.wantImportFiles)
			}
			if ca.CallSiteCount != tt.wantCallSites {
				t.Errorf("CallSiteCount = %d, want %d", ca.CallSiteCount, tt.wantCallSites)
			}
		})
	}
}

// TestAnalyzer_JSConditionalRequire verifies that require() calls inside
// try/catch and switch/case blocks are correctly detected. Closes #260.
func TestAnalyzer_JSConditionalRequire(t *testing.T) {
	tests := []struct {
		name        string
		filename    string
		code        string
		importPaths map[string][]string
		purl        string
		wantImports int
		wantCalls   int
		wantBlank   bool
	}{
		{
			name:     "require inside try/catch block",
			filename: "db.js",
			code: `try {
  var pg = require('pg');
  pg.connect('postgres://localhost/mydb');
} catch(e) {
  console.log('pg not available');
}
`,
			importPaths: map[string][]string{
				"pkg:npm/pg@8.0.0": {"pg"},
			},
			purl:        "pkg:npm/pg@8.0.0",
			wantImports: 1,
			wantCalls:   1,
			wantBlank:   false,
		},
		{
			name:     "require inside switch/case block",
			filename: "driver.js",
			code: `switch (dbType) {
  case 'pg':
    var driver = require('pg');
    driver.Pool();
    break;
  case 'mysql':
    break;
}
`,
			importPaths: map[string][]string{
				"pkg:npm/pg@8.0.0": {"pg"},
			},
			purl:        "pkg:npm/pg@8.0.0",
			wantImports: 1,
			wantCalls:   1,
			wantBlank:   false,
		},
		{
			name:     "bare require inside try/catch (side-effect)",
			filename: "polyfill.js",
			code: `try {
  require('optional-polyfill');
} catch(e) {}
`,
			importPaths: map[string][]string{
				"pkg:npm/optional-polyfill@1.0.0": {"optional-polyfill"},
			},
			purl:        "pkg:npm/optional-polyfill@1.0.0",
			wantImports: 1,
			wantCalls:   1, // baseline for blank/side-effect import (#261)
			wantBlank:   true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			err := os.WriteFile(filepath.Join(dir, tt.filename), []byte(tt.code), 0644)
			if err != nil {
				t.Fatal(err)
			}

			analyzer := NewAnalyzer()
			t.Cleanup(analyzer.Close)
			result, err := analyzer.AnalyzeCoupling(context.Background(), dir, tt.importPaths)
			if err != nil {
				t.Fatal(err)
			}

			ca, ok := result[tt.purl]
			if !ok {
				t.Fatalf("expected coupling analysis for %s", tt.purl)
			}

			if ca.ImportFileCount != tt.wantImports {
				t.Errorf("ImportFileCount = %d, want %d", ca.ImportFileCount, tt.wantImports)
			}
			if ca.CallSiteCount != tt.wantCalls {
				t.Errorf("CallSiteCount = %d, want %d", ca.CallSiteCount, tt.wantCalls)
			}
			if ca.HasBlankImport != tt.wantBlank {
				t.Errorf("HasBlankImport = %v, want %v", ca.HasBlankImport, tt.wantBlank)
			}
			if ca.IsUnused {
				t.Error("IsUnused = true, want false")
			}
		})
	}
}

// TestAnalyzer_JSBareIdentifierUsage verifies that imported constants used as
// bare identifiers (not in function calls or member expressions) are counted
// as call sites. Closes #278.
func TestAnalyzer_JSBareIdentifierUsage(t *testing.T) {
	tests := []struct {
		name        string
		filename    string
		code        string
		importPaths map[string][]string
		purl        string
		wantCalls   int
		wantBreadth int
	}{
		{
			name:     "constant in if condition",
			filename: "app.js",
			code: `import { DEV } from 'esm-env';

if (DEV) {
  console.log('dev mode');
}
`,
			importPaths: map[string][]string{
				"pkg:npm/esm-env@1.0.0": {"esm-env"},
			},
			purl:        "pkg:npm/esm-env@1.0.0",
			wantCalls:   1,
			wantBreadth: 1,
		},
		{
			name:     "constant in ternary condition",
			filename: "app.js",
			code: `import { DEV } from 'esm-env';

const url = DEV ? 'http://localhost' : 'https://prod.com';
`,
			importPaths: map[string][]string{
				"pkg:npm/esm-env@1.0.0": {"esm-env"},
			},
			purl:        "pkg:npm/esm-env@1.0.0",
			wantCalls:   1,
			wantBreadth: 1,
		},
		{
			name:     "constant in binary expression",
			filename: "app.js",
			code: `import { DEV } from 'esm-env';

const debug = DEV && true;
`,
			importPaths: map[string][]string{
				"pkg:npm/esm-env@1.0.0": {"esm-env"},
			},
			purl:        "pkg:npm/esm-env@1.0.0",
			wantCalls:   1,
			wantBreadth: 1,
		},
		{
			name:     "constant assigned to variable",
			filename: "config.js",
			code: `import { DEV } from 'esm-env';

const isDev = DEV;
`,
			importPaths: map[string][]string{
				"pkg:npm/esm-env@1.0.0": {"esm-env"},
			},
			purl:        "pkg:npm/esm-env@1.0.0",
			wantCalls:   1,
			wantBreadth: 1,
		},
		{
			name:     "constant in return statement",
			filename: "helper.js",
			code: `import { DEV } from 'esm-env';

function isDev() {
  return DEV;
}
`,
			importPaths: map[string][]string{
				"pkg:npm/esm-env@1.0.0": {"esm-env"},
			},
			purl:        "pkg:npm/esm-env@1.0.0",
			wantCalls:   1,
			wantBreadth: 1,
		},
		{
			name:     "constant in assignment RHS",
			filename: "config.js",
			code: `import { DEV } from 'esm-env';

let mode;
mode = DEV;
`,
			importPaths: map[string][]string{
				"pkg:npm/esm-env@1.0.0": {"esm-env"},
			},
			purl:        "pkg:npm/esm-env@1.0.0",
			wantCalls:   1,
			wantBreadth: 1,
		},
		{
			name:     "multiple bare identifier patterns combined",
			filename: "complex.js",
			code: `import { DEV, BROWSER } from 'esm-env';

if (DEV) {
  console.log('dev');
}
const isBrowser = BROWSER;
`,
			importPaths: map[string][]string{
				"pkg:npm/esm-env@1.0.0": {"esm-env"},
			},
			purl:        "pkg:npm/esm-env@1.0.0",
			wantCalls:   2,
			wantBreadth: 2,
		},
		{
			name:     "non-imported identifier not counted",
			filename: "app.js",
			code: `import { DEV } from 'esm-env';

if (DEV) {
  console.log('dev');
}
const x = UNRELATED_CONST;
`,
			importPaths: map[string][]string{
				"pkg:npm/esm-env@1.0.0": {"esm-env"},
			},
			purl:        "pkg:npm/esm-env@1.0.0",
			wantCalls:   1,
			wantBreadth: 1,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			err := os.WriteFile(filepath.Join(dir, tt.filename), []byte(tt.code), 0644)
			if err != nil {
				t.Fatal(err)
			}

			analyzer := NewAnalyzer()
			t.Cleanup(analyzer.Close)
			result, err := analyzer.AnalyzeCoupling(context.Background(), dir, tt.importPaths)
			if err != nil {
				t.Fatal(err)
			}

			ca, ok := result[tt.purl]
			if !ok {
				t.Fatalf("expected coupling analysis for %s", tt.purl)
			}

			if ca.CallSiteCount != tt.wantCalls {
				t.Errorf("CallSiteCount = %d, want %d", ca.CallSiteCount, tt.wantCalls)
			}
			if ca.APIBreadth != tt.wantBreadth {
				t.Errorf("APIBreadth = %d, want %d", ca.APIBreadth, tt.wantBreadth)
			}
			if ca.HasBlankImport {
				t.Error("HasBlankImport = true, want false (named import, not side-effect)")
			}
			if ca.IsUnused {
				t.Error("IsUnused = true, want false")
			}
		})
	}
}

func TestAnalyzer_CJSDestructuredRequire(t *testing.T) {
	tests := []struct {
		name        string
		filename    string
		code        string
		importPaths map[string][]string
		purl        string
		wantImports int
		wantCalls   int
		wantBreadth int
		wantSymbols []string
	}{
		{
			name:     "shorthand destructuring: const { X } = require('pkg')",
			filename: "index.js",
			code: `const { RawSource, ConcatSource } = require("webpack-sources");

const x = new RawSource("hello");
`,
			importPaths: map[string][]string{
				"pkg:npm/webpack-sources@3.0.0": {"webpack-sources"},
			},
			purl:        "pkg:npm/webpack-sources@3.0.0",
			wantImports: 1,
			wantCalls:   1,
			wantBreadth: 1,
			wantSymbols: []string{"RawSource"},
		},
		{
			name:     "renamed destructuring: const { X: alias } = require('pkg')",
			filename: "index.js",
			code: `const { Tapable: tap } = require("tapable");

tap.init();
tap.run();
`,
			importPaths: map[string][]string{
				"pkg:npm/tapable@2.0.0": {"tapable"},
			},
			purl:        "pkg:npm/tapable@2.0.0",
			wantImports: 1,
			wantCalls:   2,
			wantBreadth: 2,
			wantSymbols: []string{"init", "run"},
		},
		{
			name:     "multiple destructured bindings with usage",
			filename: "index.js",
			code: `const { join, resolve, basename } = require("path");

const p = join("a", "b");
const abs = resolve(".");
const name = basename("/foo/bar.txt");
`,
			importPaths: map[string][]string{
				"pkg:npm/path@1.0.0": {"path"},
			},
			purl:        "pkg:npm/path@1.0.0",
			wantImports: 1,
			wantCalls:   3,
			wantBreadth: 3,
			wantSymbols: []string{"basename", "join", "resolve"},
		},
		{
			name:     "member of require bound to a variable: const x = require('pkg').default (#543)",
			filename: "index.js",
			code: `const ipc = require("node-ipc").default;

ipc.config.id = "broker";
ipc.serve(() => {});
ipc.server.start();
`,
			importPaths: map[string][]string{
				"pkg:npm/node-ipc@10.1.0": {"node-ipc"},
			},
			purl:        "pkg:npm/node-ipc@10.1.0",
			wantImports: 1,
			wantCalls:   3,
			wantBreadth: 3,
			wantSymbols: []string{"config", "serve", "server"},
		},
		{
			name:     "named member of require bound to a variable: const post = require('pkg').post (#543)",
			filename: "index.js",
			code: `const post = require("request").post;

post({ url: "https://a.example" });
post({ url: "https://b.example" });
`,
			importPaths: map[string][]string{
				"pkg:npm/request@2.88.2": {"request"},
			},
			purl:        "pkg:npm/request@2.88.2",
			wantImports: 1,
			wantCalls:   2,
			wantBreadth: 1,
			wantSymbols: []string{"post"},
		},
		{
			name:     "nested member chain of require bound to a variable",
			filename: "index.js",
			code: `const sub = require("deep-pkg").api.v2;

sub.run();
`,
			importPaths: map[string][]string{
				"pkg:npm/deep-pkg@1.0.0": {"deep-pkg"},
			},
			purl:        "pkg:npm/deep-pkg@1.0.0",
			wantImports: 1,
			wantCalls:   1,
			wantBreadth: 1,
			wantSymbols: []string{"run"},
		},
		{
			name:     "member of require in a compound fallback: var X = root.X || require('pkg').X",
			filename: "index.js",
			code: `var Hammer = window.Hammer || require("hammerjs").default;

Hammer.on("tap");
`,
			importPaths: map[string][]string{
				"pkg:npm/hammerjs@2.0.8": {"hammerjs"},
			},
			purl:        "pkg:npm/hammerjs@2.0.8",
			wantImports: 1,
			wantCalls:   1,
			wantBreadth: 1,
			wantSymbols: []string{"on"},
		},
		{
			name:     "member of require on the right of && and in a ternary branch is bound",
			filename: "index.js",
			code: `const a = ready && require("ready-pkg").api;
a.run();
const b = useNew ? require("ready-pkg").next : legacy;
b.start();
`,
			importPaths: map[string][]string{
				"pkg:npm/ready-pkg@1.0.0": {"ready-pkg"},
			},
			purl:        "pkg:npm/ready-pkg@1.0.0",
			wantImports: 1,
			wantCalls:   2,
			wantBreadth: 2,
			wantSymbols: []string{"run", "start"},
		},
		{
			name:     "parenthesized member of require is bound",
			filename: "index.js",
			code: `const p = (require("paren-pkg").api);
p.call();
`,
			importPaths: map[string][]string{
				"pkg:npm/paren-pkg@1.0.0": {"paren-pkg"},
			},
			purl:        "pkg:npm/paren-pkg@1.0.0",
			wantImports: 1,
			wantCalls:   1,
			wantBreadth: 1,
			wantSymbols: []string{"call"},
		},
		{
			name:     "member of require in a ?? fallback is bound",
			filename: "index.js",
			code: `const c = globalThis.cfg ?? require("cfg-pkg").defaults;
c.load();
`,
			importPaths: map[string][]string{
				"pkg:npm/cfg-pkg@1.0.0": {"cfg-pkg"},
			},
			purl:        "pkg:npm/cfg-pkg@1.0.0",
			wantImports: 1,
			wantCalls:   1,
			wantBreadth: 1,
			wantSymbols: []string{"load"},
		},
		{
			name:     "member of require assigned to an object property",
			filename: "index.js",
			code: `const deps = {};
deps.ipc = require("node-ipc").default;

deps.ipc.serve(() => {});
`,
			importPaths: map[string][]string{
				"pkg:npm/node-ipc@10.1.0": {"node-ipc"},
			},
			purl:        "pkg:npm/node-ipc@10.1.0",
			wantImports: 1,
			wantCalls:   1,
			wantBreadth: 1,
			wantSymbols: []string{"serve"},
		},
		{
			name:     "simple CJS require still works alongside destructured",
			filename: "index.js",
			code: `const axios = require("axios");

axios.get("https://example.com");
axios.post("https://example.com");
`,
			importPaths: map[string][]string{
				"pkg:npm/axios@1.6.0": {"axios"},
			},
			purl:        "pkg:npm/axios@1.6.0",
			wantImports: 1,
			wantCalls:   2,
			wantBreadth: 2,
			wantSymbols: []string{"get", "post"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			err := os.WriteFile(filepath.Join(dir, tt.filename), []byte(tt.code), 0644)
			if err != nil {
				t.Fatal(err)
			}

			analyzer := NewAnalyzer()
			t.Cleanup(analyzer.Close)
			result, err := analyzer.AnalyzeCoupling(context.Background(), dir, tt.importPaths)
			if err != nil {
				t.Fatal(err)
			}

			ca, ok := result[tt.purl]
			if !ok {
				t.Fatalf("expected coupling analysis for %s", tt.purl)
			}

			if ca.ImportFileCount != tt.wantImports {
				t.Errorf("ImportFileCount = %d, want %d", ca.ImportFileCount, tt.wantImports)
			}
			if ca.CallSiteCount != tt.wantCalls {
				t.Errorf("CallSiteCount = %d, want %d", ca.CallSiteCount, tt.wantCalls)
			}
			if ca.APIBreadth != tt.wantBreadth {
				t.Errorf("APIBreadth = %d, want %d", ca.APIBreadth, tt.wantBreadth)
			}

			sort.Strings(tt.wantSymbols)
			if len(ca.Symbols) != len(tt.wantSymbols) {
				t.Errorf("Symbols = %v, want %v", ca.Symbols, tt.wantSymbols)
			} else {
				for i, s := range ca.Symbols {
					if s != tt.wantSymbols[i] {
						t.Errorf("Symbols[%d] = %q, want %q", i, s, tt.wantSymbols[i])
					}
				}
			}
		})
	}
}

func TestAnalyzer_JSInlineRequireCallSites(t *testing.T) {
	tests := []struct {
		name         string
		filename     string
		code         string
		importPaths  map[string][]string
		purl         string
		wantImports  int
		wantCalls    int
		wantIsUnused bool
		wantBlank    bool
		wantBreadth  int
		wantNoResult bool // true if we expect no coupling result for the PURL
	}{
		{
			name:     "chained property access: require('pkg').method()",
			filename: "index.js",
			code: `var html = require('dom-serialize').serializeDocument(document);
`,
			importPaths: map[string][]string{
				"pkg:npm/dom-serialize@2.0.0": {"dom-serialize"},
			},
			purl:         "pkg:npm/dom-serialize@2.0.0",
			wantImports:  1,
			wantCalls:    1, // baseline for blank/side-effect import (#261)
			wantIsUnused: false,
			wantBlank:    true,
			wantBreadth:  0,
		},
		{
			name:     "immediate invocation: require('pkg')()",
			filename: "index.js",
			code: `require('browser-stdout')();
`,
			importPaths: map[string][]string{
				"pkg:npm/browser-stdout@1.3.1": {"browser-stdout"},
			},
			purl:         "pkg:npm/browser-stdout@1.3.1",
			wantImports:  1,
			wantCalls:    1, // baseline for blank/side-effect import (#261)
			wantIsUnused: false,
			wantBlank:    true,
			wantBreadth:  0,
		},
		{
			name:     "bare side-effect require: require('pkg')",
			filename: "index.js",
			code: `require('side-effect-only');
`,
			importPaths: map[string][]string{
				"pkg:npm/side-effect-only@1.0.0": {"side-effect-only"},
			},
			purl:         "pkg:npm/side-effect-only@1.0.0",
			wantImports:  1,
			wantCalls:    1, // baseline for blank/side-effect import (#261)
			wantIsUnused: false,
			wantBlank:    true,
			wantBreadth:  0,
		},
		{
			name:     "normal require with variable binding still works",
			filename: "index.js",
			code: `const serialize = require('dom-serialize');

serialize(document);
`,
			importPaths: map[string][]string{
				"pkg:npm/dom-serialize@2.0.0": {"dom-serialize"},
			},
			purl:         "pkg:npm/dom-serialize@2.0.0",
			wantImports:  1,
			wantCalls:    1,
			wantIsUnused: false,
			wantBlank:    false,
			wantBreadth:  1,
		},
		{
			name:     "member of require bound to a variable that is never called keeps the usage baseline (#543)",
			filename: "index.js",
			code: `var version = require('some-pkg').version;
console.log(version);
`,
			importPaths: map[string][]string{
				"pkg:npm/some-pkg@1.0.0": {"some-pkg"},
			},
			purl:         "pkg:npm/some-pkg@1.0.0",
			wantImports:  1,
			wantCalls:    1, // the member read is a use the call-site queries cannot see
			wantIsUnused: false,
			wantBlank:    true,
			wantBreadth:  0,
		},
		{
			name:     "member of require used only in a ternary condition is not an alias",
			filename: "index.js",
			code: `const local = () => 1;
const other = () => 2;
const x = require('some-pkg').enabled ? local : other;
x();
x();
`,
			importPaths: map[string][]string{
				"pkg:npm/some-pkg@1.0.0": {"some-pkg"},
			},
			purl:         "pkg:npm/some-pkg@1.0.0",
			wantImports:  1,
			wantCalls:    1, // baseline only; x() calls local/other, not the package
			wantIsUnused: false,
			wantBlank:    true,
			wantBreadth:  0,
		},
		{
			name:     "member of require on the left of && is not an alias",
			filename: "index.js",
			code: `const local = () => 1;
const x = require('some-pkg').flag && local;
x();
x();
`,
			importPaths: map[string][]string{
				"pkg:npm/some-pkg@1.0.0": {"some-pkg"},
			},
			purl:         "pkg:npm/some-pkg@1.0.0",
			wantImports:  1,
			wantCalls:    1, // baseline only; x is local when the flag is truthy
			wantIsUnused: false,
			wantBlank:    true,
			wantBreadth:  0,
		},
		{
			name:     "member of require transformed by an operator is not an alias",
			filename: "index.js",
			code: `const s = require('some-pkg').version + ' suffix';
s.trim();
s.trim();
`,
			importPaths: map[string][]string{
				"pkg:npm/some-pkg@1.0.0": {"some-pkg"},
			},
			purl:         "pkg:npm/some-pkg@1.0.0",
			wantImports:  1,
			wantCalls:    1,
			wantIsUnused: false,
			wantBlank:    true,
			wantBreadth:  0,
		},
		{
			name:     "assignment to a member of require is not a binding",
			filename: "index.js",
			code: `const local = () => 1;
const x = require('some-pkg').hook = local;
x();
x();
`,
			importPaths: map[string][]string{
				"pkg:npm/some-pkg@1.0.0": {"some-pkg"},
			},
			purl:         "pkg:npm/some-pkg@1.0.0",
			wantImports:  1,
			wantCalls:    1,
			wantIsUnused: false,
			wantBlank:    true,
			wantBreadth:  0,
		},
		{
			name:     "member of require re-exported through module.exports keeps the usage baseline",
			filename: "index.js",
			code: `module.exports = require('some-pkg').helpers;
`,
			importPaths: map[string][]string{
				"pkg:npm/some-pkg@1.0.0": {"some-pkg"},
			},
			purl:         "pkg:npm/some-pkg@1.0.0",
			wantImports:  1,
			wantCalls:    1,
			wantIsUnused: false,
			wantBlank:    true,
			wantBreadth:  0,
		},
		{
			name:     "chained member access without a binding: f(require('pkg').prop)",
			filename: "index.js",
			code: `console.log(require('some-pkg').version);
`,
			importPaths: map[string][]string{
				"pkg:npm/some-pkg@1.0.0": {"some-pkg"},
			},
			purl:         "pkg:npm/some-pkg@1.0.0",
			wantImports:  1,
			wantCalls:    1, // baseline for blank/side-effect import (#261)
			wantIsUnused: false,
			wantBlank:    true,
			wantBreadth:  0,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			err := os.WriteFile(filepath.Join(dir, tt.filename), []byte(tt.code), 0644)
			if err != nil {
				t.Fatal(err)
			}

			analyzer := NewAnalyzer()
			t.Cleanup(analyzer.Close)
			result, err := analyzer.AnalyzeCoupling(context.Background(), dir, tt.importPaths)
			if err != nil {
				t.Fatal(err)
			}

			if tt.wantNoResult {
				if _, ok := result[tt.purl]; ok {
					t.Fatalf("expected no coupling result for %s, but got one", tt.purl)
				}
				return
			}

			ca, ok := result[tt.purl]
			if !ok {
				t.Fatalf("expected coupling analysis for %s", tt.purl)
			}

			if ca.ImportFileCount != tt.wantImports {
				t.Errorf("ImportFileCount = %d, want %d", ca.ImportFileCount, tt.wantImports)
			}
			if ca.CallSiteCount != tt.wantCalls {
				t.Errorf("CallSiteCount = %d, want %d", ca.CallSiteCount, tt.wantCalls)
			}
			if ca.IsUnused != tt.wantIsUnused {
				t.Errorf("IsUnused = %v, want %v", ca.IsUnused, tt.wantIsUnused)
			}
			if ca.HasBlankImport != tt.wantBlank {
				t.Errorf("HasBlankImport = %v, want %v", ca.HasBlankImport, tt.wantBlank)
			}
			if ca.APIBreadth != tt.wantBreadth {
				t.Errorf("APIBreadth = %d, want %d", ca.APIBreadth, tt.wantBreadth)
			}
		})
	}
}

// TestAnalyzer_JSReExport verifies that re-exports (export { foo } from "pkg",
// export * from "pkg") are detected as dependency usage. Re-exports introduce no
// local binding, so they are registered as blank imports. Type-only re-exports
// (export type { Foo } from "pkg") are skipped.
func TestAnalyzer_JSReExport(t *testing.T) {
	tests := []struct {
		name        string
		filename    string
		code        string
		importPaths map[string][]string
		purl        string
		wantImports int
		wantCalls   int // expected CallSiteCount (1 baseline for blank-import-only)
		wantBlank   bool
		wantUnused  bool
	}{
		{
			name:     "named re-export",
			filename: "index.ts",
			code:     `export { useState } from "react";` + "\n",
			importPaths: map[string][]string{
				"pkg:npm/react@18.0.0": {"react"},
			},
			purl:        "pkg:npm/react@18.0.0",
			wantImports: 1,
			wantCalls:   1, // blank-import baseline
			wantBlank:   true,
		},
		{
			name:     "namespace re-export",
			filename: "index.js",
			code:     `export * from "lodash";` + "\n",
			importPaths: map[string][]string{
				"pkg:npm/lodash@4.17.21": {"lodash"},
			},
			purl:        "pkg:npm/lodash@4.17.21",
			wantImports: 1,
			wantCalls:   1, // blank-import baseline
			wantBlank:   true,
		},
		{
			name:     "namespace aliased re-export",
			filename: "index.ts",
			code:     `export * as utils from "lodash";` + "\n",
			importPaths: map[string][]string{
				"pkg:npm/lodash@4.17.21": {"lodash"},
			},
			purl:        "pkg:npm/lodash@4.17.21",
			wantImports: 1,
			wantCalls:   1, // blank-import baseline
			wantBlank:   true,
		},
		{
			name:     "type-only re-export skipped",
			filename: "index.ts",
			code:     `export type { Foo } from "bar";` + "\n",
			importPaths: map[string][]string{
				"pkg:npm/bar@1.0.0": {"bar"},
			},
			purl:       "pkg:npm/bar@1.0.0",
			wantUnused: true,
		},
		{
			name:     "re-export alongside regular import",
			filename: "index.ts",
			code: `import axios from "axios";
export { get } from "axios";

axios.post("/api");
`,
			importPaths: map[string][]string{
				"pkg:npm/axios@1.6.0": {"axios"},
			},
			purl:        "pkg:npm/axios@1.6.0",
			wantImports: 1,
			wantCalls:   1, // axios.post("/api") from the regular import
			wantBlank:   true,
		},
		{
			name:     "local export no from clause does not match",
			filename: "index.js",
			code: `const foo = 42;
export { foo };
`,
			importPaths: map[string][]string{
				"pkg:npm/foo@1.0.0": {"foo"},
			},
			purl:       "pkg:npm/foo@1.0.0",
			wantUnused: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			err := os.WriteFile(filepath.Join(dir, tt.filename), []byte(tt.code), 0644)
			if err != nil {
				t.Fatal(err)
			}

			analyzer := NewAnalyzer()
			t.Cleanup(analyzer.Close)
			result, err := analyzer.AnalyzeCoupling(context.Background(), dir, tt.importPaths)
			if err != nil {
				t.Fatal(err)
			}

			if tt.wantUnused {
				// The PURL should not appear in the result map — the import
				// was either filtered (type-only) or never captured.
				if result != nil {
					if ca, ok := result[tt.purl]; ok {
						t.Errorf("expected PURL %s absent from results, got ImportFileCount=%d IsUnused=%v",
							tt.purl, ca.ImportFileCount, ca.IsUnused)
					}
				}
				return
			}

			ca, ok := result[tt.purl]
			if !ok {
				t.Fatalf("expected coupling analysis for %s", tt.purl)
			}
			if ca.ImportFileCount != tt.wantImports {
				t.Errorf("ImportFileCount = %d, want %d", ca.ImportFileCount, tt.wantImports)
			}
			if ca.CallSiteCount != tt.wantCalls {
				t.Errorf("CallSiteCount = %d, want %d", ca.CallSiteCount, tt.wantCalls)
			}
			if ca.HasBlankImport != tt.wantBlank {
				t.Errorf("HasBlankImport = %v, want %v", ca.HasBlankImport, tt.wantBlank)
			}
			if ca.IsUnused {
				t.Error("IsUnused = true, want false")
			}
		})
	}
}

func TestAnalyzer_JSDynamicImport(t *testing.T) {
	tests := []struct {
		name        string
		filename    string
		code        string
		importPaths map[string][]string
		purl        string
		wantImports int
		wantCalls   int // expected CallSiteCount (1 baseline for blank-import-only)
		wantBreadth int
		wantBlank   bool
		wantUnused  bool
	}{
		{
			name:     "basic dynamic import",
			filename: "index.js",
			code:     `const mod = await import("lodash");` + "\n",
			importPaths: map[string][]string{
				"pkg:npm/lodash@4.17.21": {"lodash"},
			},
			purl:        "pkg:npm/lodash@4.17.21",
			wantImports: 1,
			wantCalls:   1, // blank-import baseline
			wantBreadth: 0,
			wantBlank:   true,
		},
		{
			name:     "dynamic import coexists with static import",
			filename: "index.ts",
			code: `import axios from "axios";
const lazy = await import("axios");

axios.get("/api");
`,
			importPaths: map[string][]string{
				"pkg:npm/axios@1.6.0": {"axios"},
			},
			purl:        "pkg:npm/axios@1.6.0",
			wantImports: 1,
			wantCalls:   1, // axios.get from static import
			wantBreadth: 1, // get
			wantBlank:   true,
		},
		{
			name:     "awaited module bound to a variable counts its members (#550)",
			filename: "index.js",
			code: `async function f() {
  const m = await import('some-pkg');
  m.a();
  m.b();
  m.a();
}
`,
			importPaths: map[string][]string{
				"pkg:npm/some-pkg@1.0.0": {"some-pkg"},
			},
			purl:        "pkg:npm/some-pkg@1.0.0",
			wantImports: 1,
			wantCalls:   3,
			wantBreadth: 2,
			wantBlank:   true,
		},
		{
			name:     "awaited module bound in TypeScript",
			filename: "index.ts",
			code: `async function f(): Promise<void> {
  const m = await import('some-pkg');
  m.a();
  m.b();
}
`,
			importPaths: map[string][]string{
				"pkg:npm/some-pkg@1.0.0": {"some-pkg"},
			},
			purl:        "pkg:npm/some-pkg@1.0.0",
			wantImports: 1,
			wantCalls:   2,
			wantBreadth: 2,
			wantBlank:   true,
		},
		{
			name:     "awaited module destructured with a rename",
			filename: "index.js",
			code: `async function f() {
  const { a, b: renamed } = await import('some-pkg');
  a();
  renamed();
  renamed();
}
`,
			importPaths: map[string][]string{
				"pkg:npm/some-pkg@1.0.0": {"some-pkg"},
			},
			purl:        "pkg:npm/some-pkg@1.0.0",
			wantImports: 1,
			wantCalls:   3,
			wantBreadth: 2,
			wantBlank:   true,
		},
		{
			name:     "member of a parenthesized awaited module",
			filename: "index.js",
			code: `async function f() {
  const run = (await import('some-pkg')).default;
  run();
  run();
}
`,
			importPaths: map[string][]string{
				"pkg:npm/some-pkg@1.0.0": {"some-pkg"},
			},
			purl:        "pkg:npm/some-pkg@1.0.0",
			wantImports: 1,
			wantCalls:   2,
			wantBreadth: 1,
			wantBlank:   true,
		},
		{
			name:     "import() in parentheses inside await",
			filename: "index.js",
			code: `const m = await (import('some-pkg'));
m.a();
m.b();
`,
			importPaths: map[string][]string{
				"pkg:npm/some-pkg@1.0.0": {"some-pkg"},
			},
			purl:        "pkg:npm/some-pkg@1.0.0",
			wantImports: 1,
			wantCalls:   2,
			wantBreadth: 2,
			wantBlank:   true,
		},
		{
			name:     "awaited module assigned to an existing variable",
			filename: "index.js",
			code: `let m;
async function f() {
  m = await import('some-pkg');
  m.a();
  m.b();
}
`,
			importPaths: map[string][]string{
				"pkg:npm/some-pkg@1.0.0": {"some-pkg"},
			},
			purl:        "pkg:npm/some-pkg@1.0.0",
			wantImports: 1,
			wantCalls:   2,
			wantBreadth: 2,
			wantBlank:   true,
		},
		{
			name:     "member of an awaited module assigned to an existing variable",
			filename: "index.js",
			code: `let run;
async function f() {
  run = (await import('some-pkg')).default;
  run();
  run();
}
`,
			importPaths: map[string][]string{
				"pkg:npm/some-pkg@1.0.0": {"some-pkg"},
			},
			purl:        "pkg:npm/some-pkg@1.0.0",
			wantImports: 1,
			wantCalls:   2,
			wantBreadth: 1,
			wantBlank:   true,
		},
		{
			name:     "promise that is not awaited is not the module",
			filename: "index.js",
			code: `const p = import('some-pkg');
p.then(() => {});
p.catch(() => {});
`,
			importPaths: map[string][]string{
				"pkg:npm/some-pkg@1.0.0": {"some-pkg"},
			},
			purl:        "pkg:npm/some-pkg@1.0.0",
			wantImports: 1,
			wantCalls:   1, // file baseline only; then/catch belong to the promise
			wantBreadth: 0,
			wantBlank:   true,
		},
		{
			name:     "then callback parameter is not tracked",
			filename: "index.js",
			code: `import('some-pkg').then((m) => {
  m.a();
  m.b();
});
`,
			importPaths: map[string][]string{
				"pkg:npm/some-pkg@1.0.0": {"some-pkg"},
			},
			purl:        "pkg:npm/some-pkg@1.0.0",
			wantImports: 1,
			wantCalls:   1, // file baseline only
			wantBreadth: 0,
			wantBlank:   true,
		},
		{
			name:     "value computed from the awaited module is not an alias",
			filename: "index.js",
			code: `async function f() {
  const keys = Object.keys(await import('some-pkg'));
  keys.sort();
  keys.sort();
}
`,
			importPaths: map[string][]string{
				"pkg:npm/some-pkg@1.0.0": {"some-pkg"},
			},
			purl:        "pkg:npm/some-pkg@1.0.0",
			wantImports: 1,
			wantCalls:   1, // file baseline only
			wantBreadth: 0,
			wantBlank:   true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			err := os.WriteFile(filepath.Join(dir, tt.filename), []byte(tt.code), 0644)
			if err != nil {
				t.Fatal(err)
			}

			analyzer := NewAnalyzer()
			t.Cleanup(analyzer.Close)
			result, err := analyzer.AnalyzeCoupling(context.Background(), dir, tt.importPaths)
			if err != nil {
				t.Fatal(err)
			}

			if tt.wantUnused {
				if result != nil {
					if _, ok := result[tt.purl]; ok {
						t.Errorf("expected no coupling analysis for %s", tt.purl)
					}
				}
				return
			}

			ca, ok := result[tt.purl]
			if !ok {
				t.Fatalf("expected coupling analysis for %s", tt.purl)
			}
			if ca.ImportFileCount != tt.wantImports {
				t.Errorf("ImportFileCount = %d, want %d", ca.ImportFileCount, tt.wantImports)
			}
			if ca.CallSiteCount != tt.wantCalls {
				t.Errorf("CallSiteCount = %d, want %d", ca.CallSiteCount, tt.wantCalls)
			}
			if ca.APIBreadth != tt.wantBreadth {
				t.Errorf("APIBreadth = %d, want %d", ca.APIBreadth, tt.wantBreadth)
			}
			if ca.HasBlankImport != tt.wantBlank {
				t.Errorf("HasBlankImport = %v, want %v", ca.HasBlankImport, tt.wantBlank)
			}
			if ca.IsUnused {
				t.Error("IsUnused = true, want false")
			}
		})
	}
}

// TestAnalyzer_CJSPropertyAssignRequire verifies that require() assigned to an
// object property (e.g., `file.glob = require('glob')`) is tracked correctly.
// The full qualified member expression (for example, `file.glob`) becomes an
// alias so that subsequent usage like `file.glob.sync()` or `file.glob()` is
// counted as a call site.
// Closes #290.
func TestAnalyzer_CJSPropertyAssignRequire(t *testing.T) {
	tests := []struct {
		name        string
		filename    string
		code        string
		importPaths map[string][]string
		purl        string
		wantImports int
		wantCalls   int
		wantBreadth int
		wantSymbols []string
	}{
		{
			name:     "property assign with method call: file.glob = require('glob')",
			filename: "index.js",
			code: `file.glob = require('glob');

file.glob.sync(pattern);
file.glob.hasMagic(pattern);
`,
			importPaths: map[string][]string{
				"pkg:npm/glob@7.0.0": {"glob"},
			},
			purl:        "pkg:npm/glob@7.0.0",
			wantImports: 1,
			wantCalls:   2,
			wantBreadth: 2,
			wantSymbols: []string{"hasMagic", "sync"},
		},
		{
			name:     "property assign with direct call: file.minimatch = require('minimatch')",
			filename: "index.js",
			code: `file.minimatch = require('minimatch');

file.minimatch(pattern, '*.js');
`,
			importPaths: map[string][]string{
				"pkg:npm/minimatch@3.0.0": {"minimatch"},
			},
			purl:        "pkg:npm/minimatch@3.0.0",
			wantImports: 1,
			wantCalls:   1,
			wantBreadth: 1,
			wantSymbols: []string{"file.minimatch"},
		},
		{
			name:     "property assign with dateformat pattern: template.date = require('dateformat')",
			filename: "index.js",
			code: `template.date = require('dateformat');

var result = template.date(new Date(), "yyyy-mm-dd");
`,
			importPaths: map[string][]string{
				"pkg:npm/dateformat@4.0.0": {"dateformat"},
			},
			purl:        "pkg:npm/dateformat@4.0.0",
			wantImports: 1,
			wantCalls:   1,
			wantBreadth: 1,
			wantSymbols: []string{"template.date"},
		},
		{
			name:     "property assign with findup pattern: file.findup = require('findup-sync')",
			filename: "index.js",
			code: `file.findup = require('findup-sync');

var fp = file.findup('Gruntfile.js');
`,
			importPaths: map[string][]string{
				"pkg:npm/findup-sync@5.0.0": {"findup-sync"},
			},
			purl:        "pkg:npm/findup-sync@5.0.0",
			wantImports: 1,
			wantCalls:   1,
			wantBreadth: 1,
			wantSymbols: []string{"file.findup"},
		},
		{
			name:     "no false positive: method name does not collide with separate import alias",
			filename: "index.js",
			code: `file.glob = require('glob');
const sync = require('sync');

file.glob.sync(pattern);
sync();
`,
			importPaths: map[string][]string{
				"pkg:npm/glob@7.0.0": {"glob"},
				"pkg:npm/sync@1.0.0": {"sync"},
			},
			purl:        "pkg:npm/sync@1.0.0",
			wantImports: 1,
			wantCalls:   1,
			wantBreadth: 1,
			wantSymbols: []string{"sync"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			err := os.WriteFile(filepath.Join(dir, tt.filename), []byte(tt.code), 0644)
			if err != nil {
				t.Fatal(err)
			}

			analyzer := NewAnalyzer()
			t.Cleanup(analyzer.Close)
			result, err := analyzer.AnalyzeCoupling(context.Background(), dir, tt.importPaths)
			if err != nil {
				t.Fatal(err)
			}

			ca, ok := result[tt.purl]
			if !ok {
				t.Fatalf("expected coupling analysis for %s", tt.purl)
			}

			if ca.ImportFileCount != tt.wantImports {
				t.Errorf("ImportFileCount = %d, want %d", ca.ImportFileCount, tt.wantImports)
			}
			if ca.CallSiteCount != tt.wantCalls {
				t.Errorf("CallSiteCount = %d, want %d", ca.CallSiteCount, tt.wantCalls)
			}
			if ca.APIBreadth != tt.wantBreadth {
				t.Errorf("APIBreadth = %d, want %d", ca.APIBreadth, tt.wantBreadth)
			}

			sort.Strings(tt.wantSymbols)
			if len(ca.Symbols) != len(tt.wantSymbols) {
				t.Errorf("Symbols = %v, want %v", ca.Symbols, tt.wantSymbols)
			} else {
				for i, s := range ca.Symbols {
					if s != tt.wantSymbols[i] {
						t.Errorf("Symbols[%d] = %q, want %q", i, s, tt.wantSymbols[i])
					}
				}
			}
		})
	}
}

// TestAnalyzer_AngularDecoratorRegistrations verifies that identifiers inside
// Angular decorator array arguments (@NgModule imports/declarations, standalone
// @Component imports) are detected as call sites. This prevents false IBNC for
// component-library dependencies that are only used via HTML template selectors.
// Closes #262.
func TestAnalyzer_AngularDecoratorRegistrations(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name        string
		filename    string
		code        string
		importPaths map[string][]string
		purl        string
		wantCalls   int
		wantBreadth int
		wantSymbols []string
	}{
		{
			name:     "NgModule imports array",
			filename: "app.module.ts",
			code: `import { NgModule } from "@angular/core";
import { FormsModule } from "@angular/forms";
import { HttpClientModule } from "@angular/common/http";
import { AppComponent } from "./app.component";

@NgModule({
  imports: [FormsModule, HttpClientModule],
  declarations: [AppComponent],
})
export class AppModule {}
`,
			importPaths: map[string][]string{
				"pkg:npm/%40angular/forms@17.0.0": {"@angular/forms"},
			},
			purl:        "pkg:npm/%40angular/forms@17.0.0",
			wantCalls:   1,
			wantBreadth: 1,
			wantSymbols: []string{"FormsModule"},
		},
		{
			name:     "NgModule declarations array",
			filename: "app.module.ts",
			code: `import { NgModule } from "@angular/core";
import { BrowserModule } from "@angular/platform-browser";
import { HeroListComponent } from "@hero/components";
import { AppComponent } from "./app.component";

@NgModule({
  imports: [BrowserModule],
  declarations: [AppComponent, HeroListComponent],
})
export class AppModule {}
`,
			importPaths: map[string][]string{
				"pkg:npm/%40hero/components@1.0.0": {"@hero/components"},
			},
			purl:        "pkg:npm/%40hero/components@1.0.0",
			wantCalls:   1,
			wantBreadth: 1,
			wantSymbols: []string{"HeroListComponent"},
		},
		{
			name:     "standalone Component imports",
			filename: "my.component.ts",
			code: `import { Component } from "@angular/core";
import { CommonModule } from "@angular/common";
import { RouterModule } from "@angular/router";

@Component({
  standalone: true,
  imports: [CommonModule, RouterModule],
  template: '<div></div>',
})
export class MyComponent {}
`,
			importPaths: map[string][]string{
				"pkg:npm/%40angular/common@17.0.0": {"@angular/common"},
				"pkg:npm/%40angular/router@17.0.0": {"@angular/router"},
			},
			purl:        "pkg:npm/%40angular/common@17.0.0",
			wantCalls:   1,
			wantBreadth: 1,
			wantSymbols: []string{"CommonModule"},
		},
		{
			name:     "Injectable decorator NOT captured as extra call sites",
			filename: "my.service.ts",
			code: `import { Injectable } from "@angular/core";

@Injectable({
  providedIn: 'root',
})
export class MyService {}
`,
			importPaths: map[string][]string{
				"pkg:npm/%40angular/core@17.0.0": {"@angular/core"},
			},
			purl: "pkg:npm/%40angular/core@17.0.0",
			// Injectable() is captured as a bare call_expression by existing patterns.
			// Its string argument ('root') should not produce extra call sites.
			wantCalls:   1,
			wantBreadth: 1,
			wantSymbols: []string{"Injectable"},
		},
		{
			name:     "Vue defineComponent with components option",
			filename: "MyPage.ts",
			code: `import { defineComponent } from "vue";
import MyChild from "my-child-component";

export default defineComponent({
  components: {
    MyChild,
  },
  setup() {
    return {};
  }
});
`,
			importPaths: map[string][]string{
				"pkg:npm/my-child-component@1.0.0": {"my-child-component"},
			},
			purl:        "pkg:npm/my-child-component@1.0.0",
			wantCalls:   1,
			wantBreadth: 1,
			wantSymbols: []string{"MyChild"},
		},
		{
			name:     "multiple modules in NgModule imports and exports",
			filename: "shared.module.ts",
			code: `import { NgModule } from "@angular/core";
import { CommonModule } from "@angular/common";
import { FormsModule, ReactiveFormsModule } from "@angular/forms";

@NgModule({
  imports: [CommonModule, FormsModule, ReactiveFormsModule],
  exports: [CommonModule, FormsModule, ReactiveFormsModule],
})
export class SharedModule {}
`,
			importPaths: map[string][]string{
				"pkg:npm/%40angular/forms@17.0.0": {"@angular/forms"},
			},
			purl: "pkg:npm/%40angular/forms@17.0.0",
			// FormsModule appears in both imports and exports (2 sites),
			// ReactiveFormsModule appears in both imports and exports (2 sites).
			wantCalls:   4,
			wantBreadth: 2,
			wantSymbols: []string{"FormsModule", "ReactiveFormsModule"},
		},
	}

	for _, tt := range tests {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			dir := t.TempDir()
			err := os.WriteFile(filepath.Join(dir, tt.filename), []byte(tt.code), 0644)
			if err != nil {
				t.Fatal(err)
			}

			analyzer := NewAnalyzer()
			t.Cleanup(analyzer.Close)
			result, err := analyzer.AnalyzeCoupling(context.Background(), dir, tt.importPaths)
			if err != nil {
				t.Fatal(err)
			}

			ca, ok := result[tt.purl]
			if !ok {
				t.Fatalf("expected coupling analysis for %s", tt.purl)
			}

			if ca.CallSiteCount != tt.wantCalls {
				t.Errorf("CallSiteCount = %d, want %d", ca.CallSiteCount, tt.wantCalls)
			}
			if ca.APIBreadth != tt.wantBreadth {
				t.Errorf("APIBreadth = %d, want %d", ca.APIBreadth, tt.wantBreadth)
			}

			wantSymbols := append([]string(nil), tt.wantSymbols...)
			gotSymbols := append([]string(nil), ca.Symbols...)
			sort.Strings(wantSymbols)
			sort.Strings(gotSymbols)
			if len(gotSymbols) != len(wantSymbols) {
				t.Errorf("Symbols = %v, want %v", gotSymbols, wantSymbols)
			} else {
				for i, s := range gotSymbols {
					if s != wantSymbols[i] {
						t.Errorf("Symbols[%d] = %q, want %q", i, s, wantSymbols[i])
					}
				}
			}
		})
	}
}

// TestAnalyzer_DecoratorPredicateFilter verifies that the
// `(#match? @decorator "^(NgModule|Component)$")` predicate on the Angular/Vue
// decorator query rejects unrelated decorators. After the migration to the
// official tree-sitter binding, predicate evaluation moved from
// `cursor.FilterPredicates` to the iterator-internal `SatisfiesTextPredicate`
// implementation; this test pins the precision so a regression in predicate
// evaluation surfaces as a test failure rather than silent over-counting.
//
// The fixture mixes a matching `@NgModule` (whose array argument should
// produce a call site for FormsModule) with a non-matching `@CustomMeta`
// decorator that has the exact same AST shape. Only FormsModule should be
// counted; SomeOtherModule must NOT contribute to call sites.
func TestAnalyzer_DecoratorPredicateFilter(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	code := `import { NgModule } from "@angular/core";
import { FormsModule } from "@angular/forms";
import { SomeOtherModule } from "@other/lib";

function CustomMeta(meta: any) { return (target: any) => target; }

@NgModule({
  imports: [FormsModule],
})
export class AppModule {}

@CustomMeta({
  imports: [SomeOtherModule],
})
export class FakeModule {}
`
	if err := os.WriteFile(filepath.Join(dir, "app.module.ts"), []byte(code), 0644); err != nil {
		t.Fatal(err)
	}

	analyzer := NewAnalyzer()
	defer analyzer.Close()
	importPaths := map[string][]string{
		"pkg:npm/%40angular/forms@17.0.0": {"@angular/forms"},
		"pkg:npm/%40other/lib@1.0.0":      {"@other/lib"},
	}
	result, err := analyzer.AnalyzeCoupling(context.Background(), dir, importPaths)
	if err != nil {
		t.Fatal(err)
	}

	// FormsModule must be counted exactly once via the @NgModule decorator.
	forms, ok := result["pkg:npm/%40angular/forms@17.0.0"]
	if !ok {
		t.Fatal("expected coupling analysis for @angular/forms")
	}
	if forms.CallSiteCount != 1 {
		t.Errorf("@angular/forms CallSiteCount = %d, want 1", forms.CallSiteCount)
	}
	if forms.APIBreadth != 1 {
		t.Errorf("@angular/forms APIBreadth = %d, want 1", forms.APIBreadth)
	}

	// SomeOtherModule appears under @CustomMeta which the predicate excludes.
	// Assert that the import statement IS detected (ImportFileCount=1) so
	// a regression in import detection cannot masquerade as the predicate
	// working — the test must distinguish "predicate filtered the call site"
	// from "the import was never seen at all".
	other, ok := result["pkg:npm/%40other/lib@1.0.0"]
	if !ok {
		t.Fatal("expected coupling analysis for @other/lib")
	}
	if other.ImportFileCount != 1 {
		t.Errorf("@other/lib ImportFileCount = %d, want 1 (import must be detected so the predicate-filtering assertion below is meaningful)", other.ImportFileCount)
	}
	if other.CallSiteCount != 0 {
		t.Errorf("@other/lib CallSiteCount = %d, want 0 (CustomMeta decorator must not match the predicate)", other.CallSiteCount)
	}
}

func TestAnalyzer_TypeScriptImportRequire(t *testing.T) {
	type wantCoupling struct {
		imports int
		calls   int
		breadth int
		symbols []string
	}
	tests := []struct {
		name        string
		filename    string
		code        string
		importPaths map[string][]string
		want        map[string]wantCoupling
	}{
		{
			name:        "TypeScript import require tracks method",
			filename:    "index.ts",
			code:        "import mod = require('ts-pkg');\nmod.run();\n",
			importPaths: map[string][]string{"pkg:npm/ts-pkg@1.0.0": {"ts-pkg"}},
			want: map[string]wantCoupling{
				"pkg:npm/ts-pkg@1.0.0": {imports: 1, calls: 1, breadth: 1, symbols: []string{"run"}},
			},
		},
		{
			name:        "TSX import require tracks method",
			filename:    "index.tsx",
			code:        "import mod = require('tsx-pkg');\nmod.render();\n",
			importPaths: map[string][]string{"pkg:npm/tsx-pkg@1.0.0": {"tsx-pkg"}},
			want: map[string]wantCoupling{
				"pkg:npm/tsx-pkg@1.0.0": {imports: 1, calls: 1, breadth: 1, symbols: []string{"render"}},
			},
		},
		{
			name:        "TypeScript import require tracks distinct methods",
			filename:    "index.ts",
			code:        "import mod = require('multi-pkg');\nmod.run();\nmod.stop();\n",
			importPaths: map[string][]string{"pkg:npm/multi-pkg@1.0.0": {"multi-pkg"}},
			want: map[string]wantCoupling{
				"pkg:npm/multi-pkg@1.0.0": {imports: 1, calls: 2, breadth: 2, symbols: []string{"run", "stop"}},
			},
		},
		{
			name:        "TypeScript type-only import require is skipped",
			filename:    "index.ts",
			code:        "import type mod = require('type-pkg');\n",
			importPaths: map[string][]string{"pkg:npm/type-pkg@1.0.0": {"type-pkg"}},
		},
		{
			name:        "TSX type-only import require is skipped",
			filename:    "index.tsx",
			code:        "import type mod = require('type-pkg');\n",
			importPaths: map[string][]string{"pkg:npm/type-pkg@1.0.0": {"type-pkg"}},
		},
		{
			name:     "type-only import does not suppress runtime sibling",
			filename: "mixed.ts",
			code: "import type typeMod = require('type-pkg');\n" +
				"import runtimeMod = require('runtime-pkg');\nruntimeMod.run();\n",
			importPaths: map[string][]string{
				"pkg:npm/type-pkg@1.0.0":    {"type-pkg"},
				"pkg:npm/runtime-pkg@1.0.0": {"runtime-pkg"},
			},
			want: map[string]wantCoupling{
				"pkg:npm/runtime-pkg@1.0.0": {imports: 1, calls: 1, breadth: 1, symbols: []string{"run"}},
			},
		},
		{
			name:        "exported TypeScript import require remains unrecognized",
			filename:    "index.ts",
			code:        "export import mod = require('export-pkg');\nmod.run();\n",
			importPaths: map[string][]string{"pkg:npm/export-pkg@1.0.0": {"export-pkg"}},
		},
		{
			name:        "exported TSX import require remains unrecognized",
			filename:    "index.tsx",
			code:        "export import mod = require('export-pkg');\nmod.run();\n",
			importPaths: map[string][]string{"pkg:npm/export-pkg@1.0.0": {"export-pkg"}},
		},
		{
			name:        "JavaScript query still recognizes require",
			filename:    "index.js",
			code:        "const mod = require('js-pkg');\nmod.run();\n",
			importPaths: map[string][]string{"pkg:npm/js-pkg@1.0.0": {"js-pkg"}},
			want: map[string]wantCoupling{
				"pkg:npm/js-pkg@1.0.0": {imports: 1, calls: 1, breadth: 1, symbols: []string{"run"}},
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			if err := os.WriteFile(filepath.Join(dir, tt.filename), []byte(tt.code), 0o644); err != nil {
				t.Fatal(err)
			}

			analyzer := NewAnalyzer()
			t.Cleanup(analyzer.Close)
			result, err := analyzer.AnalyzeCoupling(context.Background(), dir, tt.importPaths)
			if err != nil {
				t.Fatal(err)
			}
			if len(result) != len(tt.want) {
				t.Errorf("coupling result count = %d, want %d; result = %+v", len(result), len(tt.want), result)
			}
			for purl, want := range tt.want {
				got, ok := result[purl]
				if !ok {
					t.Errorf("missing coupling result for %s", purl)
					continue
				}
				if got.ImportFileCount != want.imports {
					t.Errorf("%s ImportFileCount = %d, want %d", purl, got.ImportFileCount, want.imports)
				}
				if got.CallSiteCount != want.calls {
					t.Errorf("%s CallSiteCount = %d, want %d", purl, got.CallSiteCount, want.calls)
				}
				if got.APIBreadth != want.breadth {
					t.Errorf("%s APIBreadth = %d, want %d", purl, got.APIBreadth, want.breadth)
				}
				if !slices.Equal(got.Symbols, want.symbols) {
					t.Errorf("%s Symbols = %v, want %v", purl, got.Symbols, want.symbols)
				}
				if got.HasBlankImport {
					t.Errorf("%s HasBlankImport = true, want false", purl)
				}
				if got.IsUnused {
					t.Errorf("%s IsUnused = true, want false", purl)
				}
			}
		})
	}
}

func TestAnalyzer_JSTemplateLiteralRequire(t *testing.T) {
	type wantCoupling struct {
		imports int
		calls   int
		breadth int
		symbols []string
		unused  bool
		blank   bool
	}
	tests := []struct {
		name        string
		filename    string
		code        string
		importPaths map[string][]string
		want        map[string]wantCoupling
	}{
		{
			name:        "JavaScript fixed template require tracks method",
			filename:    "index.js",
			code:        "const p = require(`tpl-pkg`);\np.run();\n",
			importPaths: map[string][]string{"pkg:npm/tpl-pkg@1.0.0": {"tpl-pkg"}},
			want: map[string]wantCoupling{
				"pkg:npm/tpl-pkg@1.0.0": {imports: 1, calls: 1, breadth: 1, symbols: []string{"run"}},
			},
		},
		{
			name:        "destructured fixed template require tracks method",
			filename:    "index.js",
			code:        "const { run } = require(`tpl-destr`);\nrun();\n",
			importPaths: map[string][]string{"pkg:npm/tpl-destr@1.0.0": {"tpl-destr"}},
			want: map[string]wantCoupling{
				"pkg:npm/tpl-destr@1.0.0": {imports: 1, calls: 1, breadth: 1, symbols: []string{"run"}},
			},
		},
		{
			name:        "bare fixed template require is a blank import",
			filename:    "index.js",
			code:        "require(`tpl-bare`);\n",
			importPaths: map[string][]string{"pkg:npm/tpl-bare@1.0.0": {"tpl-bare"}},
			want: map[string]wantCoupling{
				"pkg:npm/tpl-bare@1.0.0": {imports: 1, calls: 1, blank: true},
			},
		},
		{
			name:        "TypeScript fixed template require tracks method",
			filename:    "index.ts",
			code:        "const p = require(`tpl-pkg`);\np.run();\n",
			importPaths: map[string][]string{"pkg:npm/tpl-pkg@1.0.0": {"tpl-pkg"}},
			want: map[string]wantCoupling{
				"pkg:npm/tpl-pkg@1.0.0": {imports: 1, calls: 1, breadth: 1, symbols: []string{"run"}},
			},
		},
		{
			name:        "TSX fixed template require tracks method",
			filename:    "index.tsx",
			code:        "const p = require(`tpl-tsx`);\np.run();\n",
			importPaths: map[string][]string{"pkg:npm/tpl-tsx@1.0.0": {"tpl-tsx"}},
			want: map[string]wantCoupling{
				"pkg:npm/tpl-tsx@1.0.0": {imports: 1, calls: 1, breadth: 1, symbols: []string{"run"}},
			},
		},
		{
			name:        "leading anchor skips template require with fixed text on both sides of substitution",
			filename:    "index.js",
			code:        "const p = require(`tpl-sub/${a}/x`);\np.run();\n",
			importPaths: map[string][]string{"pkg:npm/tpl-sub@1.0.0": {"tpl-sub"}},
		},
		{
			name:        "template require with suffix substitution is skipped",
			filename:    "index.js",
			code:        "const p = require(`tpl-sub/${name}`);\np.run();\n",
			importPaths: map[string][]string{"pkg:npm/tpl-sub@1.0.0": {"tpl-sub"}},
		},
		{
			name:     "dynamic template require does not suppress fixed sibling",
			filename: "index.js",
			code:     "const a = require(`tpl-a`);\nconst b = require(`tpl-b/${x}`);\na.run();\nb.run();\n",
			importPaths: map[string][]string{
				"pkg:npm/tpl-a@1.0.0": {"tpl-a"},
				"pkg:npm/tpl-b@1.0.0": {"tpl-b"},
			},
			want: map[string]wantCoupling{
				"pkg:npm/tpl-a@1.0.0": {imports: 1, calls: 1, breadth: 1, symbols: []string{"run"}},
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			if err := os.WriteFile(filepath.Join(dir, tt.filename), []byte(tt.code), 0o644); err != nil {
				t.Fatal(err)
			}

			analyzer := NewAnalyzer()
			t.Cleanup(analyzer.Close)
			result, err := analyzer.AnalyzeCoupling(context.Background(), dir, tt.importPaths)
			if err != nil {
				t.Fatal(err)
			}
			if len(result) != len(tt.want) {
				t.Errorf("coupling result count = %d, want %d; result = %+v", len(result), len(tt.want), result)
			}
			for purl, want := range tt.want {
				got, ok := result[purl]
				if !ok {
					t.Errorf("missing coupling result for %s", purl)
					continue
				}
				if got.ImportFileCount != want.imports {
					t.Errorf("%s ImportFileCount = %d, want %d", purl, got.ImportFileCount, want.imports)
				}
				if got.CallSiteCount != want.calls {
					t.Errorf("%s CallSiteCount = %d, want %d", purl, got.CallSiteCount, want.calls)
				}
				if got.APIBreadth != want.breadth {
					t.Errorf("%s APIBreadth = %d, want %d", purl, got.APIBreadth, want.breadth)
				}
				if !slices.Equal(got.Symbols, want.symbols) {
					t.Errorf("%s Symbols = %v, want %v", purl, got.Symbols, want.symbols)
				}
				if got.IsUnused != want.unused {
					t.Errorf("%s IsUnused = %v, want %v", purl, got.IsUnused, want.unused)
				}
				if got.HasBlankImport != want.blank {
					t.Errorf("%s HasBlankImport = %v, want %v", purl, got.HasBlankImport, want.blank)
				}
			}
		})
	}
}

// TestAnalyzer_JSRequireResolve verifies that require.resolve() counts as a use
// of the package, and that calls on the path it returns do not.
func TestAnalyzer_JSRequireResolve(t *testing.T) {
	tests := []struct {
		name        string
		filename    string
		code        string
		wantMissing bool
		wantCalls   int
		wantSymbols []string
	}{
		{name: "bare", filename: "a.js", code: "require.resolve('some-pkg');"},
		{name: "TypeScript", filename: "a.ts", code: "require.resolve('some-pkg');"},
		{name: "TSX", filename: "a.tsx", code: "require.resolve('some-pkg');"},
		{name: "fixed template literal", filename: "a.js", code: "require.resolve(`some-pkg`);"},
		{name: "subpath", filename: "a.js", code: "require.resolve('some-pkg/package.json');"},
		{name: "options argument", filename: "a.js", code: "require.resolve('some-pkg', { paths: ['other'] });"},
		{name: "config value", filename: "a.cjs", code: "module.exports = { loader: require.resolve('some-pkg') };"},
		{
			name:     "bound path is a string, not the package",
			filename: "a.js",
			code:     "const p = require.resolve('some-pkg');\np.replace('a', 'b');\np.trim();",
		},
		{
			name:     "calls through a require of the same package are counted alone",
			filename: "a.js",
			code:     "const m = require('some-pkg');\nm.run();\nm.run();\nrequire.resolve('some-pkg');", wantCalls: 2,
			wantSymbols: []string{"run"},
		},
		{name: "template literal with a substitution", filename: "a.js", code: "require.resolve(`some-pkg/${name}`);", wantMissing: true},
		{name: "resolve on another object", filename: "a.js", code: "path.resolve('some-pkg');", wantMissing: true},
		{name: "another member of require", filename: "a.js", code: "require.other('some-pkg');", wantMissing: true},
		{name: "second argument", filename: "a.js", code: "require.resolve('./local.js', 'some-pkg');", wantMissing: true},
		{name: "second argument after a comment", filename: "a.js", code: "require.resolve(/* a */ './local.js', 'some-pkg');", wantMissing: true},
		{name: "first argument after a comment", filename: "a.js", code: "require.resolve(/* a */ 'some-pkg');"},
		{name: "require.resolve.paths", filename: "a.js", code: "require.resolve.paths('some-pkg');", wantMissing: true},
	}

	const purl = "pkg:npm/some-pkg@1.0.0"
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			if err := os.WriteFile(filepath.Join(dir, tt.filename), []byte(tt.code), 0o644); err != nil {
				t.Fatal(err)
			}
			analyzer := NewAnalyzer()
			t.Cleanup(analyzer.Close)
			result, err := analyzer.AnalyzeCoupling(context.Background(), dir, map[string][]string{purl: {"some-pkg"}})
			if err != nil {
				t.Fatal(err)
			}
			got, ok := result[purl]
			if ok == tt.wantMissing {
				t.Fatalf("coupling result present = %v, want %v", ok, !tt.wantMissing)
			}
			if tt.wantMissing {
				return
			}
			if got.IsUnused || got.ImportFileCount != 1 {
				t.Errorf("IsUnused = %v, ImportFileCount = %d, want false, 1", got.IsUnused, got.ImportFileCount)
			}
			if got.CallSiteCount != tt.wantCalls {
				t.Errorf("CallSiteCount = %d, want %d", got.CallSiteCount, tt.wantCalls)
			}
			if !slices.Equal(got.Symbols, tt.wantSymbols) {
				t.Errorf("Symbols = %v, want %v", got.Symbols, tt.wantSymbols)
			}
			if got.HasBlankImport {
				t.Error("HasBlankImport = true, want false")
			}
		})
	}
}

// TestAnalyzer_JSRequireResolveNeverLowersEffort verifies that adding a
// require.resolve() call to a project does not make the package look easier to
// remove.
func TestAnalyzer_JSRequireResolveNeverLowersEffort(t *testing.T) {
	const purl = "pkg:npm/some-pkg@1.0.0"
	const resolve = "\nrequire.resolve('some-pkg');\n"
	tests := []struct {
		name string
		code string
	}{
		{"no other use", ""},
		{"call the queries cannot follow", "const m = require('some-pkg');\nm['run']();"},
		{"binding only exported", "module.exports = { m: 1 };\nconst m = require('some-pkg');\nmodule.exports.m = m;"},
		{"one counted call", "const m = require('some-pkg');\nm.run();"},
		{"ESM import without a call", "import m from 'some-pkg';\nexport { m };"},
		{"side-effect import", "import 'some-pkg';"},
		{"inline require", "require('some-pkg').run();"},
		{"dynamic import", "import('some-pkg').then(m => m.run());"},
	}
	effort := func(t *testing.T, files map[string]string) (float64, string) {
		t.Helper()
		dir := t.TempDir()
		for name, code := range files {
			if err := os.WriteFile(filepath.Join(dir, name), []byte(code), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		analyzer := NewAnalyzer()
		t.Cleanup(analyzer.Close)
		result, err := analyzer.AnalyzeCoupling(context.Background(), dir, map[string][]string{purl: {"some-pkg"}})
		if err != nil {
			t.Fatal(err)
		}
		coupling := domaindiet.CouplingAnalysis{IsUnused: true}
		if got, ok := result[purl]; ok {
			coupling = *got
		}
		score := domaindiet.ComputeImpactScore(domaindiet.GraphMetrics{}, coupling, domaindiet.HealthSignals{}, 0)
		return score.CouplingEffort, score.Difficulty
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			before, label := effort(t, map[string]string{"a.js": tt.code})
			for name, files := range map[string]map[string]string{
				"same file":  {"a.js": tt.code + resolve},
				"other file": {"a.js": tt.code, "b.js": resolve},
			} {
				after, afterLabel := effort(t, files)
				if after < before {
					t.Errorf("%s: effort %f (%s) fell to %f (%s)", name, before, label, after, afterLabel)
				}
				if afterLabel == domaindiet.DifficultyTrivial && label != domaindiet.DifficultyTrivial {
					t.Errorf("%s: difficulty %s became trivial", name, label)
				}
			}
		})
	}
}

// TestAnalyzer_JSDynamicImportSymbols verifies that calls through a name bound
// by an awaited import() are recorded under the name the package exports, so
// that local names do not add to the API breadth.
func TestAnalyzer_JSDynamicImportSymbols(t *testing.T) {
	tests := []struct {
		name        string
		files       map[string]string
		wantCalls   int
		wantSymbols []string
	}{
		{
			name: "one export renamed differently in two files",
			files: map[string]string{
				"a.js": "const { run: start } = await import('dep');\nstart();\n",
				"b.js": "const { run: execute } = await import('dep');\nexecute();\n",
			},
			wantCalls:   2,
			wantSymbols: []string{"run"},
		},
		{
			name: "default member bound to different names in two files",
			files: map[string]string{
				"a.js": "const start = (await import('dep')).default;\nstart();\n",
				"b.js": "let execute;\nexecute = (await import('dep')).default;\nexecute();\n",
			},
			wantCalls:   2,
			wantSymbols: []string{"default"},
		},
		{
			name: "nested member read directly and through a renamed export",
			files: map[string]string{
				"a.js": "const run = (await import('dep')).utils.run;\nrun();\n",
				"b.js": "const { utils: u } = await import('dep');\nu.run();\n",
			},
			wantCalls:   2,
			wantSymbols: []string{"run"},
		},
		{
			name: "member of default read directly and through a variable",
			files: map[string]string{
				"a.js": "const run = (await import('dep')).default.run;\nrun();\n",
				"b.js": "const api = (await import('dep')).default;\napi.run();\n",
			},
			wantCalls:   2,
			wantSymbols: []string{"run"},
		},
		{
			name: "different members of default stay separate",
			files: map[string]string{
				"a.js": "const api = (await import('dep')).default;\napi.a();\napi.b();\n",
			},
			wantCalls:   2,
			wantSymbols: []string{"a", "b"},
		},
		{
			name: "nested destructuring",
			files: map[string]string{
				"a.js": "const { utils: { run: execute } } = await import('dep');\nexecute();\nexecute();\n",
				"b.js": "const { utils: { run = fallback } = {} } = await import('dep');\nrun();\n",
			},
			wantCalls:   3,
			wantSymbols: []string{"run"},
		},
		{
			name: "string and computed string keys name the export",
			files: map[string]string{
				"a.js": "const { run: f } = await import('dep');\nf();\n",
				"b.js": "const { ['run']: g } = await import('dep');\ng();\n",
				"c.js": "const { 'run': h } = await import('dep');\nh();\n",
			},
			wantCalls:   3,
			wantSymbols: []string{"run"},
		},
		{
			name: "computed key with an unknown value keeps the local name",
			files: map[string]string{
				"a.js": "const { [key]: f } = await import('dep');\nf();\n",
			},
			wantCalls:   1,
			wantSymbols: []string{"f"},
		},
		{
			name:        "quotes inside a string key are part of the name",
			files:       map[string]string{"a.js": "const { ['run']: f, [\"'run'\"]: g } = await import('dep');\nf();\ng();\n"},
			wantCalls:   2,
			wantSymbols: []string{"'run'", "run"},
		},
		{
			name:        "string key with an escape keeps the local name",
			files:       map[string]string{"a.js": "const { ['r\\u0075n']: g } = await import('dep');\ng();\n"},
			wantCalls:   1,
			wantSymbols: []string{"g"},
		},
		{
			name:        "destructured names with default values",
			files:       map[string]string{"a.js": "const { run = fallback, stop: end = other } = await import('dep');\nrun();\nrun();\nend();\nfallback();\nother();\n"},
			wantCalls:   3,
			wantSymbols: []string{"run", "stop"},
		},
		{
			name:        "destructured require with default values keeps local names",
			files:       map[string]string{"a.js": "const { run = fallback, stop: end = other } = require('dep');\nrun();\nend();\nfallback();\n"},
			wantCalls:   2,
			wantSymbols: []string{"end", "run"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			for name, code := range tt.files {
				if err := os.WriteFile(filepath.Join(dir, name), []byte(code), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			analyzer := NewAnalyzer()
			t.Cleanup(analyzer.Close)
			const purl = "pkg:npm/dep@1.0.0"
			result, err := analyzer.AnalyzeCoupling(context.Background(), dir, map[string][]string{purl: {"dep"}})
			if err != nil {
				t.Fatal(err)
			}
			ca, ok := result[purl]
			if !ok {
				t.Fatalf("expected coupling analysis for %s", purl)
			}
			if ca.CallSiteCount != tt.wantCalls {
				t.Errorf("CallSiteCount = %d, want %d", ca.CallSiteCount, tt.wantCalls)
			}
			if !slices.Equal(ca.Symbols, tt.wantSymbols) {
				t.Errorf("Symbols = %v, want %v", ca.Symbols, tt.wantSymbols)
			}
			if ca.APIBreadth != len(tt.wantSymbols) {
				t.Errorf("APIBreadth = %d, want %d", ca.APIBreadth, len(tt.wantSymbols))
			}
		})
	}
}

// TestAnalyzer_JSDestructuredConditionalRequire verifies that destructured names
// belong to the required package only when its value can reach them, not when
// the package is merely tested.
func TestAnalyzer_JSDestructuredConditionalRequire(t *testing.T) {
	tests := []struct {
		name        string
		code        string
		wantCalls   int
		wantSymbols []string
	}{
		{"nested, condition of a ternary", "const { utils: { run } } = require('dep') ? a : b;\nrun();\nrun();\n", 0, nil},
		{"nested with defaults, condition of a ternary", "const { utils: { run = fallback } = {} } = require('dep') ? a : b;\nrun();\nrun();\n", 0, nil},
		{"nested, left side of &&", "const { utils: { run } } = require('dep') && b;\nrun();\nrun();\n", 0, nil},
		{"nested, compared", "const { utils: { run } } = require('dep') === b;\nrun();\nrun();\n", 0, nil},
		{"nested, parenthesized condition of a ternary", "const { utils: { run } } = (require('dep')) ? a : b;\nrun();\nrun();\n", 0, nil},
		{"flat, condition of a ternary", "const { run } = require('dep') ? a : b;\nrun();\nrun();\n", 0, nil},
		{"flat, left side of &&", "const { run } = require('dep') && b;\nrun();\nrun();\n", 0, nil},
		{"nested, first ternary branch", "const { utils: { run } } = a ? require('dep') : b;\nrun();\nrun();\n", 2, []string{"run"}},
		{"nested, second ternary branch", "const { utils: { run } } = a ? b : require('dep');\nrun();\nrun();\n", 2, []string{"run"}},
		{"nested, right side of &&", "const { utils: { run } } = a && require('dep');\nrun();\nrun();\n", 2, []string{"run"}},
		{"nested, left side of ||", "const { utils: { run } } = require('dep') || b;\nrun();\nrun();\n", 2, []string{"run"}},
		{"nested, right side of ||", "const { utils: { run } } = a || require('dep');\nrun();\nrun();\n", 2, []string{"run"}},
		{"nested, left side of ??", "const { utils: { run } } = require('dep') ?? b;\nrun();\nrun();\n", 2, []string{"run"}},
		{"nested, right side of ??", "const { utils: { run } } = a ?? require('dep');\nrun();\nrun();\n", 2, []string{"run"}},
		{"nested, through another assignment", "const { utils: { run } } = (cached = require('dep'));\nrun();\nrun();\n", 2, []string{"run"}},
		{"flat, second ternary branch", "const { run } = a ? b : require('dep');\nrun();\nrun();\n", 2, []string{"run"}},
		{"parameter named like the tested package", "function f(dep, a, b) {\n  const { run } = require('dep') ? a : b;\n  dep();\n  dep();\n}\n", 0, nil},
		{"nested, parameter named like the tested package", "function f(dep, a, b) {\n  const { u: { run } } = require('dep') ? a : b;\n  dep();\n}\n", 0, nil},
		{"tested package, destructured name equal to its name", "const { dep } = require('dep') ? a : b;\ndep();\ndep();\n", 0, nil},
		{"assigned in a ternary condition and used in a branch", "let cached;\nconst { run } = (cached = require('dep')) ? cached : fallback;\nrun();\nrun();\n", 2, []string{"run"}},
		{"assigned on the left of && and used on the right", "let cached;\nconst { run } = (cached = require('dep')) && cached;\nrun();\nrun();\n", 2, []string{"run"}},
		{"assigned to a property on the left of &&", "const { run } = (this.c = require('dep')) && this.c;\nrun();\nrun();\n", 2, []string{"run"}},
		{"assigned, compared, then used", "let c;\nconst { run } = (c = require('dep')) === null || c;\nrun();\nrun();\n", 2, []string{"run"}},
		{"rest next to a default, named like the package", "const { version = 'unknown', ...dep } = require('dep');\ndep.run();\ndep.run();\n", 2, []string{"run"}},
		{"rest next to a default, other name", "const { version = 'unknown', ...rest } = require('dep');\nrest.run();\nrest.run();\n", 2, []string{"run"}},
		{"rest in a nested pattern", "const { u: { x = 1, ...dep } } = require('dep');\ndep.run();\ndep.run();\n", 2, []string{"run"}},
		{"array element named like the package next to a default", "const { x = 1, list: [dep] } = require('dep');\ndep.run();\ndep.run();\n", 2, []string{"run"}},
		{"default next to an assignment to a variable named like the package", "let dep;\nconst { x = 1 } = (dep = require('dep'));\ndep.run();\ndep.run();\n", 2, []string{"run"}},
		{"assigned in a condition, branches unrelated", "let cached;\nconst { run } = (cached = require('dep')) ? a : b;\nrun();\ncached.go();\n", 1, []string{"go"}},
		{"assigned to a subscript and read again, rest named like the package", "const { v = 1, ...dep } = (cache['m'] = require('dep')) && cache['m'];\ndep.run();\ndep.run();\n", 2, []string{"run"}},
		{"assigned to a subscript and read again in a branch", "const { run } = (cache['m'] = require('dep')) ? cache['m'] : fallback;\nrun();\nrun();\n", 2, []string{"run"}},
		{"same property read with other quotes", "const { run } = (cache['m'] = require('dep')) && cache[\"m\"];\nrun();\nrun();\n", 2, []string{"run"}},
		{"same property read with a dot", "const { run } = (cache['m'] = require('dep')) && cache.m;\nrun();\nrun();\n", 2, []string{"run"}},
		{"other property of the same object", "const { run } = (cache['m'] = require('dep')) && cache['n'];\nrun();\nrun();\n", 0, nil},
		{"assigned variable only tested", "let cached;\nconst { run = fallback } = (cached = require('dep')) && cached.enabled ? a : b;\nrun();\nrun();\n", 1, []string{"enabled"}},
		{"assigned variable only compared", "let c;\nconst { u: { run } } = (c = require('dep')) && c === x;\nrun();\nrun();\n", 1, []string{"c"}},
		{"member of the assigned variable", "let c;\nconst { run } = (c = require('dep')) && c.default;\nrun();\nrun();\n", 2, []string{"run"}},
		{"passed on through a second variable", "let c, d;\nconst { run } = (c = require('dep')) && (d = c) && d;\nrun();\nrun();\n", 2, []string{"run"}},
		{"comment inside a rest element", "const { v = 1, ... /* others */ rest } = require('dep');\nrest.run();\nrest.run();\n", 2, []string{"run"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			if err := os.WriteFile(filepath.Join(dir, "a.js"), []byte(tt.code), 0o644); err != nil {
				t.Fatal(err)
			}
			analyzer := NewAnalyzer()
			t.Cleanup(analyzer.Close)
			const purl = "pkg:npm/dep@1.0.0"
			result, err := analyzer.AnalyzeCoupling(context.Background(), dir, map[string][]string{purl: {"dep"}})
			if err != nil {
				t.Fatal(err)
			}
			ca, ok := result[purl]
			if !ok {
				t.Fatalf("expected coupling analysis for %s", purl)
			}
			if ca.ImportFileCount != 1 {
				t.Errorf("ImportFileCount = %d, want 1", ca.ImportFileCount)
			}
			if ca.CallSiteCount != tt.wantCalls {
				t.Errorf("CallSiteCount = %d, want %d", ca.CallSiteCount, tt.wantCalls)
			}
			if !slices.Equal(ca.Symbols, tt.wantSymbols) {
				t.Errorf("Symbols = %v, want %v", ca.Symbols, tt.wantSymbols)
			}
			if ca.APIBreadth != len(tt.wantSymbols) {
				t.Errorf("APIBreadth = %d, want %d", ca.APIBreadth, len(tt.wantSymbols))
			}
		})
	}
}
