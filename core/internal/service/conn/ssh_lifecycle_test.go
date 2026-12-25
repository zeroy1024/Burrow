package conn

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestLongCommandDoesNotBlockSecondChannel(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	srv := startTestSSHServer(t, sshServerOpts{password: "fixture", onExec: func(cmd string) (string, string, int) {
		if cmd == "wait-for-test" {
			close(started)
			<-release
		}
		return cmd, "", 0
	}})
	svc := New(Options{HostKeys: newMemHostKeyStore(srv.hostPubKey)})
	defer svc.CloseAll()
	defer close(release)
	mainCtx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	spec := makeSSHSpec("fixture", srv, "fixture")
	spec.GroupID = "shared-fixture"
	go func() { _, _ = svc.Exec(mainCtx, ScopeAgent, spec, "wait-for-test", nil) }()
	select {
	case <-started:
	case <-mainCtx.Done():
		t.Fatal("first local test command did not start")
	}
	ctx, stop := context.WithTimeout(mainCtx, time.Second)
	defer stop()
	result, err := svc.Exec(ctx, ScopeAgent, spec, "quick-fixture", nil)
	if err != nil || string(result.Stdout) != "quick-fixture" {
		t.Fatalf("parallel command = %q, err = %v, server saw %d exec request(s)", result.Stdout, err, srv.execCount.Load())
	}
}

func TestSFTPReportsSubsystemFailure(t *testing.T) {
	srv := startTestSSHServer(t, sshServerOpts{password: "fixture"})
	svc := New(Options{HostKeys: newMemHostKeyStore(srv.hostPubKey)})
	defer svc.CloseAll()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	spec := makeSSHSpec("fixture", srv, "fixture")
	masked := 0
	for range 10 {
		_, err := svc.OpenFiles(ctx, ScopeTerminal, spec)
		if err == nil {
			t.Fatal("fixture should reject starting an SFTP subsystem")
		}
		if errors.Is(err, ErrServiceClosed) {
			masked++
		}
	}
	if masked > 0 {
		t.Fatalf("%d of 10 intentional unsupported-subsystem failures returned ErrServiceClosed while service and context remained open", masked)
	}
}

func TestRenamedHostKeepsConnectionVisibleToProfileClose(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	srv := startTestSSHServer(t, sshServerOpts{password: "fixture", onExec: func(cmd string) (string, string, int) {
		if cmd == "wait-for-test" {
			close(started)
			<-release
		}
		return cmd, "", 0
	}})
	svc := New(Options{HostKeys: newMemHostKeyStore(srv.hostPubKey)})
	defer svc.CloseAll()
	defer close(release)
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	spec := makeSSHSpec("fixture", srv, "fixture")
	spec.GroupID = "shared-fixture"
	oldResult := make(chan error, 1)
	go func() { _, err := svc.Exec(ctx, ScopeAgent, spec, "wait-for-test", nil); oldResult <- err }()
	select {
	case <-started:
	case <-ctx.Done():
		t.Fatal("original local test command did not start")
	}
	updated := spec
	updated.Endpoint.Name = "renamed-fixture"
	updated.Endpoint.UpdatedAt = time.Now()
	result, err := svc.Exec(ctx, ScopeAgent, updated, "quick-fixture", nil)
	if err != nil || string(result.Stdout) != "quick-fixture" {
		t.Fatalf("replacement group returned %q, %v", result.Stdout, err)
	}
	if count := srv.acceptedCount.Load(); count != 1 {
		t.Errorf("display-only edit opened %d SSH transports", count)
	}
	svc.CloseByProfile(spec.ProfileID)
	select {
	case <-oldResult:
	case <-time.After(300 * time.Millisecond):
		t.Fatalf("original command is still open after profile eviction, reported live references = %d", svc.RefCount(RefFilter{ProfileID: spec.ProfileID}))
	}
}
