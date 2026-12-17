package pypi

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// TestGetProjectNotFoundFromRedirectedHostIsAnError pins that a 404 only
// counts as "not found" when the PyPI host itself answered (ADR-0043).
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

// TestFromOtherHostOn200 pins that a 200 delivered by a host the request was
// redirected to is flagged, a same-host 200 is not, and a cache hit keeps the
// flag (ADR-0043).
func TestFromOtherHostOn200(t *testing.T) {
	t.Parallel()
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"info":{"name":"demo","version":"1.0.0"},"urls":[],"releases":{}}`))
	}))
	t.Cleanup(other.Close)
	target := strings.Replace(other.URL, "127.0.0.1", "localhost", 1)
	registry := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target+r.URL.Path, http.StatusFound)
	}))
	t.Cleanup(registry.Close)

	for _, tc := range []struct {
		name string
		base string
		want bool
	}{
		{"redirected to another host", registry.URL, true},
		{"same host", other.URL, false},
	} {
		c := NewClient()
		c.SetBaseURL(tc.base)
		// The second call of each pair is served from the cache.
		for _, round := range []string{"fetch", "cache hit"} {
			p, found, err := c.GetProject(context.Background(), "demo")
			if err != nil || !found || p.FromOtherHost != tc.want {
				t.Errorf("%s %s: GetProject p=%+v found=%v err=%v, want FromOtherHost=%v", tc.name, round, p, found, err, tc.want)
			}
			v, found, err := c.GetVersion(context.Background(), "demo", "1.0.0")
			if err != nil || !found || v.FromOtherHost != tc.want {
				t.Errorf("%s %s: GetVersion v=%+v found=%v err=%v, want FromOtherHost=%v", tc.name, round, v, found, err, tc.want)
			}
		}
	}
}
