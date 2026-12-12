package mcp

import (
	"context"
	"errors"
	"testing"

	"github.com/zeroy1024/Burrow/internal/infra/store"
)

func TestProtocolTracksRequestUntilRelease(t *testing.T) {
	s, _, _ := newTestService(t, &testMCPBackend{})
	end, err := s.Protocol().Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := s.waitInFlight(ctx); !errors.Is(err, context.Canceled) {
		t.Errorf("request not tracked during authentication: %v", err)
	}
	end()
	if err := s.waitInFlight(ctx); err != nil {
		t.Fatalf("released request still blocks shutdown: %v", err)
	}
}

func TestRequestRechecksDisabledKeyAfterAuthentication(t *testing.T) {
	ctx := t.Context()
	backend := &testMCPBackend{connections: []Connection{{ConnectionInfo: ConnectionInfo{ID: "c", Protocol: "ssh", Identity: "rev"}}}}
	s, db, _ := newTestService(t, backend)
	s.accepting.Store(true)
	key, secret, err := s.CreateKey(ctx, store.MCPKey{
		Name: "client", Grants: []store.MCPGrant{{ConnectionID: "c", EndpointDigest: "rev", Read: true}},
	})
	if err != nil {
		t.Fatal(err)
	}
	caller, err := s.Protocol().Authenticate(ctx, secret)
	if err != nil {
		t.Fatal(err)
	}
	defer caller.Release()
	args := `{"connection_id":"c","path":"/file"}`
	body := `{"method":"tools/call","params":{"name":"files_stat","arguments":` + args + "}}"
	request, err := caller.BeginAudit(ctx, "POST", []byte(body), false)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SetKeyState(ctx, key.ID, "disabled"); err != nil {
		t.Fatal(err)
	}
	out, err := request.Call(ctx, "files_stat", []byte(args))
	if ErrorCode(err) != "permission_denied" || backend.openCalls.Load() != 0 {
		t.Fatalf("disabled key reached file operations: err=%v, opens=%d", err, backend.openCalls.Load())
	}
	request.FinishAudit(ctx, Response{Status: 200, Body: []byte(`{"result":{"isError":true}}`)})
	op, err := db.MCPOperation(ctx, request.audit.op.ID)
	if err != nil {
		t.Fatal(err)
	}
	if out["operation_id"] != op.ID || op.KeyID != key.ID || op.Status != "permission_denied" {
		t.Fatalf("wrong audit record: result=%v, id=%s key=%s status=%s", out, op.ID, op.KeyID, op.Status)
	}
}
