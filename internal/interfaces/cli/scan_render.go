package cli

import (
	"encoding/csv"
	"encoding/json"
	"fmt"
	"io"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	scanapp "github.com/future-architect/uzomuzo-oss/internal/application/scan"
	domain "github.com/future-architect/uzomuzo-oss/internal/domain/analysis"
	domainaudit "github.com/future-architect/uzomuzo-oss/internal/domain/audit"
	"github.com/future-architect/uzomuzo-oss/internal/domain/depparser"
	domainscan "github.com/future-architect/uzomuzo-oss/internal/domain/scan"
)

// ParseShowOnly parses a comma-separated --show-only string into a set of Verdict values.
// Returns nil (show all) when raw is empty.
func ParseShowOnly(raw string) (map[domainaudit.Verdict]struct{}, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, nil
	}
	valid := map[string]domainaudit.Verdict{
		"ok":      domainaudit.VerdictOK,
		"caution": domainaudit.VerdictCaution,
		"replace": domainaudit.VerdictReplace,
		"review":  domainaudit.VerdictReview,
	}
	parts := strings.Split(raw, ",")
	result := make(map[domainaudit.Verdict]struct{}, len(parts))
	for _, part := range parts {
		v := strings.TrimSpace(strings.ToLower(part))
		if v == "" {
			continue
		}
		verdict, ok := valid[v]
		if !ok {
			return nil, fmt.Errorf("invalid --show-only verdict %q; valid values: ok, caution, replace, review", v)
		}
		result[verdict] = struct{}{}
	}
	return result, nil
}

// filterEntriesByVerdict returns only entries whose Verdict is in the allowed set.
// If allowed is nil, all entries are returned.
func filterEntriesByVerdict(entries []domainaudit.AuditEntry, allowed map[domainaudit.Verdict]struct{}) []domainaudit.AuditEntry {
	if allowed == nil {
		return entries
	}
	filtered := make([]domainaudit.AuditEntry, 0, len(entries))
	for i := range entries {
		if _, ok := allowed[entries[i].Verdict]; ok {
			filtered = append(filtered, entries[i])
		}
	}
	return filtered
}

// buildIntegritySummary holds build integrity label counts for JSON output.
type buildIntegritySummary struct {
	Hardened int `json:"hardened"`
	Moderate int `json:"moderate"`
	Weak     int `json:"weak"`
	Ungraded int `json:"ungraded"`
}

// jsonSummary holds verdict counts for JSON output.
type jsonSummary struct {
	Total          int                   `json:"total"`
	OK             int                   `json:"ok"`
	Caution        int                   `json:"caution"`
	Replace        int                   `json:"replace"`
	Review         int                   `json:"review"`
	BuildIntegrity buildIntegritySummary `json:"build_integrity"`
}

// entryMaintenanceEOL extracts maintenance status and EOL state from an audit entry.
// Returns placeholder strings when Analysis is nil.
func entryMaintenanceEOL(e *domainaudit.AuditEntry, placeholder string) (maintenance, eol string) {
	if e.Analysis != nil {
		return e.Analysis.FinalMaintenanceStatus().String(), e.Analysis.EOL.HumanState()
	}
	return placeholder, placeholder
}

// computeSummary counts verdict and build integrity occurrences across audit entries.
func computeSummary(entries []domainaudit.AuditEntry) jsonSummary {
	var s jsonSummary
	s.Total = len(entries)
	for _, e := range entries {
		switch e.Verdict {
		case domainaudit.VerdictOK:
			s.OK++
		case domainaudit.VerdictCaution:
			s.Caution++
		case domainaudit.VerdictReplace:
			s.Replace++
		case domainaudit.VerdictReview:
			s.Review++
		}
		if e.Analysis != nil {
			if br := e.Analysis.GetBuildHealthResult(); br != nil {
				switch domain.BuildIntegrityLabel(br.Label) {
				case domain.BuildLabelHardened:
					s.BuildIntegrity.Hardened++
				case domain.BuildLabelModerate:
					s.BuildIntegrity.Moderate++
				case domain.BuildLabelWeak:
					s.BuildIntegrity.Weak++
				default:
					s.BuildIntegrity.Ungraded++
				}
			} else {
				s.BuildIntegrity.Ungraded++
			}
		} else {
			s.BuildIntegrity.Ungraded++
		}
	}
	return s
}

// Scan output format constants.
const (
	FormatDetailed = "detailed"
	FormatTable    = "table"
	FormatJSON     = "json"
	FormatCSV      = "csv"
	FormatSARIF    = "sarif"
)

// smartDefaultThreshold is the input count threshold for auto-selecting detailed vs table.
const smartDefaultThreshold = 3

// ResolveFormat determines the effective output format.
// If explicit is non-empty, it is validated and returned.
// Otherwise, the smart default is applied: detailed for ≤3 inputs, table for more.
func ResolveFormat(explicit string, inputCount int) (string, error) {
	if explicit != "" {
		normalized := strings.TrimSpace(strings.ToLower(explicit))
		switch normalized {
		case FormatDetailed, FormatTable, FormatJSON, FormatCSV, FormatSARIF:
			return normalized, nil
		default:
			return "", fmt.Errorf("unsupported format %q (use detailed, table, json, csv, or sarif)", explicit)
		}
	}
	if inputCount <= smartDefaultThreshold {
		return FormatDetailed, nil
	}
	return FormatTable, nil
}

// renderScanOutput dispatches to the correct renderer by format.
// allEntries is used for summary counts; displayEntries is the (possibly filtered) set to render.
// filterActive indicates whether --show-only was explicitly provided (even if all entries match).
// bootstrap is the RDAP service list used by --maintainer-domain, nil when the check did not run;
// only JSON reports it.
func renderScanOutput(w io.Writer, allEntries, displayEntries []domainaudit.AuditEntry, format string, filterActive bool, bootstrap *domain.RDAPBootstrapInfo, opts scanRenderOptions) error {
	switch format {
	case FormatSARIF:
		return renderScanSARIF(w, displayEntries, opts)
	case FormatDetailed:
		return renderScanDetailed(w, allEntries, displayEntries, filterActive, opts.TransitiveSkipped)
	case FormatTable:
		return renderScanTable(w, allEntries, displayEntries, filterActive, opts.TransitiveSkipped)
	case FormatJSON:
		return renderScanJSON(w, allEntries, displayEntries, filterActive, bootstrap, opts.TransitiveSkipped)
	case FormatCSV:
		return renderScanCSV(w, displayEntries)
	default:
		return fmt.Errorf("unsupported format %q", format)
	}
}

// Section markers for machine-parseable output.
const (
	// MarkerSummaryTableBegin marks the start of the summary table section.
	MarkerSummaryTableBegin = "--- Summary Table ---"
	// MarkerDetailedReportBegin marks the start of the detailed report section.
	MarkerDetailedReportBegin = "--- Detailed Report ---"
)

// sourceDisplayName returns the human-readable display name for an EntrySource.
func sourceDisplayName(s domainaudit.EntrySource) string {
	switch s {
	case domainaudit.SourceDirect:
		return "direct"
	case domainaudit.SourceActions:
		return "action"
	case domainaudit.SourceActionsTransitive:
		return "action-transitive"
	case domainaudit.SourceActionsLocal:
		return "action-local"
	default:
		return string(s)
	}
}

// hasMultipleSources reports whether entries contain more than one distinct Source value.
func hasMultipleSources(entries []domainaudit.AuditEntry) bool {
	if len(entries) == 0 {
		return false
	}
	first := entries[0].Source
	for _, e := range entries[1:] {
		if e.Source != first {
			return true
		}
	}
	return false
}

// hasRelationInfo returns true if any entry has a known dependency relation.
func hasRelationInfo(entries []domainaudit.AuditEntry) bool {
	for i := range entries {
		if entries[i].Relation != depparser.RelationUnknown {
			return true
		}
	}
	return false
}

// formatRelation returns the display string for a dependency's relation.
// For transitive deps with known parents: "transitive (express, lodash)"
// For direct deps: "direct"
// For unknown: "—"
func formatRelation(e *domainaudit.AuditEntry) string {
	relation := e.Relation.String()
	if relation == "" {
		return "—"
	}
	if e.Relation == depparser.RelationTransitive && len(e.ViaParents) > 0 {
		return fmt.Sprintf("transitive (%s)", strings.Join(e.ViaParents, ", "))
	}
	return relation
}

// renderScanDetailed prints a summary table followed by rich per-package box output.
// The two sections are separated by markers for machine extraction.
// allEntries is used for summary counts; displayEntries for the table rows and detailed boxes.
// filterActive indicates whether --show-only was explicitly provided.
func renderScanDetailed(w io.Writer, allEntries, displayEntries []domainaudit.AuditEntry, filterActive bool, skipped *scanapp.TransitiveSkipped) error {
	// Summary table section
	if _, err := fmt.Fprintln(w, MarkerSummaryTableBegin); err != nil {
		return fmt.Errorf("failed to write marker: %w", err)
	}
	if err := renderScanTable(w, allEntries, displayEntries, filterActive, skipped); err != nil {
		return fmt.Errorf("failed to write summary table: %w", err)
	}

	// Detailed report section
	if _, err := fmt.Fprintf(w, "\n%s\n", MarkerDetailedReportBegin); err != nil {
		return fmt.Errorf("failed to write marker: %w", err)
	}

	counter := 0
	for i := range displayEntries {
		counter++
		// Preserve machine-parseable marker outside the box
		if _, err := fmt.Fprintf(w, "\n--- PURL %d ---\n", counter); err != nil {
			return fmt.Errorf("failed to write entry marker: %w", err)
		}
		if err := renderBoxEntry(w, &displayEntries[i]); err != nil {
			return fmt.Errorf("failed to write box entry: %w", err)
		}
	}
	if counter == 0 {
		if _, err := fmt.Fprintln(w, "No results to display"); err != nil {
			return fmt.Errorf("failed to write: %w", err)
		}
	}
	return nil
}

// tableVerdictDisplay returns the verdict string with emoji prefix for table output.
// The result is fixed-width padded so tabwriter aligns subsequent columns correctly
// despite emoji taking variable display width.
func tableVerdictDisplay(v domainaudit.Verdict) string {
	if s, ok := tableVerdictCells[v]; ok {
		return s
	}
	// Verdict added to the domain without being listed below: format on demand
	// rather than rendering a blank cell.
	return formatTableVerdictCell(v)
}

// tableVerdictCells holds the rendered cell for every known verdict.
//
// The cell depends only on the verdict, but renderScanTable formatted one per
// row, which made this the single largest allocation source in table rendering.
// Precomputing costs four strings at init.
var tableVerdictCells = func() map[domainaudit.Verdict]string {
	known := []domainaudit.Verdict{
		domainaudit.VerdictOK,
		domainaudit.VerdictCaution,
		domainaudit.VerdictReplace,
		domainaudit.VerdictReview,
	}
	m := make(map[domainaudit.Verdict]string, len(known))
	for _, v := range known {
		m[v] = formatTableVerdictCell(v)
	}
	return m
}()

// formatTableVerdictCell renders one verdict cell. Both the cache and the
// unknown-verdict fallback go through here so the two cannot format differently.
func formatTableVerdictCell(v domainaudit.Verdict) string {
	icon := verdictIcon(v)
	// Pad verdict text to 7 chars (length of "replace") so columns after it align.
	return fmt.Sprintf("%s %-7s", icon, string(v))
}

// renderScanTable renders the STATUS table format.
// allEntries is used for summary counts; displayEntries for the table rows.
// filterActive indicates whether --show-only was explicitly provided.
// Conditional columns: SOURCE (when multiple sources), RELATION (when relation info present).
func renderScanTable(w io.Writer, allEntries, displayEntries []domainaudit.AuditEntry, filterActive bool, skipped *scanapp.TransitiveSkipped) error {
	showSource := hasMultipleSources(displayEntries)
	showRelation := hasRelationInfo(displayEntries)

	writeHeader := func(tw *tabwriter.Writer) error {
		var cols []string
		cols = append(cols, "STATUS")
		if showSource {
			cols = append(cols, "SOURCE")
		}
		cols = append(cols, "PURL")
		if showRelation {
			cols = append(cols, "RELATION")
		}
		cols = append(cols, "LIFECYCLE")
		cols = append(cols, "BUILD")
		if _, err := fmt.Fprintln(tw, strings.Join(cols, "\t")); err != nil {
			return fmt.Errorf("failed to write table header: %w", err)
		}
		return nil
	}

	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	if err := writeHeader(tw); err != nil {
		return fmt.Errorf("write scan table header: %w", err)
	}

	// Rows are assembled into buffers that persist across iterations, then handed
	// to the tabwriter in one Write. Allocating a fresh []string per row and
	// joining it cost about six allocations per row for bytes the tabwriter
	// consumes immediately.
	//
	// Why not write each cell straight to the tabwriter instead: tabwriter.Writer
	// does not implement io.StringWriter, so io.WriteString falls back to
	// Write([]byte(s)) and allocates a conversion per call. Measured, that traded
	// one allocation per row for nine — fewer bytes, half again as many objects.
	cols := make([]string, 0, maxTableColumns)
	rowBuf := make([]byte, 0, initialRowBufBytes)
	for i := range displayEntries {
		maintenance, _ := entryMaintenanceEOL(&displayEntries[i], "—")
		if a := displayEntries[i].Analysis; a != nil && a.Malicious() {
			maintenance += " ☠ " + a.MaliciousState.AdvisoryID
		} else if a.HasDormantRelease() {
			maintenance += fmt.Sprintf(" ⚠ %dd silence", a.DormantRelease.Burst.SilentDays)
		}
		maintenance = appendRepoStateMarkers(maintenance, displayEntries[i].Analysis)
		cols = cols[:0]
		cols = append(cols, tableVerdictDisplay(displayEntries[i].Verdict))
		if showSource {
			cols = append(cols, sourceDisplayName(displayEntries[i].Source))
		}
		cols = append(cols, displayEntries[i].PURL)
		if showRelation {
			cols = append(cols, formatRelation(&displayEntries[i]))
		}
		cols = append(cols, maintenance)
		cols = append(cols, buildIntegrityDisplay(displayEntries[i].Analysis, displayEntries[i].Verdict))

		rowBuf = appendTabbedRow(rowBuf[:0], cols)
		if _, err := tw.Write(rowBuf); err != nil {
			return fmt.Errorf("failed to write table row: %w", err)
		}
	}
	if err := tw.Flush(); err != nil {
		return fmt.Errorf("failed to flush table output: %w", err)
	}
	// Summary box (always based on all entries)
	if err := renderSummaryBox(w, allEntries, len(displayEntries), filterActive, skipped); err != nil {
		return fmt.Errorf("failed to write summary box: %w", err)
	}
	return nil
}

// appendRepoStateMarkers appends the archived and disabled repository facts to
// a LIFECYCLE cell, after any malicious or dormant-release marker (ADR-0029).
// Plain words, not an emoji: a double-width glyph breaks tabwriter alignment.
func appendRepoStateMarkers(cell string, a *domain.Analysis) string {
	if a.IsArchived() {
		cell += " · archived"
	}
	if a.IsDisabled() {
		cell += " · disabled"
	}
	return cell
}

// maxCSVColumns is the widest a CSV row gets: verdict and purl, the two
// conditional relation columns, then the 21 fixed columns. Rows without
// relation info are shorter — this is the buffer's capacity, not its length.
// Keep in step with the header built in renderScanCSV.
const maxCSVColumns = 25

// initialRowBufBytes is the starting capacity of the reused table row buffer.
// A row is a verdict cell, a PURL and four short fields, so most rows fit
// without growing; the buffer grows once on the first longer row and is reused
// from then on.
const initialRowBufBytes = 256

// maxTableColumns is the widest the scan table gets: STATUS, SOURCE, PURL,
// RELATION, LIFECYCLE, BUILD. SOURCE and RELATION are conditional, so a given
// run may use fewer — this is the row buffer's capacity, not its length.
const maxTableColumns = 6

// appendTabbedRow appends cells separated by tabs and terminated by a newline,
// producing the same bytes as Fprintln of a tab-joined string. Callers pass
// dst[:0] to reuse a buffer across rows.
func appendTabbedRow(dst []byte, cells []string) []byte {
	for i, c := range cells {
		if i > 0 {
			dst = append(dst, '\t')
		}
		dst = append(dst, c...)
	}
	return append(dst, '\n')
}

// renderSummaryBox renders the summary line in a left-border box.
// When isFiltered is true, appends "showing X of Y" to indicate filtered output.
func renderSummaryBox(w io.Writer, allEntries []domainaudit.AuditEntry, shownCount int, isFiltered bool, skipped *scanapp.TransitiveSkipped) error {
	s := computeSummary(allEntries)
	summaryLine := fmt.Sprintf("%d dependencies | ✅ %d ok | ⚠️ %d caution | 🔴 %d replace | 🔍 %d review",
		s.Total, s.OK, s.Caution, s.Replace, s.Review)
	if isFiltered {
		summaryLine += fmt.Sprintf(" | showing %d of %d", shownCount, s.Total)
	}
	if skipped != nil {
		summaryLine += " | " + formatTransitiveSkipped(skipped)
	}
	bar := buildBar("── ", "Summary ", defaultBarWidth)
	if _, err := fmt.Fprintf(w, "\n%s\n│ %s\n└%s\n", bar, summaryLine, strings.Repeat("─", defaultBarWidth-1)); err != nil {
		return fmt.Errorf("failed to write summary box: %w", err)
	}
	return nil
}

// maxSkippedViaShown caps how many parent names the human-readable hint lists.
const maxSkippedViaShown = 3

// formatTransitiveSkipped renders the "N transitive not evaluated (...)" hint
// used in the summary box.
func formatTransitiveSkipped(s *scanapp.TransitiveSkipped) string {
	return fmt.Sprintf("%d transitive not evaluated (%suse --show-transitive)", s.Count, formatSkippedVia(s))
}

// formatSkippedVia renders "via a 7, b 5, c 3, +2 more; " or "" when no parent is known.
func formatSkippedVia(s *scanapp.TransitiveSkipped) string {
	if len(s.Via) == 0 {
		return ""
	}
	parts := make([]string, 0, maxSkippedViaShown+1)
	for _, v := range s.TopVia(maxSkippedViaShown) {
		parts = append(parts, fmt.Sprintf("%s %d", v.Name, v.Count))
	}
	if more := len(s.Via) - len(parts); more > 0 {
		parts = append(parts, fmt.Sprintf("+%d more", more))
	}
	return "via " + strings.Join(parts, ", ") + "; "
}

// writeTransitiveSkippedNotice prints a one-line stderr notice so CI logs show
// that transitive dependencies were not evaluated. It writes nothing when s is nil.
// The write is best-effort: a failed stderr write must not fail the scan.
func writeTransitiveSkippedNotice(w io.Writer, s *scanapp.TransitiveSkipped) {
	if s == nil {
		return
	}
	noun := "dependencies"
	if s.Count == 1 {
		noun = "dependency"
	}
	_, _ = fmt.Fprintf(w, "scan: %d transitive %s not evaluated (%suse --show-transitive to evaluate them)\n", s.Count, noun, formatSkippedVia(s))
}

// writeNoLockfileEntriesNotice prints a one-line stderr notice when a
// package-lock.json scan evaluated nothing, because --fail-on then passes. Like
// the notice above, it does not depend on the log level.
func writeNoLockfileEntriesNotice(w io.Writer, result *scanapp.Result) {
	if len(result.Entries) > 0 {
		return
	}
	_, _ = fmt.Fprintln(w, "scan: 0 dependencies evaluated from package-lock.json, so --fail-on has nothing to check (development dependencies are left out)")
}

// writeLicenseDeniedNotice writes one line per entry the policy marks
// license-denied. The default table output shows no licenses, so without this
// a CI log would fail with no hint which dependency was denied.
func writeLicenseDeniedNotice(w io.Writer, entries []domainaudit.AuditEntry, policy domainscan.FailPolicy) {
	for i := range entries {
		for _, m := range policy.Matches(&entries[i]) {
			if m == domainscan.FailLicenseDenied { // best-effort stderr notice; write errors ignored
				_, _ = fmt.Fprintf(w, "%s: %s (%s)\n", domainscan.FailLicenseDenied, entries[i].PURL, entries[i].Analysis.RequestedVersionLicense.Expression)
			}
		}
	}
}

// writeLicenseUncheckedNotice writes one line counting the entries that have an
// analysis but an empty version license, which --deny-licenses cannot check.
// It writes nothing without a deny list or when every entry has one.
// See ADR-0040.
func writeLicenseUncheckedNotice(w io.Writer, entries []domainaudit.AuditEntry, policy domainscan.FailPolicy) {
	if !policy.DeniesLicenses() {
		return
	}
	n := 0
	for i := range entries {
		if a := entries[i].Analysis; a != nil && a.RequestedVersionLicense.Expression == "" {
			n++
		}
	}
	if n == 0 {
		return
	}
	verbs := "dependencies have no version license and were"
	if n == 1 {
		verbs = "dependency has no version license and was"
	}
	_, _ = fmt.Fprintf(w, "license-unchecked: %d %s not checked by --deny-licenses\n", n, verbs) // best-effort stderr notice
}

// buildIntegrityDisplay returns the BUILD column text for table output.
// Format: "Label score" (e.g., "Hardened 8.1") or "—" for Ungraded/missing/replace.
func buildIntegrityDisplay(a *domain.Analysis, verdict domainaudit.Verdict) string {
	if a == nil || verdict == domainaudit.VerdictReplace {
		return "—"
	}
	br := a.GetBuildHealthResult()
	if br == nil || br.Label == "" || br.Label == string(domain.BuildLabelUngraded) {
		return "—"
	}
	if scoreStr, ok := br.Meta["score"]; ok && scoreStr != "" && scoreStr != domain.ScoreUngraded {
		return fmt.Sprintf("%s %s", br.Label, scoreStr)
	}
	return br.Label
}

type maintenanceNoticeJSON struct {
	// ID preserves the listed identifier, including a GHSA mirror.
	ID string `json:"id"`
	// Relation describes the notice relative to the scanned package.
	Relation string `json:"relation"`
	// Via names the affected dependency and version, or is empty for direct notices.
	Via string `json:"via"`
}

// enrichedJSONEntry is the DTO for --format json with full analysis data.
type enrichedJSONEntry struct {
	PURL                string                `json:"purl"`
	Verdict             string                `json:"verdict"`
	Lifecycle           string                `json:"lifecycle"`
	Malicious           *maliciousJSON        `json:"malicious,omitempty"`
	MaliciousCheck      string                `json:"malicious_check,omitempty"`
	DormantRelease      *dormantJSON          `json:"dormant_release,omitempty"`
	ReleaseAge          *releaseAgeJSON       `json:"release_age,omitempty"`
	PackageAge          *packageAgeJSON       `json:"package_age,omitempty"`
	Existence           *existenceJSON        `json:"existence,omitempty"`
	MaintainerDomain    *maintainerDomainJSON `json:"maintainer_domain,omitempty"`
	BuildIntegrity      string                `json:"build_integrity,omitempty"`
	BuildIntegrityScore *float64              `json:"build_integrity_score,omitempty"`
	Successor           string                `json:"successor,omitempty"`

	RepoURL        string            `json:"repo_url,omitempty"`
	Archived       bool              `json:"archived"`
	Disabled       bool              `json:"disabled"`
	OverallScore   float64           `json:"overall_score"`
	DependentCount int               `json:"dependent_count,omitempty"`
	Dependents     *dependentsJSON   `json:"dependents,omitempty"`
	Dependencies   *dependenciesJSON `json:"dependencies,omitempty"`
	StableVersion  string            `json:"stable_version,omitempty"`
	ProjectLicense string            `json:"project_license,omitempty"`
	VersionLicense string            `json:"version_license,omitempty"`

	// AdvisoryCount is the total number of advisories (direct + transitive).
	AdvisoryCount       int     `json:"advisory_count,omitempty"`
	MaxAdvisorySeverity string  `json:"max_advisory_severity,omitempty"`
	MaxCVSS3Score       float64 `json:"max_cvss3_score,omitempty"`
	// MaxCVSS4Score covers only advisories without a deps.dev v3 score. See ADR-0037.
	MaxCVSS4Score *float64 `json:"max_cvss4_score,omitempty"`

	// DirectAdvisoryCount is the number of advisories affecting the package directly.
	DirectAdvisoryCount int `json:"direct_advisory_count,omitempty"`
	// TransitiveAdvisoryCount is the number of advisories from transitive dependencies.
	TransitiveAdvisoryCount       int      `json:"transitive_advisory_count,omitempty"`
	MaxTransitiveAdvisorySeverity string   `json:"max_transitive_advisory_severity,omitempty"`
	MaxTransitiveCVSS3Score       float64  `json:"max_transitive_cvss3_score,omitempty"`
	MaxTransitiveCVSS4Score       *float64 `json:"max_transitive_cvss4_score,omitempty"`

	// MaintenanceNotices lists the selected release's notices in advisory order.
	MaintenanceNotices []maintenanceNoticeJSON `json:"maintenance_notices"`

	Reason string `json:"reason,omitempty"`
	// DependencyAdvisoryAge names the dependency advisory that decided the
	// lifecycle label of a dormant package (ADR-0032). Status "unknown" means
	// the OSV lookup failed and the label might have been EOL-Effective.
	DependencyAdvisoryAge *dependencyAdvisoryAgeJSON `json:"dependency_advisory_age,omitempty"`
	Error                 string                     `json:"error,omitempty"`
	Source                string                     `json:"source,omitempty"`
	Via                   string                     `json:"via,omitempty"`
	Relation              string                     `json:"relation,omitempty"`
	RelationVia           []string                   `json:"relation_via,omitempty"`
}

type dependencyAdvisoryAgeJSON struct {
	Status           domain.DependencyAdvisoryAgeStatus `json:"status"`
	AdvisoryID       string                             `json:"advisory_id"`
	Dependency       string                             `json:"dependency,omitempty"`
	Published        time.Time                          `json:"published,omitzero"`
	EligibleOn       time.Time                          `json:"eligible_on,omitzero"`
	ReviewedSeverity string                             `json:"reviewed_severity,omitempty"`
}

type dependentsJSON struct {
	Source  domain.DependentsSource `json:"source"`
	Version string                  `json:"version,omitempty"`
	Direct  *int                    `json:"direct,omitempty"`
	Total   *int                    `json:"total,omitempty"`
}

// dependenciesJSON reports what the graph's version depends on. See ADR-0034.
type dependenciesJSON struct {
	Source     string `json:"source"`
	Version    string `json:"version"`
	Direct     int    `json:"direct"`
	Transitive int    `json:"transitive"`
}

type maliciousJSON struct {
	AdvisoryID string                `json:"advisory_id"`
	Summary    string                `json:"summary"`
	Reference  string                `json:"reference"`
	Scope      domain.MaliciousScope `json:"scope"`
}

// dormantJSON is the dormant-release marker (ADR-0028) in --format json.
type dormantJSON struct {
	Kind          domain.DormantReleaseKind `json:"kind"`
	PublishedAt   time.Time                 `json:"published_at"`
	SilentDays    int                       `json:"silent_days"`
	BurstVersions []string                  `json:"burst_versions"`
	Lines         []string                  `json:"lines"`
	Removed       bool                      `json:"removed"`
	Until         time.Time                 `json:"until"`
}

// releaseAgeJSON is the publish-age marker in --format json. See ADR-0031.
type releaseAgeJSON struct {
	Status      string    `json:"status"`
	PublishedAt time.Time `json:"published_at,omitzero"`
	Source      string    `json:"source,omitempty"`
	WindowDays  int       `json:"window_days"`
	Until       time.Time `json:"until,omitzero"`
}

type existenceJSON struct {
	Status string `json:"status"`
	Source string `json:"source"`
}

type packageAgeJSON struct {
	FirstPublished time.Time `json:"first_published"`
	Days           int       `json:"days"`
	VersionCount   int       `json:"version_count"`
	SourceRepo     string    `json:"source_repo"`
	NewPackage     bool      `json:"new_package"`
}

type maintainerDomainJSON struct {
	VersionPublisher  domain.VersionPublisherKind     `json:"version_publisher,omitempty"`
	Flagged           []maintainerDomainFindingJSON   `json:"flagged"`
	Unchecked         int                             `json:"unchecked"`
	LookupFailed      int                             `json:"lookup_failed"`
	UncheckedFindings []maintainerDomainUncheckedJSON `json:"unchecked_findings"`
}

type maintainerDomainUncheckedJSON struct {
	Account string                        `json:"account"`
	Domain  string                        `json:"domain"`
	Reason  domain.MaintainerDomainReason `json:"reason"`
}

// maintainerDomainFindingJSON omits registered when RDAP gave no registration
// date (unregistered, and lapsing without a date).
type maintainerDomainFindingJSON struct {
	Account                string                      `json:"account"`
	Domain                 string                      `json:"domain"`
	Kind                   domain.MaintainerDomainKind `json:"kind"`
	FirstSeen              time.Time                   `json:"first_seen"`
	Registered             time.Time                   `json:"registered,omitzero"`
	Registrar              string                      `json:"registrar,omitempty"`
	DropCatch              bool                        `json:"drop_catch"`
	PublisherEmailEvidence *publisherEmailEvidenceJSON `json:"publisher_email_evidence,omitempty"`
	PackagePublish         *packagePublishJSON         `json:"package_publish,omitempty"`
}

type packagePublishJSON struct {
	Status          domain.PackagePublishStatus `json:"status"`
	LastPublishedAt time.Time                   `json:"last_published_at,omitzero"`
	Version         string                      `json:"version,omitempty"`
}

func newPackagePublishJSON(p *domain.PackagePublish) *packagePublishJSON {
	if p == nil {
		return nil
	}
	return &packagePublishJSON{Status: p.Status, LastPublishedAt: p.LastPublishedAt, Version: p.Version}
}

type publisherEmailEvidenceJSON struct {
	Status                 domain.PublisherEmailStatus          `json:"status"`
	Source                 string                               `json:"source"`
	Scope                  domain.PublisherEvidenceScope        `json:"scope"`
	AccountHistoryComplete bool                                 `json:"account_history_complete"`
	LatestObserved         *publisherLatestObservedJSON         `json:"latest_observed,omitempty"`
	DomainRelation         domain.PublisherDomainRelation       `json:"domain_relation"`
	RegistrationRelation   domain.PublisherRegistrationRelation `json:"registration_relation"`
	NewerPublishUnknown    bool                                 `json:"newer_publish_unknown"`
}

type publisherLatestObservedJSON struct {
	PublishedAt time.Time `json:"published_at"`
	Package     string    `json:"package"`
	Version     string    `json:"version"`
	EmailDomain string    `json:"email_domain,omitempty"`
}

func newPublisherEmailEvidenceJSON(e *domain.PublisherEmailEvidence) *publisherEmailEvidenceJSON {
	if e == nil {
		return nil
	}
	out := &publisherEmailEvidenceJSON{Status: e.Status, Source: e.Source, Scope: e.Scope, AccountHistoryComplete: e.AccountHistoryComplete, DomainRelation: e.DomainRelation, RegistrationRelation: e.RegistrationRelation, NewerPublishUnknown: e.NewerPublishUnknown}
	if o := e.LatestObserved; o != nil {
		out.LatestObserved = &publisherLatestObservedJSON{PublishedAt: o.PublishedAt, Package: o.Package, Version: o.Version, EmailDomain: o.EmailDomain}
	}
	return out
}

type enrichedJSONOutput struct {
	Summary       jsonSummary         `json:"summary"`
	Entries       []enrichedJSONEntry `json:"packages"`
	Filtered      bool                `json:"filtered,omitempty"`
	Shown         int                 `json:"shown"`
	RDAPBootstrap *rdapBootstrapJSON  `json:"rdap_bootstrap,omitempty"`
	// TransitiveSkipped is omitted when nothing was skipped (no transitive
	// dependencies, or --show-transitive was set).
	TransitiveSkipped *transitiveSkippedJSON `json:"transitive_skipped,omitempty"`
}

// transitiveSkippedJSON reports transitive dependencies dropped before evaluation.
type transitiveSkippedJSON struct {
	Count int            `json:"count"`
	Via   map[string]int `json:"via"`
}

// rdapBootstrapJSON reports the IANA RDAP service list --maintainer-domain used.
type rdapBootstrapJSON struct {
	Source      domain.RDAPBootstrapSource `json:"source"`
	Publication string                     `json:"publication"`
}

// renderScanJSON renders the JSON output format.
// filterActive indicates whether --show-only was explicitly provided.
// bootstrap, when non-nil, is written as rdap_bootstrap.
func renderScanJSON(w io.Writer, allEntries, displayEntries []domainaudit.AuditEntry, filterActive bool, bootstrap *domain.RDAPBootstrapInfo, skipped *scanapp.TransitiveSkipped) error {
	out := enrichedJSONOutput{
		Summary: computeSummary(allEntries),
		Entries: make([]enrichedJSONEntry, 0, len(displayEntries)),
	}
	if bootstrap != nil {
		out.RDAPBootstrap = &rdapBootstrapJSON{Source: bootstrap.Source, Publication: bootstrap.Publication}
	}
	if skipped != nil {
		via := skipped.Via
		if via == nil {
			via = map[string]int{}
		}
		out.TransitiveSkipped = &transitiveSkippedJSON{Count: skipped.Count, Via: via}
	}
	if filterActive {
		out.Filtered = true
		out.Shown = len(displayEntries)
	}
	for i := range displayEntries {
		out.Entries = append(out.Entries, newEnrichedJSONEntry(&displayEntries[i]))
	}

	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	if err := enc.Encode(out); err != nil {
		return fmt.Errorf("failed to encode JSON output: %w", err)
	}
	return nil
}

// newEnrichedJSONEntry converts a single AuditEntry into the enriched JSON DTO.
func newEnrichedJSONEntry(e *domainaudit.AuditEntry) enrichedJSONEntry {
	maintenance, _ := entryMaintenanceEOL(e, "—")

	je := enrichedJSONEntry{
		PURL:               e.PURL,
		Verdict:            string(e.Verdict),
		Lifecycle:          maintenance,
		Error:              e.ErrorMsg,
		Source:             string(e.Source),
		Via:                e.Via,
		Relation:           e.Relation.String(),
		RelationVia:        e.ViaParents,
		MaintenanceNotices: []maintenanceNoticeJSON{},
	}

	a := e.Analysis
	if a == nil {
		je.BuildIntegrity = string(domain.BuildLabelUngraded)
		return je
	}

	je.RepoURL = a.RepoURL
	je.OverallScore = a.OverallScore
	je.DependentCount = a.DependentCount
	if d := a.Dependents; d != nil {
		je.Dependents = &dependentsJSON{Source: d.Source, Version: d.Version, Direct: d.Direct, Total: d.Total}
	}
	if a.HasRuntimeDependencyCounts() {
		je.Dependencies = &dependenciesJSON{Source: domain.DependencyGraphSourceDepsDev, Version: a.DependencyGraphVersion, Direct: a.DirectDepsCount, Transitive: a.TransitiveDepsCount}
	}
	je.Successor = a.EOL.Successor
	je.Archived = a.IsArchived()
	je.Disabled = a.IsDisabled()
	if a.Malicious() {
		je.Malicious = &maliciousJSON{AdvisoryID: a.MaliciousState.AdvisoryID, Summary: a.MaliciousState.Summary, Reference: a.MaliciousState.Reference, Scope: a.MaliciousState.Scope}
	} else if a.MaliciousState != nil && a.MaliciousState.Status == domain.MaliciousStatusLookupFailed {
		je.MaliciousCheck = "unknown"
	}
	if d := a.DependencyAdvisoryAge(); d != nil {
		je.DependencyAdvisoryAge = &dependencyAdvisoryAgeJSON{Status: d.Status, AdvisoryID: d.AdvisoryID, Dependency: d.Dependency,
			Published: d.Published, EligibleOn: d.EligibleOn, ReviewedSeverity: d.ReviewedSeverity}
	}
	if a.HasDormantRelease() {
		d := a.DormantRelease
		je.DormantRelease = &dormantJSON{Kind: d.Kind, PublishedAt: d.Burst.PublishedAt, SilentDays: d.Burst.SilentDays,
			BurstVersions: d.Burst.Versions, Lines: d.Burst.Lines, Removed: d.Burst.Removed, Until: d.Until}
	}
	if a.ReleaseAge != nil {
		r := a.ReleaseAge
		je.ReleaseAge = &releaseAgeJSON{Status: string(r.Status), PublishedAt: r.PublishedAt, Source: string(r.Source), WindowDays: r.WindowDays, Until: r.Until}
	}
	if x := a.Existence; x != nil {
		je.Existence = &existenceJSON{Status: string(x.Status), Source: x.Source}
	}
	if p := a.PackageAge; p != nil {
		je.PackageAge = &packageAgeJSON{FirstPublished: p.FirstPublished, Days: p.Days, VersionCount: p.VersionCount, SourceRepo: p.SourceRepo, NewPackage: p.NewPackage}
	}
	if a.MaintainerDomain != nil {
		m := &maintainerDomainJSON{VersionPublisher: a.MaintainerDomain.AnalysedVersionPublisher, Flagged: []maintainerDomainFindingJSON{}, UncheckedFindings: []maintainerDomainUncheckedJSON{}}
		for _, f := range a.MaintainerDomain.Findings {
			switch {
			case f.Kind == domain.MaintainerDomainUnchecked:
				m.Unchecked++
				m.UncheckedFindings = append(m.UncheckedFindings, maintainerDomainUncheckedJSON{Account: f.Account, Domain: f.Domain, Reason: f.Reason})
			case f.Kind == domain.MaintainerDomainLookupFailed:
				m.LookupFailed++
			case f.Kind.WarrantsNotice():
				m.Flagged = append(m.Flagged, maintainerDomainFindingJSON{Account: f.Account, Domain: f.Domain, Kind: f.Kind, FirstSeen: f.FirstSeen, Registered: f.Registered, Registrar: f.Registrar, DropCatch: f.DropCatch, PublisherEmailEvidence: newPublisherEmailEvidenceJSON(f.PublisherEmailEvidence), PackagePublish: newPackagePublishJSON(f.PackagePublish)})
			}
		}
		je.MaintainerDomain = m
	}

	if a.ReleaseInfo != nil {
		if a.ReleaseInfo.StableVersion != nil {
			je.StableVersion = a.ReleaseInfo.StableVersion.Version
		}

		if vd := a.ReleaseInfo.LatestVersionDetail(); vd != nil {
			je.MaintenanceNotices = make([]maintenanceNoticeJSON, len(vd.MaintenanceNotices))
			for i, n := range vd.MaintenanceNotices {
				je.MaintenanceNotices[i] = maintenanceNoticeJSON{ID: n.ID, Relation: n.Relation, Via: n.DependencyName}
			}
			je.AdvisoryCount = len(vd.Advisories)
			je.DirectAdvisoryCount = vd.DirectAdvisoryCount()
			if maxScore := vd.MaxCVSS3(); maxScore > 0 {
				je.MaxCVSS3Score = maxScore
			}
			if score, known := vd.MaxCVSS4(); known {
				je.MaxCVSS4Score = &score
			}
			if score, known := vd.MaxEffectiveSeverityScore(); known {
				je.MaxAdvisorySeverity = domain.SeverityFromScore(score, known)
			}
			je.TransitiveAdvisoryCount = vd.TransitiveAdvisoryCount()
			if maxTScore := vd.MaxTransitiveCVSS3(); maxTScore > 0 {
				je.MaxTransitiveCVSS3Score = maxTScore
			}
			if score, known := vd.MaxTransitiveCVSS4(); known {
				je.MaxTransitiveCVSS4Score = &score
			}
			if score, known := vd.MaxTransitiveEffectiveSeverityScore(); known {
				je.MaxTransitiveAdvisorySeverity = domain.SeverityFromScore(score, known)
			}
		}
	}
	if a.ProjectLicense.Expression != "" {
		je.ProjectLicense = a.ProjectLicense.Expression
	}
	if a.RequestedVersionLicense.Expression != "" {
		je.VersionLicense = a.RequestedVersionLicense.Expression
	}
	if lr := a.GetLifecycleResult(); lr != nil {
		je.Reason = lr.Reason
	}
	if br := a.GetBuildHealthResult(); br != nil && br.Label != "" {
		je.BuildIntegrity = br.Label
		if scoreStr, ok := br.Meta["score"]; ok && scoreStr != "" && scoreStr != domain.ScoreUngraded {
			if score, err := strconv.ParseFloat(scoreStr, 64); err == nil {
				je.BuildIntegrityScore = &score
			}
		}
	} else {
		je.BuildIntegrity = string(domain.BuildLabelUngraded)
	}

	return je
}

func renderScanCSV(w io.Writer, entries []domainaudit.AuditEntry) error {
	cw := csv.NewWriter(w)
	showRelation := hasRelationInfo(entries)

	header := []string{"verdict", "purl"}
	if showRelation {
		header = append(header, "relation", "relation_via")
	}
	header = append(header, "lifecycle", "build_integrity", "build_integrity_score", "successor", "advisory_count", "max_advisory_severity", "max_cvss3_score",
		"direct_advisory_count", "transitive_advisory_count", "max_transitive_advisory_severity", "max_transitive_cvss3_score",
		"repo_url", "source", "via", "malicious_advisory", "dormant_release", "archived", "disabled", "max_cvss4_score", "max_transitive_cvss4_score", "maintenance_notice_count")
	if err := cw.Write(header); err != nil {
		return fmt.Errorf("failed to write CSV header: %w", err)
	}
	// Reused across rows: csv.Writer copies what it needs out of the slice and
	// does not retain it, so one backing array serves every row.
	row := make([]string, 0, maxCSVColumns)

	for i := range entries {
		e := &entries[i]
		maintenance, _ := entryMaintenanceEOL(e, "")

		successor := ""
		repoURL := ""
		advisoryCount := ""
		maintenanceNoticeCount := ""
		maxSeverity := ""
		maxCVSS3Score := ""
		maxCVSS4Score := ""
		directAdvisoryCount := ""
		transitiveAdvisoryCount := ""
		maxTransitiveSeverity := ""
		maxTransitiveCVSS3Score := ""
		maxTransitiveCVSS4Score := ""
		maliciousAdvisory := ""
		dormantRelease := ""
		if a := e.Analysis; a != nil {
			if a.Malicious() {
				maliciousAdvisory = a.MaliciousState.AdvisoryID
			}
			if a.HasDormantRelease() {
				dormantRelease = string(a.DormantRelease.Kind)
			}
			successor = a.EOL.Successor
			repoURL = a.RepoURL
			if a.ReleaseInfo != nil {
				if vd := a.ReleaseInfo.LatestVersionDetail(); vd != nil {
					advisoryCount = fmt.Sprintf("%d", len(vd.Advisories))
					maintenanceNoticeCount = strconv.Itoa(len(vd.MaintenanceNotices))
					if maxScore := vd.MaxCVSS3(); maxScore > 0 {
						maxCVSS3Score = fmt.Sprintf("%.1f", maxScore)
					}
					if score, known := vd.MaxCVSS4(); known {
						maxCVSS4Score = fmt.Sprintf("%.1f", score)
					}
					if score, known := vd.MaxEffectiveSeverityScore(); known {
						maxSeverity = domain.SeverityFromScore(score, known)
					}
					directAdvisoryCount = fmt.Sprintf("%d", vd.DirectAdvisoryCount())
					transitiveAdvisoryCount = fmt.Sprintf("%d", vd.TransitiveAdvisoryCount())
					if maxTScore := vd.MaxTransitiveCVSS3(); maxTScore > 0 {
						maxTransitiveCVSS3Score = fmt.Sprintf("%.1f", maxTScore)
					}
					if score, known := vd.MaxTransitiveCVSS4(); known {
						maxTransitiveCVSS4Score = fmt.Sprintf("%.1f", score)
					}
					if score, known := vd.MaxTransitiveEffectiveSeverityScore(); known {
						maxTransitiveSeverity = domain.SeverityFromScore(score, known)
					}
				}
			}
		}

		buildIntegrity := string(domain.BuildLabelUngraded)
		buildIntegrityScore := ""
		if a := e.Analysis; a != nil {
			if br := a.GetBuildHealthResult(); br != nil {
				if br.Label != "" {
					buildIntegrity = br.Label
				}
				if scoreStr, ok := br.Meta["score"]; ok && scoreStr != "" && scoreStr != domain.ScoreUngraded {
					buildIntegrityScore = scoreStr
				}
			}
		}

		row = append(row[:0], string(e.Verdict), e.PURL)
		if showRelation {
			row = append(row, e.Relation.String(), strings.Join(e.ViaParents, ";"))
		}
		row = append(row, maintenance, buildIntegrity, buildIntegrityScore, successor, advisoryCount, maxSeverity, maxCVSS3Score,
			directAdvisoryCount, transitiveAdvisoryCount, maxTransitiveSeverity, maxTransitiveCVSS3Score,
			repoURL, string(e.Source), e.Via, maliciousAdvisory, dormantRelease,
			strconv.FormatBool(e.Analysis.IsArchived()), strconv.FormatBool(e.Analysis.IsDisabled()), maxCVSS4Score, maxTransitiveCVSS4Score, maintenanceNoticeCount)
		if err := cw.Write(row); err != nil {
			return fmt.Errorf("failed to write CSV row for %s: %w", e.PURL, err)
		}
	}
	cw.Flush()
	if err := cw.Error(); err != nil {
		return fmt.Errorf("failed to flush CSV output: %w", err)
	}
	return nil
}
