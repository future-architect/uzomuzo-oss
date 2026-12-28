package cli

import (
	"bufio"
	"errors"
	"fmt"
	"log/slog"
	"math/rand"
	"os"
	"strings"

	"github.com/future-architect/uzomuzo-oss/internal/common"
	"github.com/future-architect/uzomuzo-oss/internal/domain/depparser"
)

// maxDescriptionLen limits the length of repository/project descriptions in CLI output.
const maxDescriptionLen = 150

// truncateDescription normalizes to a single line and truncates with an ellipsis when too long.
func truncateDescription(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return s
	}
	// single line normalization
	s = strings.ReplaceAll(s, "\n", " ")
	s = strings.Join(strings.Fields(s), " ")
	// Truncate by rune, not byte, so multi-byte UTF-8 characters are not split.
	if r := []rune(s); len(r) > maxDescriptionLen {
		return string(r[:maxDescriptionLen-1]) + "…"
	}
	return s
}

// randomSample randomly selects a subset of strings (works for PURLs, GitHub URLs, etc.)
func randomSample(items []string, sampleSize int) []string {
	if sampleSize <= 0 || sampleSize >= len(items) {
		return items // return all if sample size is invalid or >= total
	}

	// Create a copy to avoid modifying the original slice
	itemsCopy := make([]string, len(items))
	copy(itemsCopy, items)

	// Shuffle using Go 1.20+ auto-seeded random generation
	rand.Shuffle(len(itemsCopy), func(i, j int) {
		itemsCopy[i], itemsCopy[j] = itemsCopy[j], itemsCopy[i]
	})

	return itemsCopy[:sampleSize]
}

// validateLineRange validates line range options and returns an error if invalid.
func validateLineRange(opts *ProcessingOptions) error {
	if opts.LineStart < 0 || opts.LineEnd < 0 {
		return fmt.Errorf("--line-range values must be non-negative (0 leaves a bound unset: start 0 = from first line, end 0 = to EOF)")
	}
	if opts.LineStart > 0 && opts.LineEnd > 0 && opts.LineEnd < opts.LineStart {
		return fmt.Errorf("--line-range end must be >= start (start=%d, end=%d)", opts.LineStart, opts.LineEnd)
	}
	return nil
}

// categorizeInputs separates PURLs and GitHub URLs from mixed input.
func categorizeInputs(inputs []string) (purls []string, githubURLs []string) {
	for _, input := range inputs {
		input = strings.TrimSpace(input)
		if input == "" {
			continue
		}

		if strings.HasPrefix(input, "pkg:") {
			purls = append(purls, input)
		} else if common.IsValidGitHubURL(input) {
			githubURLs = append(githubURLs, input)
		} else {
			slog.Warn("Unsupported input format",
				"input", input,
				"suggestion", "Expected PURL (pkg:) or GitHub URL format")
		}
	}
	return purls, githubURLs
}

// unrecognizedLineThreshold is the fraction of non-blank, non-comment lines that must be
// unrecognized (neither PURL nor GitHub URL) before categorizeFileLines returns an error.
// This catches cases where a structured file (e.g., go.mod) bypasses format detection and
// is silently misinterpreted as a PURL list.
const unrecognizedLineThreshold = 0.5

// supportedFileInputs names every input --file accepts, for error messages.
const supportedFileInputs = "CycloneDX SBOM (JSON), go.mod, package-lock.json (npm), GitHub Actions workflow YAML, " +
	"or a list with one PURL or GitHub URL per line"

// sbomHint tells users of other dependency files how to scan them.
const sbomHint = "for other dependency files, generate an SBOM: trivy fs . --format cyclonedx | uzomuzo scan --sbom -"

// unrecognizedLine is a list line that is neither a PURL nor a GitHub URL.
type unrecognizedLine struct {
	number  int
	content string
}

// categorizeFileLines reads file and categorizes each line (unified function).
func categorizeFileLines(filename string, opts ProcessingOptions) (purls []string, githubURLs []string, locations map[string][]depparser.SourceLocation, err error) {
	file, err := os.Open(filename)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("failed to open file '%s': %w", filename, err)
	}
	defer func() {
		if cerr := file.Close(); cerr != nil && err == nil {
			err = cerr
		}
	}()

	locations = make(map[string][]depparser.SourceLocation)
	scanner := bufio.NewScanner(file)
	lineNum := 0
	var unrecognized []unrecognizedLine
	contentLines := 0

	for scanner.Scan() {
		lineNum++
		// Apply pre-filter: skip until start
		if opts.LineStart > 0 && lineNum < opts.LineStart {
			continue
		}
		if opts.LineEnd > 0 && lineNum > opts.LineEnd {
			break // early stop once beyond end
		}

		line := strings.TrimSpace(scanner.Text())
		// Skip empty lines and comments (still count in line numbers above)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}

		contentLines++
		if strings.HasPrefix(line, "pkg:") {
			purls = append(purls, line)
			locations[line] = append(locations[line], depparser.SourceLocation{Line: lineNum})
		} else if common.IsValidGitHubURL(line) {
			githubURLs = append(githubURLs, line)
			locations[line] = append(locations[line], depparser.SourceLocation{Line: lineNum})
		} else {
			unrecognized = append(unrecognized, unrecognizedLine{number: lineNum, content: line})
		}
	}

	if err := scanner.Err(); err != nil {
		// A PURL or URL never fills the scanner's buffer; minified JSON does.
		if errors.Is(err, bufio.ErrTooLong) {
			return nil, nil, nil, fmt.Errorf("file '%s' is not a supported input: line %d is too long for a PURL or GitHub URL. Supported files: %s; %s",
				filename, lineNum+1, supportedFileInputs, sbomHint)
		}
		return nil, nil, nil, fmt.Errorf("error reading file '%s': %w", filename, err)
	}

	// If the majority of content lines are unrecognized, the file is likely another
	// format, so one error replaces the warning per line.
	if contentLines > 0 && float64(len(unrecognized))/float64(contentLines) > unrecognizedLineThreshold {
		return nil, nil, nil, fmt.Errorf(
			"file '%s' is not a supported input: %d of %d lines are not a PURL or GitHub URL (first: line %d, %.60q). Supported files: %s; %s",
			filename, len(unrecognized), contentLines, unrecognized[0].number, unrecognized[0].content, supportedFileInputs, sbomHint)
	}

	for _, u := range unrecognized {
		slog.Warn("Unsupported line format",
			"file", filename,
			"line", u.number,
			"content", u.content,
			"suggestion", "Expected PURL (pkg:) or GitHub URL format")
	}

	return purls, githubURLs, locations, nil
}

// ProcessingOptions govern how scan input processing behaves for both direct
// arguments and file-based input.
type ProcessingOptions struct {
	SampleSize    int
	Filename      string
	IsDirectInput bool
	// LineStart and LineEnd define an optional 1-based inclusive line range filter for file mode.
	// If both are zero, no range filtering is applied. If LineEnd is zero, it means EOF.
	LineStart int
	LineEnd   int
}
