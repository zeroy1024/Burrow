package jumpserver

import (
	"context"
	"net"
	"sync/atomic"
	"testing"
	"time"

	"github.com/zeroy1024/Burrow/core/domain/asset"
	api "github.com/zeroy1024/Burrow/core/internal/infra/jumpserver"
)

func TestCanceledSiteReleasesRouteOnce(t *testing.T) {
	client, err := api.New(asset.Source{ID: "id", Name: "Portal", Site: "https://example.invalid"}, new(net.Dialer).DialContext)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	var calls atomic.Int32
	site := New(t.Context(), client, func() {
		if calls.Add(1) == 1 {
			close(done)
		}
	})
	ctx, stop := site.link(context.Background())
	defer stop()
	site.Close()
	site.Close()
	select {
	case <-ctx.Done():
	case <-time.After(time.Second):
		t.Fatal("leaked request")
	}
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("leaked gateway")
	}
	if site.Active() || calls.Load() != 1 {
		t.Fatal("bad release")
	}
}
