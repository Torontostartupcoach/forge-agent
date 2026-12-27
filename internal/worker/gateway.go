package worker

import (
	"bufio"
	"bytes"
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/Torontostartupcoach/forge-agent/internal/queue"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"
)

type RequestMeter struct {
	Reserve func(context.Context, int64, int64, string) (int64, error)
	Settle  func(context.Context, int64, string, int64, int64, int64) error
}

type Route struct {
	Model             string
	UpstreamModel     string
	Endpoint          string
	Key               string
	ContextTokens     int64
	OutputTokens      int64
	InputPriceMicros  int64
	OutputPriceMicros int64
	PriceSource       string
	NativeFree        bool
	NativeSteps       int
}

func (r Route) cost(input, output int64) int64 {
	// Round up each component; rates are integer microdollars per million tokens.
	return (input*r.InputPriceMicros+999999)/1000000 + (output*r.OutputPriceMicros+999999)/1000000
}

type gateway struct {
	route     Route
	token     string
	meter     *RequestMeter
	client    *http.Client
	activity  func()
	report    func(string)
	mu        sync.Mutex
	class     string
	completed int
	active    sync.WaitGroup
}

func (g *gateway) fail(class string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.class == "" || class == "usage_unknown" || (g.class == "budget_exhausted" && class != "budget_exhausted") {
		g.class = class
	}
}
func (g *gateway) outcome() (string, int) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.class, g.completed
}

func gatewayError(w http.ResponseWriter, status int) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = io.WriteString(w, `{"error":{"message":"Forge metered request rejected","type":"forge_gateway_error"}}`)
}

func (g *gateway) ServeHTTP(w http.ResponseWriter, req *http.Request) {
	if subtle.ConstantTimeCompare([]byte(req.Header.Get("Authorization")), []byte("Bearer "+g.token)) != 1 {
		gatewayError(w, 401)
		return
	}
	if req.Method != "POST" || req.URL.Path != "/v1/chat/completions" {
		gatewayError(w, 404)
		return
	}
	g.active.Add(1)
	defer g.active.Done()
	g.activity()
	raw, err := io.ReadAll(io.LimitReader(req.Body, 4<<20+1))
	if err != nil || len(raw) > 4<<20 {
		g.fail("policy_blocked")
		gatewayError(w, 400)
		return
	}
	var body map[string]json.RawMessage
	if err := json.Unmarshal(raw, &body); err != nil {
		g.fail("malformed_event")
		gatewayError(w, 400)
		return
	}
	var model string
	if err := json.Unmarshal(body["model"], &model); err != nil || model != g.route.UpstreamModel {
		g.fail("policy_blocked")
		gatewayError(w, 403)
		return
	}
	// Force a single completion and an upstream output cap, even if OpenCode
	// requests a larger value. Bound the input by the verified model context.
	body["max_tokens"] = json.RawMessage(fmt.Sprint(g.route.OutputTokens))
	delete(body, "max_completion_tokens")
	body["n"] = json.RawMessage("1")
	var streaming bool
	_ = json.Unmarshal(body["stream"], &streaming)
	if streaming {
		body["stream_options"] = json.RawMessage(`{"include_usage":true}`)
	}
	prepared, err := json.Marshal(body)
	if err != nil {
		g.fail("malformed_event")
		gatewayError(w, 400)
		return
	}
	reserved := g.route.ContextTokens + g.route.OutputTokens
	id, err := g.meter.Reserve(req.Context(), reserved, g.route.cost(g.route.ContextTokens, g.route.OutputTokens), g.route.PriceSource)
	if err != nil {
		if errors.Is(err, queue.ErrUsageUnknown) {
			g.fail("usage_unknown")
		} else {
			g.fail("budget_exhausted")
		}
		gatewayError(w, 429)
		return
	}
	state := "unknown"
	var input, output, spend int64
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := g.meter.Settle(ctx, id, state, input, output, spend); err != nil {
			g.fail("usage_unknown")
			return
		}
		if state == "unknown" {
			g.fail("usage_unknown")
		}
		if state == "complete" {
			if input+output > reserved || spend > g.route.cost(g.route.ContextTokens, g.route.OutputTokens) {
				g.fail("budget_exhausted")
				return
			}
			g.mu.Lock()
			g.completed++
			g.mu.Unlock()
		}
	}()
	upstream, err := http.NewRequestWithContext(req.Context(), "POST", g.route.Endpoint, bytes.NewReader(prepared))
	if err != nil {
		g.fail("configuration_failed")
		gatewayError(w, 502)
		return
	}
	upstream.Header.Set("Content-Type", "application/json")
	upstream.Header.Set("Authorization", "Bearer "+g.route.Key)
	upstream.Header.Set("Accept", "text/event-stream, application/json")
	response, err := g.client.Do(upstream)
	if err != nil {
		g.fail("transient")
		gatewayError(w, 502)
		return
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		if g.report != nil {
			g.report(fmt.Sprintf("opencode_upstream_http_%d", response.StatusCode))
			data, _ := io.ReadAll(io.LimitReader(response.Body, 8192))
			message := strings.ToLower(string(data))
			for _, hint := range []string{"stream_options", "max_tokens", "max_completion_tokens", "unsupported", "invalid model", "model not found", "rate limit", "free", "authentication", "billing", "tools", "reasoning", "messages", "n is"} {
				if strings.Contains(message, hint) {
					g.report("opencode_upstream_hint_" + strings.ReplaceAll(hint, " ", "_"))
				}
			}
		}
		switch response.StatusCode {
		case 401, 403:
			state = "rejected"
			g.fail("authentication_failed")
		case 404:
			state = "rejected"
			g.fail("model_unavailable")
		case 429:
			state = "rejected"
			g.fail("rate_limit")
		case 400, 422:
			state = "rejected"
			g.fail("configuration_failed")
		default:
			g.fail("transient")
		}
		gatewayError(w, response.StatusCode)
		return
	}
	var gotUsage bool
	if strings.Contains(response.Header.Get("Content-Type"), "text/event-stream") {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(200)
		scanner := bufio.NewScanner(io.LimitReader(response.Body, 16<<20))
		scanner.Buffer(make([]byte, 4096), 1<<20)
		done := false
		for scanner.Scan() {
			line := scanner.Text()
			g.activity()
			if strings.HasPrefix(line, "data:") {
				value := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
				if value == "[DONE]" {
					done = true
				} else if in, out, ok := extractUsage([]byte(value)); ok {
					input, output, gotUsage = in, out, true
				}
			}
			if _, err := io.WriteString(w, line+"\n"); err != nil {
				return
			}
			if flush, ok := w.(http.Flusher); ok {
				flush.Flush()
			}
		}
		if scanner.Err() != nil || !done {
			return
		}
	} else {
		data, err := io.ReadAll(io.LimitReader(response.Body, 16<<20+1))
		if err != nil || len(data) > 16<<20 {
			return
		}
		input, output, gotUsage = extractUsage(data)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(200)
		_, _ = w.Write(data)
	}
	if gotUsage {
		state = "complete"
		spend = g.route.cost(input, output)
	}
}

func extractUsage(data []byte) (int64, int64, bool) {
	var response struct {
		Usage *struct {
			Prompt     *int64 `json:"prompt_tokens"`
			Completion *int64 `json:"completion_tokens"`
			Total      *int64 `json:"total_tokens"`
		} `json:"usage"`
	}
	if json.Unmarshal(data, &response) != nil || response.Usage == nil {
		return 0, 0, false
	}
	u := response.Usage
	if u.Prompt == nil || u.Completion == nil || *u.Prompt < 0 || *u.Completion < 0 || *u.Prompt > 10000000 || *u.Completion > 10000000 || (u.Total != nil && *u.Total != *u.Prompt+*u.Completion) || *u.Prompt+*u.Completion == 0 {
		return 0, 0, false
	}
	return *u.Prompt, *u.Completion, true
}
