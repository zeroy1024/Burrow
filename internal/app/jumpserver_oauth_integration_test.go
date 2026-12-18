//go:build jumpserverintegration && jms_oauth_lab

package app

import (
	"bytes"
	"context"
	"crypto/x509"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/zeroy1024/Burrow/internal/domain/asset"
	"github.com/zeroy1024/Burrow/internal/infra/vault"
	fixture "github.com/zeroy1024/Burrow/test/fixtures/jumpserver"
)

// Run in its own test process. Trust only the disposable reverse proxy.
func TestOAuthVaultRestart(t *testing.T) {
	site := fixture.StartOAuth(t)
	t.Setenv("GODEBUG", os.Getenv("GODEBUG")+",x509usefallbackroots=1")
	roots := x509.NewCertPool()
	roots.AddCert(site.Server.Certificate())
	x509.SetFallbackRoots(roots)
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	defer cancel()
	dir := t.TempDir()
	a := remoteCore(t, dir)
	src, err := a.SaveSource(ctx, site.Source)
	if err != nil {
		t.Fatal(err)
	}
	user, err := a.loginSource(ctx, src.ID, "", nil, site.Browser(t, ctx, cancel), false)
	if err != nil {
		t.Fatal(err)
	}
	state, err := a.readOAuth(ctx, src)
	if err != nil || state.Refresh == "" || state.Access == "" {
		t.Fatal("missing OAuth state", err)
	}
	check := func() {
		t.Helper()
		for until := time.Now().Add(12 * time.Second); a.SourceIdentity(src.ID).ID != user.ID; {
			if time.Now().After(until) {
				t.Fatal("no silent restore")
			}
			time.Sleep(20 * time.Millisecond)
		}
		page, err := a.ManagedAssets(ctx, src.ID, user.Organizations[0].ID, asset.Query{Search: "burrow-"})
		if err != nil || len(page.Items) != 3 {
			t.Fatal("protected asset list", err)
		}
	}
	restart := func() {
		t.Helper()
		if err := a.Close(); err != nil {
			t.Fatal(err)
		}
		a = remoteCore(t, dir)
		check()
	}
	var raw []byte
	item, err := a.Store().ReadVaultItem(ctx, oauthSecretID(src.ID))
	if err != nil {
		t.Fatal(err)
	}
	if found, err := a.Store().ReadSetting(ctx, sourcesKey, &raw); err != nil || !found {
		t.Fatal(err)
	}
	for _, token := range []string{state.Access, state.Refresh} {
		if bytes.Contains(raw, []byte(token)) || bytes.Contains(item.Ciphertext, []byte(token)) {
			t.Fatal("plaintext OAuth token")
		}
	}
	restart()
	t.Log("encrypted grant restored without browser, asset list verified")
	// Move only the client-side refresh time. Core issues and rotates real credentials.
	state.RefreshAt = time.Now().Add(time.Second)
	if err := a.oauthWriter(src.ID, a.managedLogin(src.ID))(state); err != nil {
		t.Fatal(err)
	}
	restart()
	for until := time.Now().Add(10 * time.Second); ; {
		next, err := a.readOAuth(ctx, src)
		if err != nil {
			t.Fatal(err)
		}
		if next.Access != state.Access && next.Refresh != "" && next.Refresh != state.Refresh {
			break
		}
		if time.Now().After(until) {
			t.Fatal("no rotation")
		}
		time.Sleep(100 * time.Millisecond)
	}
	restart()
	t.Log("automatic refresh and rotated grant verified after restart")
	if err := a.ChangeVaultProtection(ctx, ProtectionChangeRequest{Kind: ProtectionEnable, New: "fixture-unlock", Confirm: "fixture-unlock"}); err != nil {
		t.Fatal(err)
	}
	if err := a.LockVault(ctx); err != nil {
		t.Fatal(err)
	}
	if a.SourceIdentity(src.ID).ID != "" {
		t.Fatal("active login after vault lock")
	}
	if _, err := a.readOAuth(ctx, src); !errors.Is(err, vault.ErrLocked) {
		t.Fatal("credential accessible with vault locked", err)
	}
	if err := a.UnlockVault(ctx, []byte("fixture-unlock")); err != nil {
		t.Fatal(err)
	}
	check()
	t.Log("grant survives rekey and restores only after unlocking")
	late := a.oauthWriter(src.ID, a.managedLogin(src.ID))
	if err := <-a.LogoutSource(src.ID); err != nil {
		t.Fatal(err)
	}
	if err := late(state); !errors.Is(err, context.Canceled) {
		t.Fatal("stale session wrote after logout", err)
	}
	if _, err := a.readOAuth(ctx, src); !errors.Is(err, vault.ErrNotFound) {
		t.Fatal("grant retained", err)
	}
	t.Log("explicit logout removed vault grant")
}
