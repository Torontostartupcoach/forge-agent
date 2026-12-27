package operator

import (
	"context"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Torontostartupcoach/forge-agent/internal/queue"
)

func TestAuthenticationAndStrictIntake(t *testing.T) {
	directory := t.TempDir()
	store, err := queue.Open(context.Background(), directory)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	token, err := Token(directory)
	if err != nil {
		t.Fatal(err)
	}
	again, err := Token(directory)
	if err != nil || again != token {
		t.Fatal("token did not persist")
	}
	info, err := os.Stat(filepath.Join(directory, "operator.token"))
	if err != nil || info.Mode().Perm() != 0600 {
		t.Fatal("token permissions")
	}
	handler := Handler(store, token)
	for _, test := range []struct {
		method, path, auth, body string
		code                     int
	}{
		{"GET", "/v1/jobs", "", "", 401},
		{"GET", "/v1/health", "wrong", "", 401},
		{"POST", "/v1/repositories", "", "{}", 401},
		{"POST", "/v1/queue/pause", "", "", 401},
		{"POST", "/v1/queue/pause", token, "", 200},
		{"GET", "/v1/queue", token, "", 200},
		{"POST", "/v1/queue/resume", token, "", 200},
		{"POST", "/v1/jobs/missing/cancel", token, "", 404},
		{"POST", "/v1/jobs/missing/recover", token, `{"confirmed_stopped":false}`, 400},
		{"GET", "/v1/jobs", token, "", 200},
		{"GET", "/v1/jobs/unknown", token, "", 404},
		{"GET", "/v1/jobs/unknown/logs", "", "", 401},
		{"GET", "/v1/jobs/unknown/proof", token, "", 404},
		{"GET", "/v1/jobs/unknown/artifacts/unknown", "", "", 401},
		{"POST", "/v1/jobs", token, `{"unexpected":true}`, 400},
		{"POST", "/v1/jobs", token, `{} {}`, 400},
		{"POST", "/v1/repositories", token, `{"source":"../escape"}`, 400},
		{"POST", "/v1/jobs", token, strings.Repeat(" ", maxBody+100), 400},
	} {
		request := httptest.NewRequest(test.method, test.path, strings.NewReader(test.body))
		if test.auth != "" {
			request.Header.Set("Authorization", "Bearer "+test.auth)
		}
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, request)
		if response.Code != test.code {
			t.Fatalf("%s %s: got %d want %d", test.method, test.path, response.Code, test.code)
		}
	}
}
