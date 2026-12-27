package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/Torontostartupcoach/forge-agent/internal/logging"
)

func TestCLIHelpVersionAndErrors(t *testing.T) {
	lookup := func(key string) (string, bool) {
		if key == "FORGE_WORKER_COUNT" {
			return "invalid-sensitive-input", true
		}
		return "", false
	}
	for _, tc := range []struct {
		args      []string
		status    int
		contains  string
		errorCode string
	}{
		{nil, 0, "Usage:", ""},
		{[]string{"version"}, 0, Version, ""},
		{[]string{"unknown-sensitive-argument"}, 2, "", "usage"},
		{[]string{"doctor"}, 2, "", "invalid_config"},
	} {
		var stdout, stderr bytes.Buffer
		status := Run(context.Background(), tc.args, &stdout, &stderr, lookup, nil)
		if status != tc.status || !strings.Contains(stdout.String(), tc.contains) {
			t.Fatalf("unexpected result for %v: %d", tc.args, status)
		}
		if tc.errorCode != "" {
			var event logging.Event
			if err := json.Unmarshal(stderr.Bytes(), &event); err != nil || event.Code != tc.errorCode {
				t.Fatalf("expected structured error %s", tc.errorCode)
			}
			if strings.Contains(stderr.String(), "sensitive") {
				t.Fatal("raw input exposed")
			}
		}
	}
}
