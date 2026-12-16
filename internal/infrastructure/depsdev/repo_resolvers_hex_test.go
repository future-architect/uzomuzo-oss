package depsdev

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/future-architect/uzomuzo-oss/internal/infrastructure/hex"
)

func TestHexResolver_Resolve(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/packages/plug" {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte(`{"meta":{"links":{"GitHub":"https://github.com/elixir-plug/plug"}}}`))
	}))
	defer srv.Close()
	hc := hex.NewClient()
	hc.SetBaseURL(srv.URL)

	pkg := func(system, p string) *PackageResponse {
		return &PackageResponse{Version: Version{PURL: p, VersionKey: VersionKey{System: system}}}
	}
	tests := []struct {
		name   string
		client *hex.Client
		pkg    *PackageResponse
		want   string
	}{
		{"public package", hc, pkg("HEX", "pkg:hex/plug@1.20.0"), "https://github.com/elixir-plug/plug"},
		{"unknown package", hc, pkg("hex", "pkg:hex/missing@1.0.0"), ""},
		{"private organization package", hc, pkg("hex", "pkg:hex/acme/plug@1.20.0"), ""},
		{"other ecosystem", hc, pkg("cargo", "pkg:cargo/plug@1.20.0"), ""},
		{"no client", nil, pkg("hex", "pkg:hex/plug@1.20.0"), ""},
		{"nil package", hc, nil, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := &hexResolver{client: tt.client}
			got, err := r.Resolve(context.Background(), tt.pkg)
			if err != nil {
				t.Fatalf("Resolve error: %v", err)
			}
			if got != tt.want {
				t.Errorf("Resolve = %q, want %q", got, tt.want)
			}
		})
	}
}

// TestBuildRepoResolvers_Hex pins that WithHex wires the hex.pm resolver in.
func TestBuildRepoResolvers_Hex(t *testing.T) {
	c := &DepsDevClient{}
	for _, r := range c.WithHex(hex.NewClient()).buildRepoResolvers() {
		if r.Name() == "hex" {
			return
		}
	}
	t.Fatal("buildRepoResolvers did not include the hex resolver after WithHex")
}
