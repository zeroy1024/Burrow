//go:build jms_oauth_lab

package jumpserver

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestRestoreOAuthBoundary(t *testing.T) {
	for _, mode := range []string{"policy", "idle", "binding", "expired", "rotated", "retained", "identity", "invalid", "offline", "desktop", "locked", "policy-change"} {
		t.Run(mode, func(t *testing.T) {
			var calls, exchanges, stores, clears atomic.Int32
			var changed atomic.Bool
			srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.RawQuery != "" {
					t.Error("credential in query")
				}
				bearer := r.Header.Get("Authorization")
				if r.URL.Path == metadataPath {
					if bearer != "" || r.Header.Get("X-JMS-Client-Login-Session") != "" {
						t.Error("credentials sent during preflight")
					}
					fmt.Fprintf(w, `{"client_id":"official","client_login_policy":{"idle_lock_time":5,"max_session_time":120,"reauth_on_exit":%t}}`, mode == "policy" || changed.Load())
					return
				}
				calls.Add(1)
				if r.URL.Path == tokenPath {
					exchanges.Add(1)
					if bearer != "" || r.Method != "POST" || r.PostFormValue("client_id") != "burrow" || r.PostFormValue("grant_type") != "refresh_token" || r.PostFormValue("refresh_token") != "first" {
						t.Error("wrong refresh request")
					}
					switch mode {
					case "invalid":
						http.Error(w, `{"error":"invalid_grant"}`, 400)
					case "offline":
						w.WriteHeader(503)
					case "retained":
						fmt.Fprint(w, `{"access_token":"new","expires_in":3600}`)
					case "desktop", "locked":
						if r.PostFormValue("client_login_session_receipt") != "before" {
							t.Error("receipt missing")
						}
						fmt.Fprint(w, `{"access_token":"new","refresh_token":"second","expires_in":3600,"client_login_session_receipt":"after"}`)
					default:
						fmt.Fprint(w, `{"access_token":"new","refresh_token":"second","expires_in":3600}`)
					}
					return
				}
				if bearer != "Bearer new" {
					t.Error("stale access token")
				}
				switch r.URL.Path {
				case sessionPath:
					if r.Header.Get("X-JMS-Client-Login-Session") != "after" {
						t.Error("stale receipt")
					}
					fmt.Fprintf(w, `{"client_login_policy":{"idle_lock_time":5,"max_session_time":120,"reauth_on_exit":false},"client_login_session":{"locked":%t}}`, mode == "locked")
				case "/api/v1/users/profile/":
					if mode == "identity" {
						fmt.Fprint(w, `{"id":"other"}`)
					} else {
						fmt.Fprint(w, `{"id":"user"}`)
					}
				case "/api/v1/users/profile/permissions/":
					fmt.Fprint(w, `{"workbench_orgs":[{"id":"org"}]}`)
				default:
					t.Error("unexpected request")
				}
			}))
			defer srv.Close()
			src := oauthSource(t, srv.URL)
			c, err := New(src, new(net.Dialer).DialContext)
			if err != nil {
				t.Fatal(err)
			}
			defer c.Close()
			c.http.Transport = srv.Client().Transport
			now := time.Now()
			state := OAuthState{IdentityID: "user", Source: src, Started: now.Add(-time.Hour), LastAction: now, Access: "old", Refresh: "first", Expires: now.Add(-time.Second), RefreshAt: now.Add(-time.Minute)}
			switch mode {
			case "binding":
				state.Source.ClientID = "other"
			case "idle":
				state.LastAction = state.Started
			case "expired":
				state.Refresh = ""
			case "desktop", "locked":
				state.Desktop = true
				state.Receipt = "before"
			}
			save := func(updated *OAuthState) error {
				if updated == nil {
					clears.Add(1)
					return nil
				}
				stores.Add(1)
				want := "second"
				if mode == "retained" {
					want = "first"
				}
				if updated.Refresh != want || updated.Access != "new" || !updated.Started.Equal(state.Started) || updated.Expires.Sub(updated.RefreshAt) != time.Minute {
					t.Error("invalid rotation")
				}
				return nil
			}
			_, err = c.RestoreOAuth(t.Context(), state, save)
			switch mode {
			case "policy", "idle", "binding", "expired":
				if !LoginRequired(err) || calls.Load() != 0 {
					t.Fatal("preflight failed open", err)
				}
			case "identity", "locked":
				if !LoginRequired(err) {
					t.Fatal("inactive or wrong user accepted")
				}
			case "invalid":
				if !LoginRequired(err) || clears.Load() == 0 {
					t.Fatal("invalid grant retained")
				}
			case "offline":
				if err == nil || clears.Load() != 0 {
					t.Fatal("temporary failure discarded grant")
				}
			default:
				if err != nil || stores.Load() != 1 || !c.Persistent() {
					t.Fatal("restore failed", err)
				}
				if mode == "policy-change" {
					changed.Store(true)
					limits, err := c.UpdatePersistence(t.Context(), Limits{}, now)
					if err != nil || !limits.Reauth || c.Persistent() || clears.Load() != 1 {
						t.Fatal("new policy ignored", err)
					}
				}
			}
		})
	}
}

func TestRefreshSingleFlight(t *testing.T) {
	var count atomic.Int32
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		count.Add(1)
		fmt.Fprint(w, `{"access_token":"new","refresh_token":"rotated","expires_in":120}`)
	}))
	defer srv.Close()
	c, err := New(oauthSource(t, srv.URL), new(net.Dialer).DialContext)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	c.http.Transport = srv.Client().Transport
	c.token, c.revokeToken = "old", "first"
	c.expires = time.Now().Add(time.Second)
	c.oauth.refreshAt = time.Now().Add(-time.Second)
	var wg sync.WaitGroup
	for range 32 {
		wg.Go(func() {
			access, _, err := c.credentials(t.Context(), true)
			if err != nil || access != "new" {
				t.Error("unexpected refresh result", err)
			}
		})
	}
	wg.Wait()
	if count.Load() != 1 || c.Expires().Sub(c.RefreshAt()) != 12*time.Second {
		t.Fatal("wrong refresh count or window")
	}
	c.oauth.refreshAt = time.Now()
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, _, err := c.credentials(ctx, true); !errors.Is(err, context.Canceled) || count.Load() != 1 {
		t.Fatal("canceled request exchanged a token")
	}
}
