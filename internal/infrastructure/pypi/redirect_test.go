package pypi

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// TestGetProjectNotFoundFromRedirectedHostIsAnError pins that a 404 only
// counts as "not found" when the PyPI host itself answered (ADR-0042).
func TestGetProjectNotFoundFromRedirectedHostIsAnError(t *testing.T) {
	t.Parallel()
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	}))
	t.Cleanup(other.Close)
	target := strings.Replace(other.URL, "127.0.0.1", "localhost", 1)
	registry := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target+r.URL.Path, http.StatusFound)
	}))
	t.Cleanup(registry.Close)
	c := NewClient()
	c.SetBaseURL(registry.URL)
	c.SetCacheTTL(0)
	if _, found, err := c.GetProject(context.Background(), "demo"); err == nil || found || !strings.Contains(err.Error(), "redirected host") {
		t.Errorf("GetProject: found=%v err=%v, want a redirected-host error", found, err)
	}
}
