// Package queue owns the durable repository registry and approved job intake.
package queue

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"unicode"
)

var (
	ErrInvalid  = errors.New("invalid input")
	ErrNotFound = errors.New("not found")
	ErrConflict = errors.New("conflict")
)

func invalid(message string) error { return fmt.Errorf("%w: %s", ErrInvalid, message) }

type RegisterRequest struct {
	Source string   `json:"source"`
	Ref    string   `json:"ref"`
	Models []string `json:"models"`
}

type Repository struct {
	ID       string `json:"id"`
	Identity string `json:"identity"`
	RegisterRequest
	Enabled   bool   `json:"enabled"`
	CreatedAt string `json:"created_at"`
}

type Task struct {
	ID           string     `json:"id"`
	Instructions string     `json:"instructions"`
	Verify       [][]string `json:"verify"`
	FakeOutcome  string     `json:"fake_outcome,omitempty"`
	FakeDelayMS  int        `json:"fake_delay_ms,omitempty"`
}

type Budget struct {
	MaxAttempts    int   `json:"max_attempts"`
	MaxRequests    int   `json:"max_requests"`
	MaxTokens      int64 `json:"max_tokens"`
	MaxSpendMicros int64 `json:"max_spend_micros"`
	MaxSeconds     int64 `json:"max_seconds"`
}

type Plan struct {
	RepositoryID string `json:"repository_id"`
	BaseSHA      string `json:"base_sha"`
	Approved     bool   `json:"approved"`
	Model        string `json:"model"`
	Budget       Budget `json:"budget"`
	Tasks        []Task `json:"tasks"`
	Simulation   bool   `json:"simulation,omitempty"`
}

type SubmitRequest struct {
	IdempotencyKey string `json:"idempotency_key"`
	Priority       int    `json:"priority"`
	Plan           Plan   `json:"plan"`
}

type Job struct {
	ID           string `json:"id"`
	RepositoryID string `json:"repository_id"`
	PlanHash     string `json:"plan_hash"`
	BaseSHA      string `json:"base_sha"`
	State        string `json:"state"`
	Reason       string `json:"reason"`
	Priority     int    `json:"priority"`
	CreatedAt    string `json:"created_at"`
	UpdatedAt    string `json:"updated_at"`
	ScheduledAt  string `json:"scheduled_at"`
	CurrentTask  int    `json:"current_task"`
	Checkpoint   string `json:"checkpoint"`
	AttemptCount int    `json:"attempt_count"`
	ErrorClass   string `json:"error_class,omitempty"`
	StartedAt    string `json:"started_at,omitempty"`
	Plan         Plan   `json:"approved_plan"`
}

var identifier = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,127}$`)
var commitSHA = regexp.MustCompile(`^(?:[a-f0-9]{40}|[a-f0-9]{64})$`)

func validModel(model string) bool {
	provider, name, found := strings.Cut(model, "/")
	return found && provider != "" && name != "" && !strings.HasPrefix(name, "/") &&
		!strings.HasSuffix(name, "/") && !strings.Contains(name, "//") &&
		len(model) <= 256 && strings.IndexFunc(model, func(r rune) bool { return unicode.IsControl(r) || unicode.IsSpace(r) }) < 0
}

func validateSubmission(request SubmitRequest, repository Repository) error {
	plan := request.Plan
	if !identifier.MatchString(request.IdempotencyKey) || !plan.Approved || !commitSHA.MatchString(plan.BaseSHA) {
		return invalid("require idempotency_key, explicit approval and full lowercase base SHA")
	}
	if request.Priority < -100 || request.Priority > 100 {
		return invalid("priority must be between -100 and 100")
	}
	if !repository.Enabled || !validModel(plan.Model) {
		return invalid("repository or model is not approved")
	}
	allowed := false
	for _, model := range repository.Models {
		if model == plan.Model {
			allowed = true
			break
		}
	}
	if !allowed {
		return invalid("model is not in repository allowlist")
	}
	b := plan.Budget
	if b.MaxAttempts < 1 || b.MaxAttempts > 100 || b.MaxRequests < 1 || b.MaxRequests > 10000 ||
		b.MaxTokens < 1 || b.MaxSpendMicros < 0 || b.MaxSeconds < 1 || b.MaxSeconds > 604800 {
		return invalid("require bounded attempts, requests, tokens, nonnegative spend cap and duration")
	}
	if len(plan.Tasks) == 0 || len(plan.Tasks) > 1000 {
		return invalid("require 1–1000 tasks")
	}
	seen := map[string]bool{}
	for _, task := range plan.Tasks {
		if !identifier.MatchString(task.ID) || seen[task.ID] || strings.TrimSpace(task.Instructions) == "" ||
			len(task.Instructions) > 65536 || len(task.Verify) == 0 || len(task.Verify) > 100 {
			return invalid("require unique task IDs, instructions and explicit verification commands")
		}
		seen[task.ID] = true
		if (!plan.Simulation && (task.FakeOutcome != "" || task.FakeDelayMS != 0)) || task.FakeDelayMS < 0 || task.FakeDelayMS > 60000 {
			return invalid("fake fixtures require simulation approval and a bounded delay")
		}
		switch task.FakeOutcome {
		case "", "success", "retry_once", "retry_always", "blocked":
		default:
			return invalid("unknown fake fixture outcome")
		}
		for _, command := range task.Verify {
			if len(command) == 0 || len(command) > 100 || strings.TrimSpace(command[0]) == "" ||
				strings.HasPrefix(command[0], "-") {
				return invalid("verification commands must be argument arrays")
			}
			for _, arg := range command {
				if len(arg) > 4096 || strings.IndexFunc(arg, unicode.IsControl) >= 0 {
					return invalid("invalid verification command argument")
				}
			}
		}
	}
	return nil
}

func hash(data []byte) string {
	digest := sha256.Sum256(data)
	return hex.EncodeToString(digest[:])
}

func planJSON(plan Plan) ([]byte, string, error) {
	body, err := json.Marshal(plan)
	if err != nil {
		return nil, "", err
	}
	return body, hash(body), nil
}
