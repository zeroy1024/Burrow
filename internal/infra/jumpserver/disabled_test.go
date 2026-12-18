//go:build !jms_oauth_lab

package jumpserver

import (
	"context"
	"net"
	"testing"
	"time"

	"github.com/zeroy1024/Burrow/internal/domain/asset"
)

func TestDisabledOAuthRejectsDirectCalls(t *testing.T) {
	src := asset.Source{ID: "legacy", Name: "Legacy", Site: "https://example.invalid", ClientID: "independent", CallbackPort: 14876}
	if _, err := New(src, new(net.Dialer).DialContext); err == nil {
		t.Fatal("accepted registration")
	}
	// Exercise internal entry points even if a caller bypasses New.
	client := &Client{source: src}
	if _, err := client.LoginOAuth(t.Context(), func(string) { t.Error("browser invoked") }); !LoginRequired(err) {
		t.Fatal("OAuth login allowed", err)
	}
	now := time.Now()
	saved := OAuthState{Source: src, IdentityID: "user", Access: "old", Refresh: "old", Started: now, LastAction: now, Expires: now.Add(time.Hour), RefreshAt: now}
	if _, err := client.RestoreOAuth(t.Context(), saved, func(*OAuthState) error { t.Error("grant persisted"); return nil }); !LoginRequired(err) {
		t.Fatal("OAuth restore allowed", err)
	}
	client.token, client.revokeToken, client.expires = "old", "unused", now.Add(time.Hour)
	client.oauth.refreshAt = now
	if _, _, err := client.credentials(context.Background(), true); !LoginRequired(err) {
		t.Fatal("injected access token accepted")
	}
	if !client.RefreshAt().IsZero() {
		t.Fatal("scheduled disabled refresh")
	}
}
