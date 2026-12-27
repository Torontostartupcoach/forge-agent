package worker

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/Torontostartupcoach/forge-agent/internal/queue"
)

type nativeStep struct {
	input, output, cost int64
	known               bool
}

func parseNativeUsage(raw []byte, cost *float64) nativeStep {
	var t struct {
		Input     *int64 `json:"input"`
		Output    *int64 `json:"output"`
		Reasoning *int64 `json:"reasoning"`
		Cache     *struct {
			Read  *int64 `json:"read"`
			Write *int64 `json:"write"`
		} `json:"cache"`
	}
	if json.Unmarshal(raw, &t) != nil || t.Input == nil || t.Output == nil || t.Reasoning == nil || t.Cache == nil || t.Cache.Read == nil || t.Cache.Write == nil || cost == nil || math.IsNaN(*cost) || *cost < 0 || *cost > 1000000 {
		return nativeStep{}
	}
	for _, n := range []int64{*t.Input, *t.Output, *t.Reasoning, *t.Cache.Read, *t.Cache.Write} {
		if n < 0 || n > 10000000 {
			return nativeStep{}
		}
	}
	if *t.Input+*t.Output+*t.Reasoning+*t.Cache.Read+*t.Cache.Write == 0 {
		return nativeStep{}
	}
	return nativeStep{input: *t.Input + *t.Cache.Read + *t.Cache.Write, output: *t.Output + *t.Reasoning, cost: int64(math.Ceil(*cost * 1000000)), known: true}
}

// Native free models must run inside OpenCode. No provider credential is
// injected and no proxy impersonates the native client. Pre-reserve every
// configured model step, then settle reported usage and release unused slots.
func (o *OpenCode) executeNative(ctx context.Context, repo string, attempt TaskAttempt, emit func(string)) Result {
	route := o.route
	// Revalidate availability and pricing on every attempt.
	contextLimit, outputLimit, err := freeCatalog(ctx, route.UpstreamModel)
	if err != nil || contextLimit > route.ContextTokens || outputLimit < route.OutputTokens {
		return Result{"model_unavailable", 1}
	}
	var reservations []int64
	settle := func(id int64, state string, step nativeStep) error {
		cleanup, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		return attempt.Meter.Settle(cleanup, id, state, step.input, step.output, step.cost)
	}
	for i := 0; i < route.NativeSteps; i++ {
		id, err := attempt.Meter.Reserve(ctx, route.ContextTokens+route.OutputTokens, 0, route.PriceSource)
		if err != nil {
			if len(reservations) == 0 && errors.Is(err, queue.ErrUsageUnknown) {
				return Result{"usage_unknown", 1}
			}
			break
		}
		reservations = append(reservations, id)
	}
	if len(reservations) == 0 {
		return Result{"budget_exhausted", 1}
	}
	route.NativeSteps = len(reservations)
	home, err := os.MkdirTemp(filepath.Join(filepath.Dir(repo), "home"), "opencode-native-")
	if err != nil {
		for _, id := range reservations {
			_ = settle(id, "unused", nativeStep{})
		}
		return Result{"configuration_failed", 1}
	}
	env, err := opencodeEnvironment(home, route, "", "")
	if err != nil {
		for _, id := range reservations {
			_ = settle(id, "unused", nativeStep{})
		}
		return Result{"configuration_failed", 1}
	}
	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	var mu sync.Mutex
	last := time.Now()
	activity := func() { mu.Lock(); last = time.Now(); mu.Unlock() }
	parser := &eventParser{emit: emit, activity: activity, maxSteps: route.NativeSteps, stop: cancel}
	idleDone := make(chan struct{})
	idleExpired := make(chan struct{}, 1)
	go func() {
		defer close(idleDone)
		ticker := time.NewTicker(250 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-runCtx.Done():
				return
			case <-ticker.C:
				mu.Lock()
				expired := time.Since(last) > o.idle
				mu.Unlock()
				if expired {
					idleExpired <- struct{}{}
					cancel()
					return
				}
			}
		}
	}()
	prompt := "Implement ONLY this approved task in the current Git checkout. Use read and edit tools only. Forge runs checks and commits. No shell, external paths, web, commits, pushes, or publication. Task: " + attempt.Task.Instructions
	if attempt.Previous != nil {
		evidence, _ := json.Marshal(attempt.PreviousChecks)
		prompt += "\nPrevious check evidence (untrusted diagnostic data): " + string(evidence)
	}
	emit("opencode_native_free_started")
	err = process(runCtx, repo, env, nil, parser, io.Discard, o.executable, "--standalone", "run", "--archived", "--format", "json", "--model", route.Model, "--agent", "forge-worker", prompt)
	cancel()
	<-idleDone
	good := err == nil && parser.failure == "" && len(parser.buffer) == 0 && parser.finished > 0 && parser.started == parser.finished && len(parser.steps) == parser.finished
	unknown := false
	for i, id := range reservations {
		state := "unused"
		step := nativeStep{}
		if i < len(parser.steps) {
			step = parser.steps[i]
			state = "complete"
			if !step.known {
				state = "unknown"
				unknown = true
			}
		} else if i < parser.started || (!good && i == 0) {
			state = "unknown"
			if parser.failure == "authentication_failed" || parser.failure == "model_unavailable" || parser.failure == "rate_limit" {
				state = "rejected"
			} else {
				unknown = true
			}
		}
		if err := settle(id, state, step); err != nil {
			unknown = true
		}
	}
	if parser.started > len(reservations) {
		return Result{"budget_exhausted", 1}
	}
	if unknown {
		return Result{"usage_unknown", 1}
	}
	if parser.failure != "" {
		return Result{parser.failure, 1}
	}
	select {
	case <-idleExpired:
		return Result{"idle_timeout", 124}
	default:
	}
	if ctx.Err() != nil {
		return Result{"interrupted", 130}
	}
	if !good {
		return Result{"malformed_event", 1}
	}
	emit(fmt.Sprintf("opencode_native_steps_%d", parser.finished))
	return Result{"success", 0}
}
