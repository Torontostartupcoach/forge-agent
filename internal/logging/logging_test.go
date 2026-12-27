package logging

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
)

func TestRedaction(t *testing.T) {
	redactor := NewRedactor("demo-sensitive-value", "overlap", "overlap-long")
	var out bytes.Buffer
	event := Event{Level: "error", Code: "probe_failed",
		Message: "Bearer sample-authorization; https://alice:demo-password@example.invalid/?token=sample-query; demo-sensitive-value overlap-long",
		Fields:  map[string]string{"access_token": "sample-field", "note": "demo-sensitive-value", "safe": "diagnostic"},
	}
	if err := New(&out, redactor).Write(event); err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{"sample-authorization", "demo-password", "sample-query", "demo-sensitive-value", "overlap-long", "sample-field", "alice"} {
		if strings.Contains(out.String(), secret) {
			t.Fatalf("unredacted data in event")
		}
	}
	var result Event
	if err := json.Unmarshal(out.Bytes(), &result); err != nil || result.Fields["safe"] != "diagnostic" || result.Code != event.Code {
		t.Fatalf("invalid structured diagnostic: %v", err)
	}
}

func TestQuotedSecrets(t *testing.T) {
	result := NewRedactor().Text(`{"token":"fixture sensitive value","password":"another fixture value"}`)
	if strings.Contains(result, "fixture sensitive") || strings.Contains(result, "another fixture") {
		t.Fatal("quoted secret leaked")
	}
}
