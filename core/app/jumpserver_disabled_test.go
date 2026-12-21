//go:build !jms_oauth_lab

package app

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/zeroy1024/Burrow/core/domain/asset"
	api "github.com/zeroy1024/Burrow/core/internal/infra/jumpserver"
	"github.com/zeroy1024/Burrow/core/internal/infra/vault"
)

func TestDisabledOAuthCannotResumeOrDial(t *testing.T) {
	var requests atomic.Int32
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { requests.Add(1); w.WriteHeader(http.StatusForbidden) }))
	defer server.Close()
	ctx := t.Context()
	dir := t.TempDir()
	a := remoteCore(t, dir)
	src := asset.Source{ID: "legacy", Name: "Legacy", Site: server.URL, ClientID: "independent", CallbackPort: 14876, HTTPSCallback: true}
	if _, err := a.SaveSource(ctx, asset.Source{Name: src.Name, Site: src.Site, ClientID: src.ClientID, CallbackPort: src.CallbackPort}); err == nil {
		t.Fatal("OAuth source creation allowed")
	}
	// Simulate an upgrade with a stored registration and encrypted grant.
	raw, err := json.Marshal([]asset.Source{src})
	if err != nil {
		t.Fatal(err)
	}
	key := oauthSecretID(src.ID)
	changes, err := a.Vault().Prepare([]vault.PlainItem{{ID: key, Kind: "session_password", Revision: "old", Data: []byte(`{"Access":"unused","Refresh":"unused"}`)}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := a.Store().SaveSettingWithVault(ctx, sourcesKey, raw, changes); err != nil {
		t.Fatal(err)
	}
	if err := a.Close(); err != nil {
		t.Fatal(err)
	}
	a = remoteCore(t, dir)
	sources, err := a.Sources(ctx)
	if err != nil || len(sources) != 1 || sources[0] != src {
		t.Fatal("legacy registration changed on boot", err)
	}
	if _, err = a.readOAuth(ctx, src); !api.LoginRequired(err) {
		t.Fatal("read disabled credential", err)
	}
	if _, err = a.LoginSource(ctx, src.ID, "not-a-fallback", nil); err == nil {
		t.Fatal("implicit password fallback")
	}
	for _, restore := range []bool{false, true} {
		if _, err := a.loginSource(ctx, src.ID, "", nil, func(string) { t.Error("browser invoked") }, restore); err == nil {
			t.Fatal("OAuth started")
		}
	}
	if a.managedLogin(src.ID) != nil || requests.Load() != 0 {
		t.Fatal("disabled source started a session")
	}
	if _, err := a.Vault().Get(ctx, key); err != nil {
		t.Fatal("startup removed a credential", err)
	}
	src.ClientID, src.CallbackPort, src.HTTPSCallback, src.Username = "", 0, false, "sample"
	if _, err := a.SaveSource(ctx, src); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Vault().Get(ctx, key); !errors.Is(err, vault.ErrNotFound) {
		t.Fatal("grant survived explicit conversion")
	}
}
