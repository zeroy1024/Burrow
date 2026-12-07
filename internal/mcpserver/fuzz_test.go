package mcpserver

import (
	"encoding/json"
	"path"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/zeroy1024/Burrow/internal/infra/store"
)

func FuzzDecodeInput(f *testing.F) {
	tools := []string{
		"connections_list",
		"ssh_exec",
		"files_list",
		"files_stat",
		"files_read",
		"files_write",
		"files_upload",
		"files_download",
		"tasks_list",
		"tasks_get",
		"tasks_cancel",
		"unknown_tool",
	}
	fileTools := []string{
		"files_list",
		"files_stat",
		"files_read",
		"files_write",
		"files_upload",
		"files_download",
	}

	seeds := []struct {
		toolIdx    uint8
		raw        []byte
		remotePath string
	}{
		{0, []byte{}, "/"},
		{0, []byte(`{"protocol":"ssh","limit":10,"offset":0}`), "/var/log"},
		{1, []byte(`{"connection_id":"c1","command":"ls -la","timeout_seconds":60}`), "/etc/hosts"},
		{2, []byte(`{"connection_id":"c1","path":"/var/log","limit":50,"offset":0}`), "/dir/../secret"},
		{3, []byte(`{"connection_id":"c1","path":"/./secret"}`), "/./secret"},
		{4, []byte(`{"connection_id":"c1","path":"/notes.txt","offset":4294967296,"length":1024}`), "/.."},
		{5, []byte(`{"connection_id":"c1","path":"/tmp/a.txt","text":"hi","mode":"create"}`), "/."},
		{6, []byte(`{"connection_id":"c1","path":"/tmp/a.txt","local_path":"/tmp/b.txt","conflict":"overwrite"}`), `/C:/public\..\secrets\key.txt`},
		{7, []byte(`{"connection_id":"c1","path":"/tmp/a.txt","local_path":"/tmp/b.txt","conflict":"rename"}`), `/a\b`},
		{8, []byte(`{"state":"running"}`), "relative/path"},
		{9, []byte(`{"task_id":1}`), "/tmp/\x00evil"},
		{10, []byte(`{"task_id":null}`), "/a/b/.."},
		{11, []byte(`{"unknown":1}`), "/a/b/."},
		{2, []byte{0xff, 0xfe}, ""},
		{2, []byte(`null`), "/a/..b/.hidden"},
	}
	for _, s := range seeds {
		f.Add(s.toolIdx, s.raw, s.remotePath)
	}

	f.Fuzz(func(t *testing.T, toolIdx uint8, raw []byte, remotePath string) {
		tool := tools[int(toolIdx)%len(tools)]
		if in, err := decodeInput(tool, json.RawMessage(raw)); err == nil {
			if in.Timeout <= 0 || in.Timeout > int(maxExecTimeout/time.Second) {
				t.Fatalf("decodeInput(%q) out-of-range Timeout=%d", tool, in.Timeout)
			}
			if in.Limit <= 0 || in.Limit > 1000 {
				t.Fatalf("decodeInput(%q) out-of-range Limit=%d", tool, in.Limit)
			}
			if in.Length <= 0 || in.Length > MaxText {
				t.Fatalf("decodeInput(%q) out-of-range Length=%d", tool, in.Length)
			}
			if in.Offset < 0 || (tool != "files_read" && in.Offset > 1000000) {
				t.Fatalf("decodeInput(%q) out-of-range Offset=%d", tool, in.Offset)
			}
			if len(in.Path) > 4096 || len(in.LocalPath) > 4096 || len(in.Command) > 65536 || len(in.Text) > MaxText {
				t.Fatalf("decodeInput(%q) exceeded string limits", tool)
			}
			if strings.ContainsRune(in.Command, 0) || strings.ContainsRune(in.Path, 0) {
				t.Fatalf("decodeInput(%q) accepted NUL byte", tool)
			}
			if strings.HasPrefix(tool, "files_") {
				if !path.IsAbs(in.Path) || strings.ContainsRune(in.Path, '\\') || hasDotPathSegment(in.Path) || in.Path != path.Clean(in.Path) {
					t.Fatalf("decodeInput(%q) accepted unsafe remote path %q", tool, in.Path)
				}
			}
		}

		// Explicitly verify backslashes and dot-segments in remote paths are always rejected across all file tools.
		for _, ft := range fileTools {
			payload := map[string]any{"connection_id": "c1", "path": remotePath}
			switch ft {
			case "files_write":
				payload["text"], payload["mode"] = "ok", "create"
			case "files_upload", "files_download":
				payload["local_path"], payload["conflict"] = "/tmp/file", "error"
			}
			encoded, err := json.Marshal(payload)
			if err != nil {
				continue
			}
			in, decErr := decodeInput(ft, encoded)
			// json.Marshal replaces invalid UTF-8 bytes with U+FFFD, so compare
			// against the marshaled path string rather than raw non-UTF-8 bytes.
			if !utf8.ValidString(remotePath) {
				if decErr == nil && (!path.IsAbs(in.Path) || strings.ContainsRune(in.Path, '\\') || hasDotPathSegment(in.Path) || in.Path != path.Clean(in.Path)) {
					t.Fatalf("decodeInput(%q) returned unsafe remote path %q", ft, in.Path)
				}
				continue
			}
			badRemote := !path.IsAbs(remotePath) || strings.ContainsRune(remotePath, '\\') || hasDotPathSegment(remotePath) || strings.ContainsRune(remotePath, 0) || len(remotePath) > 4096
			if badRemote && decErr == nil {
				t.Fatalf("decodeInput(%q) accepted forbidden remote path %q as %q", ft, remotePath, in.Path)
			}
			if decErr == nil && (strings.ContainsRune(in.Path, '\\') || hasDotPathSegment(in.Path) || in.Path != path.Clean(remotePath)) {
				t.Fatalf("decodeInput(%q) returned unexpected remote path %q for %q", ft, in.Path, remotePath)
			}
		}
	})
}

func FuzzValidatePolicy(f *testing.F) {
	seeds := []store.MCPPolicy{
		{
			Name:           "deny rm",
			Category:       "ssh",
			AllConnections: true,
			AllKeys:        true,
			CommandRules: []store.MCPCommandRule{
				{Mode: "command", Pattern: "rm -rf /"},
				{Mode: "regex", Pattern: `^mkfs\..+`},
				{Mode: "exact", Pattern: "reboot"},
				{Mode: "contains", Pattern: "shutdown"},
			},
		},
		{
			Name:          "protect files",
			Category:      "files",
			ConnectionIDs: []string{"conn-1"},
			KeyIDs:        []string{"key-1"},
			FileRules: []store.MCPFileRule{
				{Side: "remote", Kind: "dir", Path: "/etc", IncludeSubdirs: true, DeniedActions: map[string]bool{"write": true, "delete": true}},
				{Side: "local", Kind: "file", Path: "/tmp/secret", DeniedActions: map[string]bool{"read": true}},
			},
		},
		{
			Name:           "bad remote backslash",
			Category:       "files",
			AllConnections: true,
			AllKeys:        true,
			FileRules: []store.MCPFileRule{
				{Side: "remote", Kind: "file", Path: `/etc\passwd`, DeniedActions: map[string]bool{"read": true}},
			},
		},
		{
			Name:           "bad command rule",
			Category:       "ssh",
			AllConnections: true,
			AllKeys:        true,
			CommandRules:   []store.MCPCommandRule{{Mode: "command", Pattern: "rm; ls"}},
		},
		{
			Name:           "bad regex",
			Category:       "ssh",
			AllConnections: true,
			AllKeys:        true,
			CommandRules:   []store.MCPCommandRule{{Mode: "regex", Pattern: "[unclosed"}},
		},
	}
	for _, s := range seeds {
		if data, err := json.Marshal(s); err == nil {
			f.Add(data, "command", "rm -rf /", false, "remote", "file", "/etc/hosts", "write")
		}
	}
	f.Add([]byte(`{}`), "regex", `^rm\b`, false, "remote", "dir", `/etc\passwd`, "read")
	f.Add([]byte(`{}`), "exact", "reboot", true, "local", "file", "~/secret", "delete")
	f.Add([]byte(`{}`), "contains", "shutdown", false, "remote", "file", "relative/path", "browse")

	assertValidPolicy := func(t *testing.T, p store.MCPPolicy) {
		t.Helper()
		if err := ValidatePolicy(p); err != nil {
			return
		}
		if strings.TrimSpace(p.Name) == "" || len(p.Name) > 200 {
			t.Fatalf("ValidatePolicy accepted invalid name %q", p.Name)
		}
		if !p.AllConnections && len(p.ConnectionIDs) == 0 {
			t.Fatal("ValidatePolicy accepted empty connection scope")
		}
		if len(p.ConnectionIDs) > 1000 {
			t.Fatalf("ValidatePolicy accepted %d connections > 1000", len(p.ConnectionIDs))
		}
		if !p.AllKeys && len(p.KeyIDs) == 0 {
			t.Fatal("ValidatePolicy accepted empty key scope")
		}
		switch p.Category {
		case "ssh":
			if len(p.CommandRules) == 0 || len(p.CommandRules) > 100 {
				t.Fatalf("ValidatePolicy accepted %d command rules", len(p.CommandRules))
			}
		case "files":
			if len(p.FileRules) == 0 || len(p.FileRules) > 100 {
				t.Fatalf("ValidatePolicy accepted %d file rules", len(p.FileRules))
			}
			for _, r := range p.FileRules {
				if strings.ContainsRune(r.Path, 0) || len(r.Path) > 4096 {
					t.Fatalf("ValidatePolicy accepted invalid file rule path %q", r.Path)
				}
				if r.Side == "remote" && (!path.IsAbs(r.Path) || strings.ContainsRune(r.Path, '\\')) {
					t.Fatalf("ValidatePolicy accepted unsafe remote rule path %q", r.Path)
				}
				if r.Side == "local" {
					if _, err := LocalPath(r.Path); err != nil {
						t.Fatalf("ValidatePolicy accepted invalid local rule path %q: %v", r.Path, err)
					}
				}
			}
		default:
			t.Fatalf("ValidatePolicy accepted unknown category %q", p.Category)
		}
	}

	f.Fuzz(func(t *testing.T, raw []byte, mode, pattern string, ignoreCase bool, side, kind, filePath, action string) {
		var p store.MCPPolicy
		if err := json.Unmarshal(raw, &p); err == nil {
			assertValidPolicy(t, p)
		}
		assertValidPolicy(t, store.MCPPolicy{
			Name:           "fuzz-ssh",
			Category:       "ssh",
			AllConnections: true,
			AllKeys:        true,
			CommandRules: []store.MCPCommandRule{
				{Mode: mode, Pattern: pattern, IgnoreCase: ignoreCase},
			},
		})
		assertValidPolicy(t, store.MCPPolicy{
			Name:           "fuzz-files",
			Category:       "files",
			AllConnections: true,
			AllKeys:        true,
			FileRules: []store.MCPFileRule{
				{Side: side, Kind: kind, Path: filePath, DeniedActions: map[string]bool{action: true}},
			},
		})
	})
}

func FuzzLocalPath(f *testing.F) {
	seeds := []string{
		"",
		"~",
		"~/",
		"~/Documents",
		"~/a/../b",
		"~other/file",
		"/",
		"/tmp",
		"/tmp/a/../b",
		"/tmp/./file",
		"/tmp//file/",
		"relative/path",
		"./rel",
		"../rel",
		"/tmp\x00evil",
		"\x00",
		`/a\b`,
		`C:\Users\test`,
	}
	for _, s := range seeds {
		f.Add(s)
	}

	f.Fuzz(func(t *testing.T, name string) {
		got, err := LocalPath(name)
		if name == "" || strings.ContainsRune(name, 0) {
			if err == nil {
				t.Fatalf("LocalPath(%q) unexpectedly succeeded with %q", name, got)
			}
			return
		}
		if err != nil {
			return
		}
		if !filepath.IsAbs(got) {
			t.Fatalf("LocalPath(%q) returned non-absolute path %q", name, got)
		}
		if got != filepath.Clean(got) {
			t.Fatalf("LocalPath(%q) returned uncleaned path %q", name, got)
		}
		if strings.ContainsRune(got, 0) {
			t.Fatalf("LocalPath(%q) returned NUL byte in %q", name, got)
		}
		got2, err2 := LocalPath(got)
		if err2 != nil || got2 != got {
			t.Fatalf("LocalPath is not idempotent: LocalPath(%q) = (%q, %v)", got, got2, err2)
		}
	})
}
