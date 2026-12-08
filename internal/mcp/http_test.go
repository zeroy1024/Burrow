package mcp

import (
	"context"
	"encoding/json"
	"net"
	"path/filepath"
	"testing"

	"github.com/zeroy1024/Burrow/internal/infra/store"
)

type listenerTestBackend struct {
	Backend
	stops int
}

func (b *listenerTestBackend) Quiesce(context.Context, string, bool) error {
	b.stops++
	return nil
}

func TestConfigureUnavailableAddressKeepsExistingListener(t *testing.T) {
	ctx := t.Context()
	db, err := store.Open(ctx, filepath.Join(t.TempDir(), "burrow.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	})
	backend := &listenerTestBackend{}
	s, err := NewService(ctx, db, backend, "test", nil)
	if err != nil {
		t.Fatal(err)
	}
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := s.Close(); err != nil {
			t.Error(err)
		}
	})
	old := Config{Enabled: true, Host: "127.0.0.1", Port: listener.Addr().(*net.TCPAddr).Port, RetentionDays: 30}
	s.config = old
	s.serve(old, listener)
	if err := s.Configure(ctx, old); err != nil {
		t.Fatal(err)
	}
	blocker, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { blocker.Close() })
	blocked := old
	blocked.Port = blocker.Addr().(*net.TCPAddr).Port
	if err := s.Configure(ctx, blocked); err == nil {
		t.Fatal("configured an occupied port")
	}
	current, running, _, _ := s.Status()
	if current != old || !running || backend.stops != 0 {
		t.Fatalf("existing service changed after failed edit: %v, running=%v, stopped=%d", current, running, backend.stops)
	}
	var raw []byte
	if found, err := db.ReadSetting(ctx, "mcp", &raw); err != nil || !found {
		t.Fatalf("read saved listener: found=%v, err=%v", found, err)
	}
	var saved Config
	if err := json.Unmarshal(raw, &saved); err != nil || saved != old {
		t.Fatalf("saved listener changed after failed edit: %v, err=%v", saved, err)
	}

	s.storageFault(context.DeadlineExceeded)
	if err := s.Configure(ctx, old); err != nil {
		t.Fatalf("could not recover the faulted listener on its current address: %v", err)
	}
	if !s.Accepting() {
		t.Fatal("recovered listener is not accepting requests")
	}
}
