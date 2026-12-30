package application

import (
	"context"
	"errors"
	"testing"

	"github.com/future-architect/uzomuzo-oss/internal/common"
)

func TestGitHubLookupFailed(t *testing.T) {
	notFound := common.NewResourceNotFoundError("package not found in deps.dev")
	auth := common.NewAuthenticationError("GitHub authentication failed", nil)
	canceled := common.NewFetchError("GitHub API request failed", context.Canceled)

	if githubLookupFailed(notFound) {
		t.Fatal("deps.dev not-found alone is not a failed GitHub lookup")
	}
	if !githubLookupFailed(errors.Join(notFound, auth)) {
		t.Fatal("joined authentication failure should count as a failed GitHub lookup")
	}
	if !githubLookupFailed(errors.Join(notFound, canceled)) {
		t.Fatal("joined canceled fetch should count as a failed GitHub lookup")
	}
}
