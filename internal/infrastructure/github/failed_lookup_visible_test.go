package github

import (
	"net/http"
	"strings"
	"testing"

	"github.com/future-architect/uzomuzo-oss/internal/common"
	domain "github.com/future-architect/uzomuzo-oss/internal/domain/analysis"
)

// Regression test for #695: when deps.dev does not know the package and the
// GitHub lookup fails, the GitHub error must stay on the analysis.
func TestFetchRepositoryStatesKeepsFailedLookupVisible(t *testing.T) {
	c := newStubClient("invalid", stubGitHub{
		"future-architect/uzomuzo-oss-none": {status: http.StatusUnauthorized, body: `{"message":"Bad credentials"}`},
	})
	a := &domain.Analysis{
		RepoURL: "https://github.com/future-architect/uzomuzo-oss-none",
		Error:   common.NewResourceNotFoundError("package not found in deps.dev: pkg:golang/github.com/future-architect/uzomuzo-oss-none"),
	}
	fetchOne(t, c, a)
	if a.Error == nil || !strings.Contains(a.Error.Error(), "GitHub") {
		t.Fatalf("GitHub lookup failure not recorded, error = %v", a.Error)
	}
	if !common.IsResourceNotFoundError(a.Error) {
		t.Fatalf("deps.dev not-found error lost, error = %v", a.Error)
	}
}
