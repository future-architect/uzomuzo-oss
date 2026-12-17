package uzomuzo_test

import (
	"slices"
	"testing"

	"github.com/future-architect/uzomuzo-oss/pkg/uzomuzo"
)

// TestVersionDetailMaintenanceNotices checks the public release and advisory API.
func TestVersionDetailMaintenanceNotices(t *testing.T) {
	t.Parallel()
	own := uzomuzo.Advisory{ID: "RUSTSEC-2020-0144", Relation: "DIRECT"}
	dep := uzomuzo.Advisory{ID: "RUSTSEC-2024-0370", Relation: "TRANSITIVE", DependencyName: "proc-macro-error@1.0.4"}
	real := uzomuzo.Advisory{ID: "GHSA-real", CVSS3Score: 7.5}
	release := uzomuzo.ReleaseInfo{StableVersion: &uzomuzo.VersionDetail{
		Version:            "0.10.0",
		Advisories:         []uzomuzo.Advisory{real},
		MaintenanceNotices: []uzomuzo.Advisory{own, dep},
	}}
	vd := release.LatestVersionDetail()
	if vd == nil {
		t.Fatal("missing stable version")
	}
	if !slices.Equal(vd.MaintenanceNotices, []uzomuzo.Advisory{own, dep}) {
		t.Errorf("notices = %+v", vd.MaintenanceNotices)
	}
	if count, advisories := release.LatestAdvisories(); count != 1 || !slices.Equal(advisories, []uzomuzo.Advisory{real}) {
		t.Errorf("advisories = %+v, count = %d", advisories, count)
	}
}
