package npmjs

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// TestNotFoundFromRedirectedHostIsAnError pins that a 404 only counts as
// "not found" when the registry host itself answered (ADR-0043).
func TestNotFoundFromRedirectedHostIsAnError(t *testing.T) {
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

	if _, found, err := c.GetPublishHistory(context.Background(), "demo"); err == nil || found || !strings.Contains(err.Error(), "redirected host") {
		t.Errorf("GetPublishHistory: found=%v err=%v, want a redirected-host error", found, err)
	}
	if _, found, err := c.GetDeprecation(context.Background(), "", "demo", "1.0.0"); err == nil || found || !strings.Contains(err.Error(), "redirected host") {
		t.Errorf("GetDeprecation: found=%v err=%v, want a redirected-host error", found, err)
	}
}

// TestPackumentName pins that both readers expose the packument's "name".
func TestPackumentName(t *testing.T) {
	t.Parallel()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"name":"@scope/pkg","time":{},"versions":{}}`))
	}))
	t.Cleanup(srv.Close)
	c := NewClient()
	c.SetBaseURL(srv.URL)
	h, found, err := c.GetPublishHistory(context.Background(), "@scope/pkg")
	if err != nil || !found || h.Name != "@scope/pkg" {
		t.Fatalf("GetPublishHistory: h=%+v found=%v err=%v", h, found, err)
	}
	d, found, err := c.GetDeprecation(context.Background(), "@scope", "pkg", "1.0.0")
	if err != nil || !found || d.Name != "@scope/pkg" {
		t.Fatalf("GetDeprecation: d=%+v found=%v err=%v", d, found, err)
	}
	for _, tc := range []struct {
		got, want string
		same      bool
	}{
		{"@scope/pkg", "@scope/pkg", true},
		{"JSONStream", "JSONStream", true},
		{"jsonstream", "JSONStream", false},
		{"", "demo", false},
		{"another-package", "demo", false},
	} {
		if got := SamePackage(tc.got, tc.want); got != tc.same {
			t.Errorf("SamePackage(%q, %q) = %v, want %v", tc.got, tc.want, got, tc.same)
		}
	}
}

// TestFromOtherHostOn200 pins that a 200 delivered by a host the request was
// redirected to is flagged, and a same-host 200 is not (ADR-0043).
func TestFromOtherHostOn200(t *testing.T) {
	t.Parallel()
	body := `{"name":"demo","time":{},"versions":{}}`
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(body))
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
		h, found, err := c.GetPublishHistory(context.Background(), "demo")
		if err != nil || !found || h.FromOtherHost != tc.want {
			t.Errorf("%s: GetPublishHistory h=%+v found=%v err=%v, want FromOtherHost=%v", tc.name, h, found, err, tc.want)
		}
		d, found, err := c.GetDeprecation(context.Background(), "", "demo", "1.0.0")
		if err != nil || !found || d.FromOtherHost != tc.want {
			t.Errorf("%s: GetDeprecation d=%+v found=%v err=%v, want FromOtherHost=%v", tc.name, d, found, err, tc.want)
		}
	}
}
