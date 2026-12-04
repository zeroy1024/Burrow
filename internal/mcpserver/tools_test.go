package mcpserver

import (
	"encoding/json"
	"testing"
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
