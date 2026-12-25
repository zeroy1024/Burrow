package mcp

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/zeroy1024/Burrow/core/app"
	"github.com/zeroy1024/Burrow/core/testkit"
	"golang.org/x/crypto/ssh"
)

type noopHostKeyStore struct{}

func (noopHostKeyStore) CheckHostKey(context.Context, string, net.Addr, ssh.PublicKey) error {
	return nil
}
func (noopHostKeyStore) TrustHostKey(context.Context, string, net.Addr, ssh.PublicKey) error {
	return nil
}

func startSSHFixture(t *testing.T, password string, onExec func(string) (string, string, int)) (string, int) {
	t.Helper()
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	cfg := &ssh.ServerConfig{ServerVersion: "SSH-2.0-BurrowDesktopMCPTest"}
	cfg.PasswordCallback = func(_ ssh.ConnMetadata, pass []byte) (*ssh.Permissions, error) {
		if string(pass) == password {
			return &ssh.Permissions{}, nil
		}
		return nil, errors.New("bad password")
	}
	cfg.AddHostKey(signer)

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().(*net.TCPAddr)

	var mu sync.Mutex
	conns := map[net.Conn]struct{}{}
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			nc, err := ln.Accept()
			if err != nil {
				return
			}
			mu.Lock()
			conns[nc] = struct{}{}
			mu.Unlock()
			wg.Add(1)
			go func(c net.Conn) {
				defer wg.Done()
				defer func() {
					mu.Lock()
					delete(conns, c)
					mu.Unlock()
					_ = c.Close()
				}()
				sconn, chans, reqs, err := ssh.NewServerConn(c, cfg)
				if err != nil {
					return
				}
				defer sconn.Close()
				go ssh.DiscardRequests(reqs)
				for chReq := range chans {
					if chReq.ChannelType() != "session" {
						_ = chReq.Reject(ssh.UnknownChannelType, "unsupported")
						continue
					}
					ch, chReqs, err := chReq.Accept()
					if err != nil {
						continue
					}
					go func() {
						defer ch.Close()
						for req := range chReqs {
							if req.Type == "exec" {
								var p struct{ Command string }
								_ = ssh.Unmarshal(req.Payload, &p)
								_ = req.Reply(true, nil)
								stdout, stderr, code := "ok:"+p.Command, "", 0
								if onExec != nil {
									stdout, stderr, code = onExec(p.Command)
								}
								_, _ = io.WriteString(ch, stdout)
								_, _ = io.WriteString(ch.Stderr(), stderr)
								var status [4]byte
								binary.BigEndian.PutUint32(status[:], uint32(code))
								_, _ = ch.SendRequest("exit-status", false, status[:])
								return
							}
							_ = req.Reply(false, nil)
						}
					}()
				}
			}(nc)
		}
	}()
	t.Cleanup(func() {
		_ = ln.Close()
		mu.Lock()
		for c := range conns {
			_ = c.Close()
		}
		mu.Unlock()
		wg.Wait()
	})
	return "127.0.0.1", addr.Port
}

func bootMCPTestEnv(t *testing.T, onExec func(string) (string, string, int)) (*app.App, *Service, string, string, int) {
	t.Helper()
	host, port := startSSHFixture(t, "pw", onExec)
	a := app.New(app.Capabilities{
		DataDir:    t.TempDir(),
		AppVersion: "test-v1",
		ConnOptions: &testkit.ConnOptions{
			HostKeys: noopHostKeyStore{},
		},
	}, app.DesktopProfile())
	if err := a.Boot(t.Context()); err != nil {
		t.Fatalf("App.Boot: %v", err)
	}
	t.Cleanup(func() { _ = a.Close() })

	group, err := a.SaveGroup(t.Context(), app.ScopeSSH, "", "Default")
	if err != nil {
		t.Fatalf("SaveGroup: %v", err)
	}
	in := app.NewSiteInput(app.ScopeSSH)
	in.Name = "prod-api"
	in.Host = host
	in.Port = fmt.Sprintf("%d", port)
	in.PortEdited = true
	in.User = "ops"
	in.Auth = "password"
	in.GroupID = group.ID
	in.Password = "pw"
	in.PasswordChanged = true
	saved, err := a.SaveSite(t.Context(), in, nil)
	if err != nil {
		t.Fatalf("SaveSite: %v", err)
	}

	svc, err := New(a, Options{
		ApprovalTimeout:             5 * time.Second,
		InteractiveApproverAttached: true,
	})
	if err != nil {
		t.Fatalf("mcp.New: %v", err)
	}
	t.Cleanup(func() { _ = svc.Close() })

	cfg := DefaultConfig()
	cfg.Enabled = true
	cfg.Host = "127.0.0.1"
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	freePort := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()
	cfg.Port = freePort

	if err := svc.Configure(t.Context(), cfg); err != nil {
		t.Fatalf("Configure: %v", err)
	}
	return a, svc, saved.Endpoint.ID, fmt.Sprintf("http://127.0.0.1:%d/mcp", freePort), freePort
}

func mcpPOST(t *testing.T, endpoint, token string, body any, extraHeaders map[string]string) (*http.Response, []byte) {
	t.Helper()
	var payload []byte
	switch v := body.(type) {
	case string:
		payload = []byte(v)
	default:
		var err error
		payload, err = json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
	}
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, endpoint, bytes.NewReader(payload))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	for k, v := range extraHeaders {
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	data, err := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if err != nil {
		t.Fatal(err)
	}
	return resp, data
}

func callMCPTool(t *testing.T, endpoint, token, name string, args map[string]any) (bool, map[string]any) {
	t.Helper()
	resp, raw := mcpPOST(t, endpoint, token, map[string]any{
		"jsonrpc": "2.0",
		"id":      1,
		"method":  "tools/call",
		"params": map[string]any{
			"name":      name,
			"arguments": args,
		},
	}, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("tools/call %s status=%d body=%s", name, resp.StatusCode, string(raw))
	}
	var rpc struct {
		Result struct {
			IsError           bool           `json:"isError"`
			StructuredContent map[string]any `json:"structuredContent"`
		} `json:"result"`
		Error any `json:"error"`
	}
	if err := json.Unmarshal(raw, &rpc); err != nil {
		t.Fatalf("decode rpc response %s: %v", string(raw), err)
	}
	if rpc.Error != nil {
		t.Fatalf("unexpected JSON-RPC error: %v", rpc.Error)
	}
	return rpc.Result.IsError, rpc.Result.StructuredContent
}

func TestHTTPGuardsAuthAndDynamicTools(t *testing.T) {
	_, svc, hostID, endpoint, port := bootMCPTestEnv(t, nil)

	// Non-loopback listener configuration must be rejected.
	badCfg := DefaultConfig()
	badCfg.Host = "0.0.0.0"
	if err := svc.Configure(t.Context(), badCfg); err == nil {
		t.Fatal("expected non-loopback host to be rejected")
	}

	// Missing bearer token -> 401.
	resp, _ := mcpPOST(t, endpoint, "", map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/list"}, nil)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("missing bearer status = %d, want 401", resp.StatusCode)
	}

	// Cross-origin request -> 403.
	resp, _ = mcpPOST(t, endpoint, "invalid", map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/list"}, map[string]string{
		"Origin": "http://evil.example",
	})
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("cross-origin status = %d, want 403", resp.StatusCode)
	}

	// Create a read-only key and verify only connections_list + read tools are exposed.
	templates := svc.GrantTemplates()
	if len(templates) != 1 {
		t.Fatalf("expected 1 grant template, got %d", len(templates))
	}
	grant := KeyGrant{
		ConnectionID:   templates[0].ConnectionID,
		EndpointDigest: templates[0].EndpointDigest,
		Sources:        templates[0].Sources,
	}
	grant.SetPermission("read", true)
	keyID, secret, err := svc.SaveKeyEdit(t.Context(), KeyEdit{
		Name:         "readonly-agent",
		ApprovalMode: ApprovalAuto,
		Grants:       []KeyGrant{grant},
	})
	if err != nil || secret == "" {
		t.Fatalf("SaveKeyEdit: id=%q err=%v", keyID, err)
	}

	// Batch JSON-RPC -> 400.
	resp, _ = mcpPOST(t, endpoint, secret, `[{"jsonrpc":"2.0","id":1,"method":"tools/list"}]`, nil)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("batch status = %d, want 400", resp.StatusCode)
	}

	// Valid tools/list exposes only 5 read-capable tools (no ssh_exec, files_write, files_upload, tasks_*).
	resp, raw := mcpPOST(t, endpoint, secret, map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/list"}, map[string]string{
		"Origin": fmt.Sprintf("http://127.0.0.1:%d", port),
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("tools/list status = %d body=%s", resp.StatusCode, string(raw))
	}
	var listRPC struct {
		Result struct {
			Tools []struct{ Name string } `json:"tools"`
		} `json:"result"`
	}
	if err := json.Unmarshal(raw, &listRPC); err != nil {
		t.Fatal(err)
	}
	names := make([]string, 0, len(listRPC.Result.Tools))
	for _, tool := range listRPC.Result.Tools {
		names = append(names, tool.Name)
	}
	joined := strings.Join(names, ",")
	if strings.Contains(joined, "ssh_exec") || strings.Contains(joined, "tasks_") || !strings.Contains(joined, "files_read") {
		t.Fatalf("unexpected visible tools for read-only key: %v", names)
	}

	// Direct call to hidden tool ssh_exec returns permission_denied.
	isErr, content := callMCPTool(t, endpoint, secret, "ssh_exec", map[string]any{"connection_id": hostID, "command": "id"})
	if !isErr || content["status"] != "permission_denied" {
		t.Fatalf("expected permission_denied on hidden ssh_exec, got isErr=%v content=%+v", isErr, content)
	}

	// Revoking key immediately rejects subsequent requests with 401.
	if err := svc.SetKeyState(t.Context(), keyID, "revoked"); err != nil {
		t.Fatalf("SetKeyState: %v", err)
	}
	resp, _ = mcpPOST(t, endpoint, secret, map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/list"}, nil)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("revoked key status = %d, want 401", resp.StatusCode)
	}
}

func TestExecApprovalModesAndLiveOutputPreview(t *testing.T) {
	_, svc, hostID, endpoint, _ := bootMCPTestEnv(t, func(cmd string) (string, string, int) {
		return "\x1b[32mline1\x1b[0m\nline2:" + cmd + "\n", "", 0
	})

	templates := svc.GrantTemplates()
	grant := KeyGrant{
		ConnectionID:   templates[0].ConnectionID,
		EndpointDigest: templates[0].EndpointDigest,
		Sources:        templates[0].Sources,
	}
	grant.SetPermission("exec", true)

	_, secret, err := svc.SaveKeyEdit(t.Context(), KeyEdit{
		Name:         "ops-agent",
		ApprovalMode: ApprovalWritesAndExec,
		Grants:       []KeyGrant{grant},
	})
	if err != nil {
		t.Fatalf("SaveKeyEdit: %v", err)
	}

	// connections_list works without approval.
	isErr, listed := callMCPTool(t, endpoint, secret, "connections_list", map[string]any{"query": "prod"})
	if isErr || listed["total"] != float64(1) {
		t.Fatalf("connections_list = err:%v body:%+v", isErr, listed)
	}

	// ssh_exec under writes_and_exec enters ApprovalGate; approve it asynchronously.
	go func() {
		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			if pending := svc.PendingApprovals(); len(pending) == 1 {
				svc.DecideApproval(pending[0].ID, true)
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
	}()

	isErr, res := callMCPTool(t, endpoint, secret, "ssh_exec", map[string]any{
		"connection_id": hostID,
		"command":       "uptime",
	})
	if isErr || res["status"] != "completed" {
		t.Fatalf("approved ssh_exec failed: isErr=%v res=%+v", isErr, res)
	}
	opID, _ := res["operation_id"].(string)
	live, ok := svc.LiveEntry(opID)
	if !ok || live.Running || !strings.Contains(live.Output, "line1\nline2:uptime") || strings.Contains(live.Output, "\x1b") {
		t.Fatalf("unexpected live entry: ok=%v entry=%+v", ok, live)
	}

	// Denying confirmation blocks execution cleanly.
	go func() {
		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			if pending := svc.PendingApprovals(); len(pending) == 1 {
				svc.DecideApproval(pending[0].ID, false)
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
	}()
	isErr, deniedRes := callMCPTool(t, endpoint, secret, "ssh_exec", map[string]any{
		"connection_id": hostID,
		"command":       "reboot",
	})
	if !isErr || deniedRes["status"] != "approval_denied" {
		t.Fatalf("expected approval_denied, got isErr=%v res=%+v", isErr, deniedRes)
	}

	// Verify AdminData and 24h CallHistory reflect both calls.
	admin, err := svc.ReadAdminData(t.Context(), AuditQuery{Page: 1})
	if err != nil || admin.Page.TodayCalls < 3 || admin.Page.TodayIssues < 1 {
		t.Fatalf("ReadAdminData unexpected stats: %+v err=%v", admin.Page, err)
	}
	now := time.Now().Truncate(time.Hour)
	buckets, err := svc.CallHistory(t.Context(), now.Add(-23*time.Hour), time.Hour, 24)
	if err != nil || len(buckets) != 24 || buckets[23].Total < 3 || buckets[23].Issues < 1 {
		t.Fatalf("CallHistory unexpected buckets: last=%+v err=%v", buckets[len(buckets)-1], err)
	}
}

func TestAuthorizeLocalBlocksSymlinkEscape(t *testing.T) {
	allowed := t.TempDir()
	outside := t.TempDir()
	secretFile := filepath.Join(outside, "secret.txt")
	if err := os.WriteFile(secretFile, []byte("top-secret"), 0600); err != nil {
		t.Fatal(err)
	}
	linkPath := filepath.Join(allowed, "escape.txt")
	if err := os.Symlink(secretFile, linkPath); err != nil {
		t.Fatal(err)
	}
	if _, err := AuthorizeLocal([]string{allowed}, linkPath); err == nil {
		t.Fatal("expected symlink escape outside allowlist to be rejected")
	}
	good := filepath.Join(allowed, "ok.txt")
	if err := os.WriteFile(good, []byte("ok"), 0600); err != nil {
		t.Fatal(err)
	}
	if resolved, err := AuthorizeLocal([]string{allowed}, good); err != nil || resolved == "" {
		t.Fatalf("expected valid local path to pass: resolved=%q err=%v", resolved, err)
	}
}
