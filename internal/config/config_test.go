package config

import (
	"strings"
	"testing"
)

func lookup(values map[string]string) Lookup {
	return func(key string) (string, bool) { value, ok := values[key]; return value, ok }
}

func TestDefaultsAndOverrides(t *testing.T) {
	defaults, err := Load(lookup(nil))
	if err != nil || defaults.ListenAddr != "127.0.0.1:8090" || defaults.WorkerCount != 1 || defaults.DataDir != "data" {
		t.Fatalf("defaults: %#v %v", defaults, err)
	}
	cfg, err := Load(lookup(map[string]string{
		"FORGE_LISTEN_ADDR": "[::1]:1234", "FORGE_WORKER_COUNT": "3",
		"FORGE_MODEL": "openrouter/z-ai/glm-5#variant", "FORGE_TOOL_DIR": "/tmp/forge-tools",
	}))
	if err != nil || cfg.WorkerCount != 3 || cfg.Model != "openrouter/z-ai/glm-5#variant" || cfg.ToolDir != "/tmp/forge-tools" {
		t.Fatalf("overrides: %#v %v", cfg, err)
	}
}

func TestInvalidConfigDoesNotLeakValues(t *testing.T) {
	for _, tc := range []struct{ field, value string }{
		{"FORGE_LISTEN_ADDR", "0.0.0.0:8090"}, {"FORGE_LISTEN_ADDR", "localhost:65536"},
		{"FORGE_WORKER_COUNT", "secret-command"}, {"FORGE_WORKER_COUNT", "0"},
		{"FORGE_DATA_DIR", "/"}, {"FORGE_TOOL_DIR", ""}, {"FORGE_MODEL", "invalid model"},
		{"FORGE_MODEL", "provider/"}, {"FORGE_MODEL", "provider//model"}, {"FORGE_DATA_DIR", ".."}, {"FORGE_OPENCODE_PATH", "invalid\npath"},
	} {
		t.Run(tc.field+"/"+tc.value, func(t *testing.T) {
			_, err := Load(lookup(map[string]string{tc.field: tc.value}))
			if err == nil || !strings.Contains(err.Error(), tc.field) {
				t.Fatalf("expected field-specific error, got %v", err)
			}
			if len(tc.value) > 3 && strings.Contains(err.Error(), tc.value) {
				t.Fatal("raw config value appeared in error")
			}
		})
	}
}
