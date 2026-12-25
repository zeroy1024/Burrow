package conn

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/zeroy1024/Burrow/core/domain/profile"
	"github.com/zeroy1024/Burrow/core/internal/infra/fileclient"
)

func trackedFTPFixtureSpec() EndpointSpec {
	return EndpointSpec{ProfileID: "fixture", GroupID: "fixture-tab", Endpoint: profile.Endpoint{
		Config: profile.Config{ID: "fixture", Auth: "anonymous"}, Protocol: "ftp", Name: "Fixture", Host: "127.0.0.1", Port: 21,
	}}
}

func TestCloseCancelsPendingFTPOpen(t *testing.T) {
	for _, closeFiles := range []struct {
		name  string
		close func(*Service, EndpointSpec)
	}{
		{name: "profile", close: func(s *Service, spec EndpointSpec) { s.CloseByProfile(spec.ProfileID) }},
		{name: "scope", close: func(s *Service, _ EndpointSpec) { s.CloseScope(ScopeAgent) }},
		{name: "group", close: func(s *Service, spec EndpointSpec) { s.CloseGroup(ScopeAgent, spec.GroupID) }},
	} {
		t.Run(closeFiles.name, func(t *testing.T) {
			started, cancelled, finish := make(chan struct{}), make(chan struct{}), make(chan struct{})
			candidate := newFakeFileClient()
			svc := New(Options{DialFTP: func(ctx context.Context, _ fileclient.FTPConfig) (fileclient.Client, error) {
				close(started)
				<-ctx.Done()
				close(cancelled)
				<-finish
				return candidate, nil
			}})
			defer svc.CloseAll()
			defer close(finish)
			ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
			defer cancel()
			result := make(chan error, 1)
			spec := trackedFTPFixtureSpec()
			go func() { _, err := svc.OpenFiles(ctx, ScopeAgent, spec); result <- err }()
			select {
			case <-started:
			case <-ctx.Done():
				t.Fatal("did not enter synthetic dial")
			}
			closeFiles.close(svc, spec)
			select {
			case <-cancelled:
			case <-ctx.Done():
				t.Fatal("close did not cancel the pending dial")
			}
			// The noncooperative dial returns a handle despite cancellation.
			select {
			case finish <- struct{}{}:
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
			select {
			case err := <-result:
				if !errors.Is(err, ErrServiceClosed) {
					t.Fatalf("pending open delivered after close: %v", err)
				}
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
			if !candidate.isClosed() {
				t.Fatal("late FTP client was not closed")
			}
		})
	}
}

func TestStandaloneFTPWithGroupCountsGatewayReference(t *testing.T) {
	svc := New(Options{DialFTP: func(context.Context, fileclient.FTPConfig) (fileclient.Client, error) {
		return newFakeFileClient(), nil
	}})
	defer svc.CloseAll()
	spec := trackedFTPFixtureSpec()
	spec.Route = []profile.GatewayHop{{ID: "fixture-gateway", Name: "Fixture gateway", Kind: "socks5", SOCKS: &profile.SOCKSGateway{Address: "127.0.0.1", Port: 1080}}}
	client, err := svc.OpenFiles(t.Context(), ScopeAgent, spec)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	if actual := svc.RefCount(RefFilter{GatewayID: "fixture-gateway"}); actual != 1 {
		t.Fatalf("gateway reference count = %d while FTP handle is open", actual)
	}
}
