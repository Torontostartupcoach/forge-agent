// Package config loads and validates operator-supplied configuration.
package config

import (
	"fmt"
	"net"
	"path/filepath"
	"strconv"
	"strings"
	"unicode"
)

type Lookup func(string) (string, bool)

type Config struct {
	ListenAddr   string
	DataDir      string
	WorkerCount  int
	Model        string
	ToolDir      string
	OpenCodePath string
	DexPath      string
}

// Error identifies a configuration field without including its potentially
// sensitive value.
type Error struct {
	Field   string
	Problem string
}

func (e *Error) Error() string {
	return fmt.Sprintf("%s: %s", e.Field, e.Problem)
}

func Load(lookup Lookup) (Config, error) {
	value := func(key, fallback string) string {
		if raw, ok := lookup(key); ok {
			return raw
		}
		return fallback
	}
	config := Config{
		ListenAddr:   value("FORGE_LISTEN_ADDR", "127.0.0.1:8090"),
		DataDir:      value("FORGE_DATA_DIR", "./data"),
		Model:        value("FORGE_MODEL", ""),
		ToolDir:      value("FORGE_TOOL_DIR", "./.forge/tools"),
		OpenCodePath: value("FORGE_OPENCODE_PATH", ""),
		DexPath:      value("FORGE_DEX_PATH", ""),
	}
	host, port, err := net.SplitHostPort(config.ListenAddr)
	if err != nil {
		return Config{}, &Error{"FORGE_LISTEN_ADDR", "must be a loopback host and port"}
	}
	ip := net.ParseIP(host)
	if host != "localhost" && (ip == nil || !ip.IsLoopback()) {
		return Config{}, &Error{"FORGE_LISTEN_ADDR", "must bind to a loopback address"}
	}
	number, err := strconv.Atoi(port)
	if err != nil || number < 1 || number > 65535 {
		return Config{}, &Error{"FORGE_LISTEN_ADDR", "port must be between 1 and 65535"}
	}
	for _, field := range []struct {
		name string
		path *string
	}{{"FORGE_DATA_DIR", &config.DataDir}, {"FORGE_TOOL_DIR", &config.ToolDir}} {
		clean, err := usableDirectory(*field.path)
		if err != nil {
			return Config{}, &Error{field.name, "must name a dedicated directory"}
		}
		*field.path = clean
	}
	config.WorkerCount, err = strconv.Atoi(value("FORGE_WORKER_COUNT", "1"))
	if err != nil || config.WorkerCount < 1 || config.WorkerCount > 64 {
		return Config{}, &Error{"FORGE_WORKER_COUNT", "must be between 1 and 64"}
	}
	if config.Model != "" {
		provider, model, ok := strings.Cut(config.Model, "/")
		if !ok || provider == "" || model == "" || strings.HasPrefix(model, "/") || strings.HasSuffix(model, "/") || strings.Contains(model, "//") ||
			strings.IndexFunc(config.Model, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }) >= 0 {
			return Config{}, &Error{"FORGE_MODEL", "must name a provider and a model separated by a slash"}
		}
	}
	for _, field := range []struct{ name, path string }{
		{"FORGE_OPENCODE_PATH", config.OpenCodePath}, {"FORGE_DEX_PATH", config.DexPath},
	} {
		if strings.IndexFunc(field.path, unicode.IsControl) >= 0 {
			return Config{}, &Error{field.name, "must be a valid executable path"}
		}
	}
	return config, nil
}

func usableDirectory(path string) (string, error) {
	if strings.TrimSpace(path) == "" || strings.IndexFunc(path, unicode.IsControl) >= 0 {
		return "", fmt.Errorf("empty or invalid directory")
	}
	clean := filepath.Clean(path)
	if clean == "." || clean == ".." || clean == string(filepath.Separator) {
		return "", fmt.Errorf("directory must be dedicated")
	}
	return clean, nil
}
