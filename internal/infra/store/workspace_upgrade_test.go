package store

import (
	"bytes"
	"encoding/json"
	"testing"
)

func TestRemoteWorkspaceUpgradeKeepsV2Atomically(t *testing.T) {
	s, _ := openTestStore(t)
	ctx := t.Context()
	value := []byte(`{"id":"local","name":"ssh","host":"test.invalid"}`)
	v2 := Workspace{Layout: []byte(`{"version":2}`), Endpoints: []Endpoint{{ID: EndpointID(value), Value: value}}}
	if err := s.SaveWorkspace(ctx, v2); err != nil {
		t.Fatal(err)
	}
	v3 := Workspace{Layout: []byte(`{"version":3}`)}
	bad := v3
	bad.Endpoints = []Endpoint{{ID: "invalid", Value: value}}
	if err := s.SaveWorkspace(ctx, bad); err == nil {
		t.Fatal("accepted invalid endpoint")
	}
	var backup []byte
	if ok, err := s.ReadSetting(ctx, WorkspaceV2Backup, &backup); ok || err != nil {
		t.Fatal("partial backup", err)
	}
	c, err := s.ReadCatalog(ctx)
	if err != nil || !bytes.Equal(c.Workspace.Layout, v2.Layout) || len(c.Workspace.Endpoints) != 1 {
		t.Fatal("lost V2", err)
	}
	if err := s.SaveWorkspace(ctx, v3); err != nil {
		t.Fatal(err)
	}
	c, err = s.ReadCatalog(ctx)
	if err != nil || !bytes.Equal(c.Workspace.Layout, v3.Layout) || len(c.Workspace.Endpoints) != 0 {
		t.Fatal("failed V3", err)
	}
	if ok, err := s.ReadSetting(ctx, WorkspaceV2Backup, &backup); !ok || err != nil {
		t.Fatal("no backup", err)
	}
	var recovered Workspace
	if err := json.Unmarshal(backup, &recovered); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(recovered.Layout, v2.Layout) || len(recovered.Endpoints) != 1 || !bytes.Equal(recovered.Endpoints[0].Value, value) {
		t.Fatal("backup incomplete")
	}
	if err := s.SaveWorkspace(ctx, recovered); err != nil {
		t.Fatal(err)
	}
}
