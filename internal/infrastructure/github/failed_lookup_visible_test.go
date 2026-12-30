package github

import (
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/future-architect/uzomuzo-oss/internal/common"
	domain "github.com/future-architect/uzomuzo-oss/internal/domain/analysis"
)

func TestFetchRepositoryStatesKeepsFailedLookupVisible(t *testing.T) {
	for _, prior := range []error{
		common.NewResourceNotFoundError("package not found in deps.dev"),
		errors.New("package lookup failed"),
	} {
		t.Run(prior.Error(), func(t *testing.T) {
			c := newStubClient("invalid", stubGitHub{
				"example/repo": {status: http.StatusUnauthorized, body: `{"message":"Bad credentials"}`},
			})
			a := fetchOne(t, c, &domain.Analysis{RepoURL: "https://github.com/example/repo", Error: prior})
			if !errors.Is(a.Error, prior) || a.Error.Error() != prior.Error() {
				t.Errorf("assessment error = %v, want original %v", a.Error, prior)
			}
			msg := a.GetErrorMessage()
			if !strings.Contains(msg, prior.Error()) || !strings.Contains(msg, "GitHub authentication failed") {
				t.Errorf("expected both failures, got %q", msg)
			}
		})
	}
}
