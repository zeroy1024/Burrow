package mcp

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"

	"github.com/zeroy1024/Burrow/core/internal/infra/store"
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

func TestPreAuthRateLimitRecovery(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, _, _ := newTestService(t, &testMCPBackend{})
		s.accepting.Store(true)
		limiter := s.authLimiter()
		for range int(limiter.burst) {
			limiter.penalize()
		}

		check := func(want error) {
			t.Helper()
			_, err := s.Protocol().Authenticate(t.Context(), "")
			if !errors.Is(err, want) {
				t.Fatalf("missing key: got %v, want %v", err, want)
			}
			if !s.Accepting() {
				t.Fatal("failed authentication stopped the service")
			}
		}
		// At ten tokens per second, the first token is available at 100 ms.
		check(ErrAuthLimited)
		time.Sleep(99 * time.Millisecond)
		check(ErrAuthLimited)
		time.Sleep(time.Millisecond)
		check(ErrUnauthorized)
		check(ErrAuthLimited)
	})
}
