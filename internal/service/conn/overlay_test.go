package conn

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/zeroy1024/Burrow/internal/domain/errcode"
	"github.com/zeroy1024/Burrow/internal/domain/profile"
)

func TestOverlayAuthorizationAndStatusSnapshots(t *testing.T) {
	s := New(Options{})
	defer s.CloseAll()
	started := make(chan func(TunnelStatus), 1)
	authorized := make(chan struct{})
	s.overlayDrivers["test"] = func(profile.GatewayHop) (overlayPlan, error) {
		return overlayPlan{
			identity: "node", configKey: "v1",
			open: func(ctx context.Context, report func(TunnelStatus)) (OverlayTunnel, TunnelStatus, error) {
				started <- report
				select {
				case <-ctx.Done():
					return nil, TunnelStatus{}, ctx.Err()
				case <-authorized:
					return newFakeWGTunnel(), TunnelStatus{State: TunnelOnline, NodeID: "node"}, nil
				}
			},
		}, nil
	}
	hop := profile.GatewayHop{Kind: "test", ID: "gw"}
	type result struct {
		lease overlayLease
		err   error
	}
	acquired := make(chan result, 1)
	go func() {
		lease, err := s.acquireOverlay(t.Context(), hop, false)
		acquired <- result{lease, err}
	}()
	report := <-started
	current := func() GatewayPoolEntrySnapshot {
		t.Helper()
		entries := s.Snapshot().GatewayEntries
		if len(entries) != 1 || entries[0].Status == nil {
			t.Fatalf("unexpected entries: %+v", entries)
		}
		return entries[0]
	}
	if e := current(); e.Status.State != TunnelConnecting || e.Ready {
		t.Fatalf("opening tunnel: %+v", e)
	}
	const authURL = "https://example.invalid/authorize"
	before := s.Snapshot().Rev
	report(TunnelStatus{State: TunnelNeedsAuth, AuthURL: authURL})
	if e := current(); e.Ready || e.Status.State != TunnelNeedsAuth || e.Status.AuthURL != authURL || s.Snapshot().Rev <= before {
		t.Fatalf("authorization wait: %+v", e.Status)
	}
	close(authorized)
	got := <-acquired
	if got.err != nil {
		t.Fatal(got.err)
	}
	if e := current(); !e.Ready || e.Status.State != TunnelOnline || e.Status.NodeID != "node" || e.Status.AuthURL != "" {
		t.Fatalf("authorized tunnel: %+v", e.Status)
	}
	change := TunnelStatus{
		State: TunnelError, VirtualIPs: []string{"10.0.0.2"},
		Detail: errcode.Concat(" ", errcode.NamedText("gatewayConnecting", "name", "test")),
	}
	report(change)
	change.VirtualIPs[0] = "mutated"
	first := current()
	first.Status.Detail.Parts[0].Args["name"] = "mutated"
	if e := current(); e.Ready || e.Status.State != TunnelError || e.Status.VirtualIPs[0] != "10.0.0.2" || e.Status.Detail.Parts[0].Args["name"] != "test" {
		t.Fatalf("snapshot did not isolate the reported status: %+v", e.Status)
	}
	got.lease.release()
	waitUntil(t, time.Second, func() bool { return len(s.Snapshot().GatewayEntries) == 0 }, "released tunnel remained pooled")
	replacement, err := s.acquireOverlay(t.Context(), hop, false)
	if err != nil {
		t.Fatal(err)
	}
	defer replacement.release()
	report(TunnelStatus{State: TunnelOffline})
	if !current().Ready {
		t.Fatal("late callback changed the replacement tunnel")
	}
}

func TestOverlayPoolSeparatesKindsAndCancelsPendingOpen(t *testing.T) {
	s := New(Options{})
	defer s.CloseAll()
	driver := func(hop profile.GatewayHop) (overlayPlan, error) {
		return overlayPlan{
			identity: "same-node", configKey: "same-config",
			open: func(ctx context.Context, report func(TunnelStatus)) (OverlayTunnel, TunnelStatus, error) {
				if hop.Kind == "waiting" {
					report(TunnelStatus{State: TunnelNeedsAuth})
					<-ctx.Done()
					return nil, TunnelStatus{}, ctx.Err()
				}
				return newFakeWGTunnel(), TunnelStatus{State: TunnelOnline}, nil
			},
		}, nil
	}
	s.overlayDrivers["first"], s.overlayDrivers["waiting"] = driver, driver
	active, err := s.acquireOverlay(t.Context(), profile.GatewayHop{Kind: "first", ID: "a"}, false)
	if err != nil {
		t.Fatal(err)
	}
	defer active.release()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := s.acquireOverlay(ctx, profile.GatewayHop{Kind: "waiting", ID: "b"}, false)
		done <- err
	}()
	waitUntil(t, time.Second, func() bool {
		entries := s.Snapshot().GatewayEntries
		return len(entries) == 2 && entries[0].Ready && entries[1].Status.State == TunnelNeedsAuth
	}, "protocols with the same identity did not open separately")
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled acquire: %v", err)
	}
	waitUntil(t, time.Second, func() bool {
		entries := s.Snapshot().GatewayEntries
		return len(entries) == 1 && entries[0].Kind == "first" && entries[0].Ready
	}, "canceling one driver affected its sibling or left an entry behind")
}
