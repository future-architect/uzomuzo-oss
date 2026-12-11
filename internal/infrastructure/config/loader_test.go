package config

import (
	"context"
	"testing"
)

func TestLoad_HexAPIKey(t *testing.T) {
	tests := []struct {
		name string
		env  string
		want string
	}{
		{name: "unset", env: "", want: ""},
		{name: "trimmed", env: "  hexkey  ", want: "hexkey"},
		{name: "whitespace only", env: "   ", want: ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("HEX_API_KEY", tt.env)
			cfg, err := NewConfigService().Load(context.Background())
			if err != nil {
				t.Fatalf("Load failed: %v", err)
			}
			if cfg.Hex.APIKey != tt.want {
				t.Errorf("Hex.APIKey = %q, want %q", cfg.Hex.APIKey, tt.want)
			}
		})
	}
}
