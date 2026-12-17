package npmjs

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

// TestPackageUnpublished pins that both packument readers flag a package only
// when "time.unpublished" is set and no version is listed (ADR-0043).
func TestPackageUnpublished(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		body string
		want bool
	}{
		{"marker, versions missing", `{"name":"demo","time":{"1.0.0":"2020-01-01T00:00:00Z","unpublished":{"time":"2021-01-01T00:00:00Z"}}}`, true},
		{"marker, versions empty", `{"name":"demo","time":{"unpublished":{"time":"2021-01-01T00:00:00Z"}},"versions":{}}`, true},
		{"marker, a version listed", `{"name":"demo","time":{"unpublished":{"time":"2021-01-01T00:00:00Z"}},"versions":{"1.0.0":{}}}`, false},
		{"no marker, versions missing", `{"name":"demo","time":{"1.0.0":"2020-01-01T00:00:00Z"}}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_, _ = w.Write([]byte(tc.body))
			}))
			t.Cleanup(srv.Close)
			c := NewClient()
			c.SetBaseURL(srv.URL)
			h, found, err := c.GetPublishHistory(t.Context(), "demo")
			if err != nil || !found || h == nil {
				t.Fatalf("GetPublishHistory: %v, found=%v", err, found)
			}
			if h.PackageUnpublished != tc.want {
				t.Errorf("PublishHistory.PackageUnpublished = %v, want %v", h.PackageUnpublished, tc.want)
			}
			info, found, err := c.GetDeprecation(t.Context(), "", "demo", "1.0.0")
			if err != nil || !found || info == nil {
				t.Fatalf("GetDeprecation: %v, found=%v", err, found)
			}
			if info.PackageUnpublished != tc.want {
				t.Errorf("DeprecationInfo.PackageUnpublished = %v, want %v", info.PackageUnpublished, tc.want)
			}
		})
	}
}

// TestPackageUnpublishedRejectsMalformedVersions pins that a "versions" value
// that is not an object does not count as "every version unpublished".
func TestPackageUnpublishedRejectsMalformedVersions(t *testing.T) {
	t.Parallel()
	for _, body := range []string{
		`{"name":"demo","time":{"unpublished":{}},"versions":[]}`,
		`{"name":"demo","time":{"unpublished":{}},"versions":"x"}`,
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte(body))
		}))
		c := NewClient()
		c.SetBaseURL(srv.URL)
		info, found, err := c.GetDeprecation(t.Context(), "", "demo", "1.0.0")
		srv.Close()
		if err != nil || !found || info == nil {
			t.Fatalf("GetDeprecation(%s): %v, found=%v", body, err, found)
		}
		if info.PackageUnpublished {
			t.Errorf("GetDeprecation(%s): PackageUnpublished = true, want false", body)
		}
	}
}
