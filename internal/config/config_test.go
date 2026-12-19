package config

import "testing"

func TestFromEnvListen(t *testing.T) {
	tests := []struct {
		name string
		env  map[string]string
		want string
	}{
		{"unset", nil, ":8420"},
		{"empty", map[string]string{"TAPESHELF_LISTEN": ""}, ":8420"},
		{"set", map[string]string{"TAPESHELF_LISTEN": "127.0.0.1:9000"}, "127.0.0.1:9000"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := FromEnv(func(name string) string { return tt.env[name] })
			if cfg.Listen != tt.want {
				t.Errorf("Listen = %q, want %q", cfg.Listen, tt.want)
			}
		})
	}
}
