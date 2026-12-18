//go:build jms_oauth_lab

package jumpserver

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"

	"fmt"

	"net"
	"net/http"
	"net/http/httptest"
	"net/url"

	"sync/atomic"
	"testing"
	"time"

	"github.com/zeroy1024/Burrow/internal/domain/asset"
)

func oauthSource(t *testing.T, site string) asset.Source {
	t.Helper()
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	return asset.Source{ID: "corp", Name: "Corp", Site: site, ClientID: "burrow", CallbackPort: l.Addr().(*net.TCPAddr).Port}
}

func TestRevocationUsesIssuerAndNeverRenews(t *testing.T) {
	for _, mode := range []string{"desktop", "public", "no-refresh", "expired", "redirect", "unsupported"} {
		t.Run(mode, func(t *testing.T) {
			var desktop, public atomic.Int32
			srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != "POST" || r.URL.RawQuery != "" {
					t.Error("credentials in URL or incorrect method")
				}
				switch r.URL.Path {
				case sessionRevoke:
					desktop.Add(1)
					var reason struct{ Reason string }
					if json.NewDecoder(r.Body).Decode(&reason) != nil || reason.Reason != "app_exit" ||
						r.Header.Get("Authorization") != "Bearer access" || r.Header.Get("X-JMS-Client-Login-Session") != "receipt" {
						t.Error("incorrect desktop session revocation")
					}
					if mode == "unsupported" {
						w.WriteHeader(http.StatusNotFound)
					} else {
						w.WriteHeader(http.StatusNoContent)
					}
				case oauthRevoke:
					public.Add(1)
					expect, hint := "refresh", "refresh_token"
					if mode == "no-refresh" {
						expect, hint = "access", "access_token"
					}
					if r.Header.Get("Authorization") != "" || r.Header.Get("X-JMS-Client-Login-Session") != "" ||
						r.PostFormValue("client_id") != "burrow" || r.PostFormValue("token") != expect ||
						r.PostFormValue("token_type_hint") != hint || r.PostFormValue("grant_type") != "" {
						t.Error("incorrect public revocation")
					}
					if mode == "redirect" {
						http.Redirect(w, r, "/wrong", http.StatusTemporaryRedirect)
					}
				default:
					t.Error("unexpected request path")
					w.WriteHeader(http.StatusBadRequest)
				}
			}))
			defer srv.Close()
			src := oauthSource(t, srv.URL)
			src.Connector = "https://elsewhere.invalid"
			c, err := New(src, new(net.Dialer).DialContext)
			if err != nil {
				t.Fatal(err)
			}
			defer c.Close()
			c.http.Transport = srv.Client().Transport
			c.desktopPolicy = mode == "desktop" || mode == "unsupported" || mode == "expired"
			c.token, c.receipt, c.revokeToken = "access", "receipt", "refresh"
			c.expires = time.Now().Add(time.Minute)
			if mode == "expired" {
				c.expires = time.Now().Add(-time.Minute)
			}
			if mode == "no-refresh" {
				c.revokeToken = ""
			}
			if err := c.Revoke(t.Context(), true); (err != nil) != (mode == "redirect") {
				t.Fatal("wrong revoke result", err)
			}
			if (desktop.Load() == 1) != (mode == "desktop" || mode == "unsupported") || (public.Load() == 1) != (mode != "desktop") {
				t.Fatal("wrong endpoints", desktop.Load(), public.Load())
			}
		})
	}
}

func TestBrowserLogin(t *testing.T) {
	for _, tc := range []string{"standard", "desktop", "locked", "deny", "cancel"} {
		t.Run(tc, func(t *testing.T) {
			var challenge atomic.Value
			var calls atomic.Int32
			srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != tokenPath && r.Header.Get("Authorization") != "Bearer secret" {
					t.Error("missing identity")
					w.WriteHeader(401)
					return
				}
				switch r.URL.Path {
				case tokenPath:
					calls.Add(1)
					digest := sha256.Sum256([]byte(r.PostFormValue("code_verifier")))
					if base64.RawURLEncoding.EncodeToString(digest[:]) != challenge.Load() || r.PostFormValue("client_id") != "burrow" || r.PostFormValue("code") != "approved" {
						t.Error("bad exchange")
					}
					extra := ""
					if tc != "standard" {
						extra = `,"client_login_session_receipt":"receipt"`
					}
					fmt.Fprint(w, `{"access_token":"secret","expires_in":600`+extra+"}")
				case sessionPath:
					if r.Header.Get("X-JMS-Client-Login-Session") != "receipt" {
						t.Error("missing receipt")
					}
					fmt.Fprintf(w, `{"client_login_policy":{"idle_lock_time":5,"max_session_time":120,"reauth_on_exit":true},"client_login_session":{"locked":%t}}`, tc == "locked")
				case "/api/v1/users/profile/":
					fmt.Fprint(w, `{"id":"alice","name":"Alice"}`)
				case "/api/v1/users/profile/permissions/":
					fmt.Fprint(w, `{"workbench_orgs":[{"id":"org","name":"Engineering"}]}`)
				default:
					w.WriteHeader(404)
				}
			}))
			defer srv.Close()
			c, err := New(oauthSource(t, srv.URL), new(net.Dialer).DialContext)
			if err != nil {
				t.Fatal(err)
			}
			c.http.Transport = srv.Client().Transport
			defer c.Close()
			ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
			defer cancel()
			limits, err := c.LoginOAuth(ctx, func(link string) {
				target, e := url.Parse(link)
				if e != nil {
					t.Fatal(e)
				}
				q := target.Query()
				if target.Path != authorizePath || q.Get("code_challenge_method") != "S256" {
					t.Fatal("wrong flow")
				}
				challenge.Store(q.Get("code_challenge"))
				if tc == "cancel" {
					cancel()
					return
				}
				invoke := func(query string, want int) {
					client := &http.Client{Timeout: time.Second}
					resp, e := client.Get(q.Get("redirect_uri") + query)
					if e != nil {
						t.Fatal(e)
					}
					defer resp.Body.Close()
					if resp.StatusCode != want {
						t.Errorf("got %d want %d", resp.StatusCode, want)
					}
				}
				invoke("?state=wrong&code=bad", 400)
				callback := "?state=" + q.Get("state") + "&code=approved"
				if tc == "deny" {
					callback += "&error=denied"
				}
				invoke(callback, 200)
				invoke(callback, 410)
			})
			switch tc {
			case "deny", "cancel":
				if err == nil || calls.Load() != 0 {
					t.Fatal("exchanged without callback")
				}
			case "locked":
				if !LoginRequired(err) || c.Identity().ID != "" {
					t.Fatalf("accepted locked login: %v", err)
				}
			default:
				if err != nil || calls.Load() != 1 || c.Identity().ID != "alice" || len(c.Identity().Organizations) != 1 {
					t.Fatal(err)
				}
				if tc == "desktop" && limits.Idle != 5*time.Minute {
					t.Fatal(limits)
				}
			}
		})
	}
}
