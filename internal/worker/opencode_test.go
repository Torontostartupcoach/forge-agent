package worker

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestEventParserClassificationAndUsage(t *testing.T) {
	for _, tc := range []struct{ message, want string }{
		{"HTTP 401 unauthorized", "authentication_failed"}, {"model not found", "model_unavailable"}, {"429 rate limit", "rate_limit"}, {"permission denied", "policy_blocked"}, {"request timeout", "idle_timeout"},
	} {
		p := &eventParser{emit: func(string) {}, activity: func() {}}
		line, _ := json.Marshal(map[string]any{"type": "error", "error": map[string]string{"type": "unknown", "message": tc.message}})
		if _, err := p.Write(append(line, '\n')); err != nil || p.failure != tc.want {
			t.Fatalf("class %s %v", p.failure, err)
		}
	}
	p := &eventParser{emit: func(string) {}, activity: func() {}, maxSteps: 1, stop: func() {}}
	if _, err := p.Write([]byte("{invalid\n")); err == nil || p.failure != "malformed_event" {
		t.Fatal("malformed event accepted")
	}
	p = &eventParser{emit: func(string) {}, activity: func() {}, maxSteps: 1, stop: func() {}}
	for _, line := range []string{`{"type":"step_start"}`, `{"type":"step_finish","part":{"reason":"stop","cost":0,"tokens":{"input":10,"output":5,"reasoning":2,"cache":{"read":3,"write":0}}}}`} {
		if _, err := p.Write([]byte(line + "\n")); err != nil {
			t.Fatal(err)
		}
	}
	if p.finished != 1 || len(p.steps) != 1 || !p.steps[0].known || p.steps[0].input != 13 || p.steps[0].output != 7 {
		t.Fatalf("usage parse: %+v", p.steps)
	}
	p = &eventParser{emit: func(string) {}, activity: func() {}, maxSteps: 1, stop: func() {}}
	if _, err := p.Write([]byte(`{"type":"step_finish","part":{"reason":"stop","cost":0}}` + "\n")); err != nil || p.failure != "usage_unknown" {
		t.Fatal("missing usage accepted")
	}
}
func TestGatewayCapsOutputAuthenticatesAndSettles(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer fixture-upstream" {
			t.Error("missing scoped upstream credential")
		}
		var request map[string]any
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Error(err)
		}
		if request["model"] != "fixture-model" || request["max_tokens"] != float64(100) {
			t.Errorf("upstream request not bounded")
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprintln(w, `data: {"usage":{"prompt_tokens":20,"completion_tokens":10,"total_tokens":30}}`)
		fmt.Fprintln(w, "data: [DONE]")
	}))
	defer upstream.Close()
	var reserved, settled int
	g := &gateway{route: Route{UpstreamModel: "fixture-model", Endpoint: upstream.URL, Key: "fixture-upstream", ContextTokens: 1000, OutputTokens: 100, PriceSource: "fixture"}, token: "fixture-local", client: upstream.Client(), activity: func() {}, meter: &RequestMeter{
		Reserve: func(_ context.Context, tokens, spend int64, _ string) (int64, error) {
			reserved++
			if tokens != 1100 || spend != 0 {
				t.Error("invalid reservation")
			}
			if reserved > 1 {
				return 0, errors.New("budget")
			}
			return 1, nil
		},
		Settle: func(_ context.Context, _ int64, state string, input, output, spend int64) error {
			settled++
			if state != "complete" || input != 20 || output != 10 || spend != 0 {
				t.Error("bad settlement")
			}
			return nil
		},
	}}
	send := func(token, model string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("POST", "/v1/chat/completions", strings.NewReader(fmt.Sprintf(`{"model":%q,"max_tokens":999999,"stream":true}`, model)))
		r.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		g.ServeHTTP(w, r)
		return w
	}
	if w := send("wrong", "fixture-model"); w.Code != 401 {
		t.Fatal("unauthenticated call accepted")
	}
	if w := send("fixture-local", "other-model"); w.Code != 403 {
		t.Fatal("other model accepted")
	}
	if w := send("fixture-local", "fixture-model"); w.Code != 200 || !strings.Contains(w.Body.String(), "[DONE]") {
		t.Fatalf("stream response %d", w.Code)
	}
	if reserved != 1 || settled != 1 {
		t.Fatal("wrong accounting count")
	}
	if w := send("fixture-local", "fixture-model"); w.Code != 429 {
		t.Fatal("budget cap bypassed")
	}
}
func TestGatewayMissingUsageAndUpstreamRejection(t *testing.T) {
	for _, tc := range []struct {
		status int
		want   string
	}{{200, "usage_unknown"}, {401, "authentication_failed"}, {404, "model_unavailable"}, {429, "rate_limit"}} {
		upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(tc.status)
			_, _ = io.WriteString(w, `{"choices":[]}`)
		}))
		g := &gateway{route: Route{UpstreamModel: "fixture", Endpoint: upstream.URL, ContextTokens: 100, OutputTokens: 10, PriceSource: "fixture"}, token: "local", client: upstream.Client(), activity: func() {}, meter: &RequestMeter{
			Reserve: func(context.Context, int64, int64, string) (int64, error) { return 1, nil },
			Settle: func(_ context.Context, _ int64, state string, _, _, _ int64) error {
				if tc.status == 200 && state != "unknown" {
					t.Error("missing usage treated as known")
				}
				return nil
			},
		}}
		req := httptest.NewRequest("POST", "/v1/chat/completions", strings.NewReader(`{"model":"fixture"}`))
		req.Header.Set("Authorization", "Bearer local")
		g.ServeHTTP(httptest.NewRecorder(), req)
		upstream.Close()
		if class, _ := g.outcome(); class != tc.want {
			t.Errorf("status %d class %s want %s", tc.status, class, tc.want)
		}
	}
}
func TestOpenCodeIdleCancellation(t *testing.T) {
	root := t.TempDir()
	repo := filepath.Join(root, "repo")
	if err := os.Mkdir(repo, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(root, "home"), 0700); err != nil {
		t.Fatal(err)
	}
	cli := filepath.Join(root, "mock-cli")
	if err := os.WriteFile(cli, []byte("#!/bin/sh\nsleep 30 & wait\n"), 0700); err != nil {
		t.Fatal(err)
	}
	adapter := &OpenCode{executable: cli, route: Route{Model: "fixture/model", UpstreamModel: "fixture", ContextTokens: 100, OutputTokens: 10}, client: &http.Client{}, idle: 100 * time.Millisecond}
	start := time.Now()
	result := adapter.Execute(context.Background(), repo, TaskAttempt{Model: "fixture/model", Meter: &RequestMeter{}}, func(string) {})
	if result.Class != "idle_timeout" || time.Since(start) > 3*time.Second {
		t.Fatalf("idle cancellation: %+v", result)
	}
}
