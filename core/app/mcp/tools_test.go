package mcp

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/zeroy1024/Burrow/core/domain/errcode"
	"github.com/zeroy1024/Burrow/core/internal/infra/store"
)

func TestDecodeInputAllowsLongTextFileOffsets(t *testing.T) {
	input, err := decodeInput("files_read", json.RawMessage(`{"connection_id":"test","path":"/notes.txt","offset":4294967296}`))
	if err != nil || input.Offset != 4294967296 {
		t.Fatalf("file read offset = %d, error = %v", input.Offset, err)
	}
	_, err = decodeInput("files_list", json.RawMessage(`{"connection_id":"test","path":"/","offset":4294967296}`))
	if err == nil {
		t.Fatal("directory listing accepted an offset outside its pagination limit")
	}
}

func TestTextWindow(t *testing.T) {
	tests := []struct {
		name, input, want string
		limit             int
		truncated, bad    bool
	}{
		{name: "whole character", input: "你好", limit: 3, want: "你", truncated: true},
		{name: "use the whole preceding character", input: "a😀", limit: 4, want: "a", truncated: true},
		{name: "first character exceeds limit", input: "😀", limit: 1, bad: true},
		{name: "not a character boundary", input: "\xbd\xa0x", limit: 2, bad: true},
		{name: "incomplete character at EOF", input: "a\xe4\xbd", limit: 2, bad: true},
		{name: "one byte fits", input: "ab", limit: 1, want: "a", truncated: true},
		{name: "empty at EOF", limit: 1},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got, truncated, err := textWindow([]byte(test.input), test.limit)
			if (err != nil) != test.bad || string(got) != test.want || truncated != test.truncated {
				t.Fatalf("textWindow = %q, %v, %v", got, truncated, err)
			}
		})
	}
}

func TestFailureDynamicFormattingAndUnwrap(t *testing.T) {
	t.Cleanup(func() { errcode.SetFormatter(nil) })

	// Headless mode (no formatter) produces deterministic fallback without printf errors.
	errcode.SetFormatter(nil)
	err := ValidatePolicy(store.MCPPolicy{Name: ""})
	var failure *Failure
	if !errors.As(err, &failure) || failure.Code != "invalid_argument" {
		t.Fatalf("ValidatePolicy empty name = %v, want invalid_argument Failure", err)
	}
	if !errcode.IsCode(err, errcode.Code("messageEnterAValidPolicyNameUpToBytes")) {
		t.Fatalf("ValidatePolicy error missing errcode.Code: %v", err)
	}
	if got := err.Error(); got != "messageEnterAValidPolicyNameUpToBytes" {
		t.Fatalf("headless Failure.Error() = %q, want code key", got)
	}

	// Switching formatter dynamically re-renders the same Failure instance.
	errcode.SetFormatter(func(code errcode.Code, _ map[string]any) string {
		if code == errcode.Code("messageEnterAValidPolicyNameUpToBytes") {
			return "translated-policy-name-error"
		}
		return ""
	})
	if got := err.Error(); got != "translated-policy-name-error" {
		t.Fatalf("formatted Failure.Error() = %q, want translated string", got)
	}

	// Interception composite reasons avoid %!(EXTRA ...) in headless mode.
	errcode.SetFormatter(nil)
	s, _, _ := newTestService(t, &testMCPBackend{
		connections: []Connection{{ConnectionInfo: ConnectionInfo{ID: "c1", Name: "ssh", Protocol: "ssh", Host: "10.0.0.1", Port: 22, User: "u", Identity: "id1"}}},
	})
	if err := s.SavePolicy(t.Context(), store.MCPPolicy{
		Name: "block-rm", Category: "ssh", Enabled: true, AllConnections: true, AllKeys: true,
		CommandRules: []store.MCPCommandRule{{Mode: "command", Pattern: "rm -rf"}},
	}); err != nil {
		t.Fatal(err)
	}
	denyErr := s.CheckCommand(t.Context(), "k1", "c1", "sudo rm -rf /tmp/a; sudo rm -rf /tmp/b")
	if ErrorCode(denyErr) != "intercepted" {
		t.Fatalf("CheckCommand = %v, want intercepted", denyErr)
	}
	if msg := denyErr.Error(); strings.Contains(msg, "%!(") || !strings.Contains(msg, "block-rm") {
		t.Fatalf("headless interception message malformed: %q", msg)
	}

	// Literal Failure without Text keeps backward-compatible Message.
	literal := &Failure{Code: "permission_denied", Message: "manual message"}
	if got := literal.Error(); got != "manual message" {
		t.Fatalf("literal Failure.Error() = %q, want manual message", got)
	}
}
