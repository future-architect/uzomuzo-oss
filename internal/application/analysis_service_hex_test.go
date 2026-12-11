package application

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/future-architect/uzomuzo-oss/internal/domain/config"
)

// TestNewAnalysisServiceFromConfig_HexAPIKey pins that Config.Hex.APIKey
// reaches the shared hex.pm client as the Authorization header.
func TestNewAnalysisServiceFromConfig_HexAPIKey(t *testing.T) {
	tests := []struct {
		name     string
		key      string
		wantAuth string
	}{
		{name: "key set", key: "hexkey", wantAuth: "hexkey"},
		{name: "no key", key: "", wantAuth: ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			gotAuth := make(chan string, 1)
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				gotAuth <- r.Header.Get("Authorization")
				_, _ = w.Write([]byte(`{"meta":{"links":{"GitHub":"https://github.com/a/b"}}}`))
			}))
			defer srv.Close()

			cfg := config.NewConfigWithDefaults()
			cfg.Hex.APIKey = tt.key
			s := NewAnalysisServiceFromConfig(cfg)
			if s.hexClient == nil {
				t.Fatal("hexClient not wired")
			}
			s.hexClient.SetBaseURL(srv.URL)
			if _, err := s.hexClient.GetRepoURL(context.Background(), "pkg"); err != nil {
				t.Fatalf("GetRepoURL error: %v", err)
			}
			if got := <-gotAuth; got != tt.wantAuth {
				t.Errorf("Authorization = %q, want %q", got, tt.wantAuth)
			}
		})
	}
}
