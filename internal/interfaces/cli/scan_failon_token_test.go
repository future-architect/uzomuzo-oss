package cli

import (
	"context"
	"strings"
	"testing"

	domaincfg "github.com/future-architect/uzomuzo-oss/internal/domain/config"
)

// TestRunScanRejectsInvalidDenyLicenses pins that a bad --deny-licenses entry
// fails during policy parsing, before any network call, and names the entry.
func TestRunScanRejectsInvalidDenyLicenses(t *testing.T) {
	cfg := &domaincfg.Config{}
	err := RunScan(context.Background(), cfg, []string{"pkg:npm/through@2.3.8"}, ScanOptions{DenyLicensesRaw: "not a license"}, nil, nil, nil, nil, nil)
	if err == nil || !strings.Contains(err.Error(), "not a license") || !strings.Contains(err.Error(), "--deny-licenses") {
		t.Fatalf("RunScan with invalid deny entry: err = %v, want error naming the entry", err)
	}
}

// TestRunScanRejectsRepositoryFactsWithoutToken pins that a tokenless scan
// refuses --fail-on archived / disabled instead of passing entries whose
// repository state was never read. See ADR-0029.
func TestRunScanRejectsRepositoryFactsWithoutToken(t *testing.T) {
	for _, raw := range []string{"archived", "disabled", "stalled,disabled"} {
		t.Run(raw, func(t *testing.T) {
			cfg := &domaincfg.Config{}
			err := RunScan(context.Background(), cfg, []string{"pkg:npm/through@2.3.8"}, ScanOptions{FailOnRaw: raw}, nil, nil, nil, nil, nil)
			if err == nil || !strings.Contains(err.Error(), "GITHUB_TOKEN") {
				t.Fatalf("RunScan --fail-on %s without a token: err = %v, want a GITHUB_TOKEN error", raw, err)
			}
		})
	}
}
