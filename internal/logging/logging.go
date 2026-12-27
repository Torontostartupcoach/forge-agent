// Package logging provides JSON diagnostic events with credential redaction.
package logging

import (
	"encoding/json"
	"io"
	"regexp"
	"sort"
	"strings"
)

const masked = "[REDACTED]"

var sensitivePatterns = []*regexp.Regexp{
	regexp.MustCompile(`(?i)((?:["\x27]?(?:api[_-]?key|token|password|secret|authorization)["\x27]?)\s*[:=]\s*")(?:\\.|[^"\\])*"`),
	regexp.MustCompile(`(?i)((?:["']?(?:api[_-]?key|token|password|secret|authorization)["']?)\s*[:=]\s*')[^']*'`),
	regexp.MustCompile(`(?i)(bearer\s+)[^\s,;]+`),
	regexp.MustCompile(`(?i)([?&](?:api[_-]?key|token|secret|password|access_token)=)[^&\s#]+`),
	regexp.MustCompile(`(?i)(https?://)[^/@\s:]+:[^/@\s]+@`),
	regexp.MustCompile(`(?i)((?:api[_-]?key|token|password|secret|authorization)\s*[:=]\s*)[^\s,;]+`),
}

type Redactor struct {
	secrets []string
}

func NewRedactor(secrets ...string) Redactor {
	known := make([]string, 0, len(secrets))
	for _, secret := range secrets {
		if secret != "" {
			known = append(known, secret)
		}
	}
	sort.Slice(known, func(i, j int) bool { return len(known[i]) > len(known[j]) })
	return Redactor{secrets: known}
}

func (r Redactor) Text(text string) string {
	for _, secret := range r.secrets {
		text = strings.ReplaceAll(text, secret, masked)
	}
	for _, pattern := range sensitivePatterns {
		text = pattern.ReplaceAllString(text, "${1}"+masked)
	}
	return text
}

func (r Redactor) Fields(fields map[string]string) map[string]string {
	if len(fields) == 0 {
		return nil
	}
	safe := make(map[string]string, len(fields))
	for key, value := range fields {
		normalized := strings.ToLower(strings.NewReplacer("-", "", "_", "").Replace(key))
		if strings.Contains(normalized, "token") || strings.Contains(normalized, "password") ||
			strings.Contains(normalized, "secret") || strings.Contains(normalized, "apikey") ||
			strings.Contains(normalized, "authorization") || strings.Contains(normalized, "credential") {
			value = masked
		} else {
			value = r.Text(value)
		}
		safe[r.Text(key)] = value
	}
	return safe
}

type Event struct {
	Level   string            `json:"level"`
	Code    string            `json:"code"`
	Message string            `json:"message"`
	Fields  map[string]string `json:"fields,omitempty"`
}

type Logger struct {
	output   io.Writer
	redactor Redactor
}

func New(output io.Writer, redactor Redactor) Logger {
	return Logger{output: output, redactor: redactor}
}

func (l Logger) Write(event Event) error {
	event.Level = l.redactor.Text(event.Level)
	event.Code = l.redactor.Text(event.Code)
	event.Message = l.redactor.Text(event.Message)
	event.Fields = l.redactor.Fields(event.Fields)
	return json.NewEncoder(l.output).Encode(event)
}
