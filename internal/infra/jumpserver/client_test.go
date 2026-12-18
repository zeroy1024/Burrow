package jumpserver

import (
	"context"

	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"

	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/zeroy1024/Burrow/internal/domain/asset"
)

func testSource(t *testing.T, site string) asset.Source {
	t.Helper()
	return asset.Source{ID: "corp", Name: "Corp", Site: site, Username: "qa"}
}

func TestManagedConnection(t *testing.T) {
	for _, tc := range []string{"ssh", "rdp", "vnc", "denied", "untrusted", "redirect", "expired", "wrongIdentity", "mfa", "cancel"} {
		t.Run(tc, func(t *testing.T) {
			proto, method, component, wsPath, sub := "ssh", "web_cli", "koko", "/koko/ws/terminal/", "JMS-KOKO"
			if tc == "vnc" || tc == "rdp" {
				proto, method, component, wsPath, sub = tc, "web_gui", "lion", "/koko/lion/ws/connect/", "guacamole"
			}
			prefix := fmt.Sprintf(`{"id":"grant","asset":{"id":"a"},"user":{"id":"me"},"account":"acct","org_id":"org","protocol":%q,"connect_method":%q,`, proto, method)
			var tickets, grants, canceled atomic.Int32
			srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == wsPath {
					if r.Header.Get("Authorization") != "" || r.URL.Query().Get("ticket") != "opaque" || r.URL.Query().Get("token") != "grant" {
						t.Error("credential scope")
					}
					if proto != "ssh" && (r.URL.Query().Get("TOKEN_ID") != "grant" || r.URL.Query().Get("GUAC_WIDTH") != "800") {
						t.Error("missing display info")
					}
					ws, err := websocket.Accept(w, r, &websocket.AcceptOptions{Subprotocols: []string{sub}})
					if err != nil {
						t.Error(err)
						return
					}
					defer ws.CloseNow()
					_ = ws.Write(r.Context(), websocket.MessageText, []byte("ok"))
					return
				}
				if r.Header.Get("Authorization") != "Bearer private" || r.Header.Get("X-JMS-ORG") != "org" {
					t.Error("wrong auth scope")
					w.WriteHeader(401)
					return
				}
				switch r.URL.Path {
				case assetsPath:
					if r.URL.Query().Get("search") != "中文" {
						t.Error("query")
					}
					fmt.Fprint(w, `{"count":1,"results":[{"id":"a","name":"name","org_id":"org","is_active":true}]}`)
				case assetsPath + "a/":
					fmt.Fprintf(w, `{"id":"a","org_id":"org","name":"server","is_active":true,"permed_protocols":[{"name":%q},{"name":"mysql"}],"permed_accounts":[{"id":"acct","name":"ops","has_secret":true,"actions":[{"value":"connect"}]},{"id":"other","actions":[]}]}`, proto)
				case "/api/v1/terminal/components/connect-methods/":
					fmt.Fprintf(w, `{%q:[{"value":"bad","type":"web","component":"other"},{"value":%q,"type":"web","component":%q}]}`, proto, method, component)
				case grantsPath:
					grants.Add(1)
					var body map[string]any
					if json.NewDecoder(r.Body).Decode(&body) != nil || body["asset"] != "a" || body["connect_method"] != method || body["account"] != "acct" || body["protocol"] != proto {
						t.Error("wrong grant")
					}
					switch tc {
					case "denied":
						fmt.Fprint(w, prefix+`"is_active":false}`)
					case "expired":
						fmt.Fprint(w, prefix+`"is_active":true,"is_expired":true}`)
					case "mfa", "cancel":
						fmt.Fprint(w, prefix+`"acl":{"requirements":{"mfa":"pending"},"mfa_methods":[{"value":"otp"}]}}`)
					case "redirect":
						http.Redirect(w, r, "https://example.invalid/leak", 307)
					default:
						fmt.Fprint(w, prefix+`"is_active":true}`)
					}
				case grantsPath + "grant/acl/":
					body, _ := io.ReadAll(r.Body)
					if strings.Contains(string(body), "cancel") {
						canceled.Add(1)
						return
					}
					if !strings.Contains(string(body), "test-code") {
						t.Error("missing mfa")
					}
					fmt.Fprint(w, prefix+`"is_active":true,"acl":{"requirements":{"mfa":"passed"}}}`)
				case "/api/v1/terminal/endpoints/smart/":
					if tc == "untrusted" {
						fmt.Fprint(w, `{"host":"outside.invalid","port":443}`)
						return
					}
					fmt.Fprint(w, `{"port":0}`)
				case "/koko/api/connect-ticket/":
					tickets.Add(1)
					w.WriteHeader(201)
					fmt.Fprint(w, `{"ticket":"opaque"}`)
				default:
					t.Error("unknown path", r.URL.Path)
					w.WriteHeader(404)
				}
			}))
			defer srv.Close()
			c, err := New(testSource(t, srv.URL), new(net.Dialer).DialContext)
			if err != nil {
				t.Fatal(err)
			}
			defer c.Close()
			c.http.Transport = srv.Client().Transport
			c.token = "private"
			c.expires = time.Now().Add(time.Hour)
			c.identity = asset.Identity{ID: "me", Organizations: []asset.Organization{{ID: "org"}}}
			page, err := c.List(t.Context(), "org", "中文", 0)
			if err != nil || page.Total != 1 || len(page.Items) != 1 {
				t.Fatal(err)
			}
			choices, err := c.Choices(t.Context(), "org", "a")
			if err != nil || len(choices) != 1 {
				t.Fatal(err)
			}
			ref := choices[0].Ref
			if tc == "wrongIdentity" {
				ref.IdentityID = "other"
			}
			ws, _, err := c.Connect(t.Context(), ref, 800, 600, func(_ context.Context, q asset.Challenge) (string, error) {
				if tc == "cancel" {
					return "", context.Canceled
				}
				if q.Step != "mfa" || q.Method != "otp" {
					t.Fatal(q)
				}
				return "test-code", nil
			})
			switch tc {
			case "ssh", "rdp", "vnc", "mfa":
				if err != nil || ws == nil || tickets.Load() != 1 {
					t.Fatal(err)
				}
				defer ws.CloseNow()
				_, buf, e := ws.Read(t.Context())
				if e != nil || string(buf) != "ok" {
					t.Fatal(e)
				}
			default:
				if err == nil || ws != nil || tickets.Load() != 0 || strings.Contains(err.Error(), "private") {
					t.Fatal("opened without authorization", err)
				}
				if tc == "wrongIdentity" && grants.Load() != 0 {
					t.Fatal("wrong identity got a grant")
				}
				if tc == "cancel" && (!errors.Is(err, context.Canceled) || canceled.Load() != 1) {
					t.Fatal("failed to cancel grant")
				}
			}
		})
	}
}

func TestMFAMethodRequiresConsentAndSameTarget(t *testing.T) {
	const head = `{"id":"g","account":"account","org_id":"org","protocol":"rdp","connect_method":"web_gui","asset":{"id":"host"},"user":{"id":"operator"},`
	const pending = `"acl":{"requirements":{"mfa":"pending"},"mfa_methods":[{"value":"email","label":"Email","challenge_required":true},{"value":"otp"}]}}`
	target := candidate{Choice: asset.Choice{Ref: asset.Ref{AssetID: "host", IdentityID: "operator", AccountID: "account", OrgID: "org", Protocol: "rdp"}}, method: "web_gui"}
	for _, tc := range []string{"email", "otp", "cancel", "unknown", "other-asset", "other-user", "other-account", "other-org", "other-step", "removed", "denied"} {
		t.Run(tc, func(t *testing.T) {
			var sends, codes, cancels atomic.Int32
			srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != "POST" || r.Header.Get("X-JMS-ORG") != "org" {
					t.Error("wrong request scope")
				}
				if r.URL.Path == grantsPath {
					fmt.Fprint(w, head+pending)
					return
				}
				var data map[string]any
				if r.URL.Path != grantsPath+"g/acl/" || json.NewDecoder(r.Body).Decode(&data) != nil {
					t.Error("invalid request")
					w.WriteHeader(400)
					return
				}
				if data["cancel"] == true {
					cancels.Add(1)
					w.WriteHeader(204)
					return
				}
				if data["step"] != "mfa" {
					t.Error("wrong step")
				}
				if data["mfa_send"] == true {
					if data["mfa_code"] != nil || data["mfa_type"] != "email" || sends.Add(1) != 1 {
						t.Error("unexpected send")
					}
					reply := head + pending
					switch tc {
					case "other-asset":
						reply = strings.Replace(reply, "host", "new-host", 1)
					case "other-user":
						reply = strings.Replace(reply, "operator", "other", 1)
					case "other-account":
						reply = strings.Replace(reply, `:"account"`, `:"another"`, 1)
					case "other-org":
						reply = strings.Replace(reply, `:"org"`, `:"another"`, 1)
					case "other-step":
						reply = strings.Replace(reply, `"mfa":"pending"`, `"review":"pending"`, 1)
					case "removed":
						reply = strings.Replace(reply, "email", "sms", 1)
					case "denied":
						w.WriteHeader(403)
						return
					}
					fmt.Fprint(w, reply)
					return
				}
				if data["mfa_type"] != tc || data["mfa_code"] != "sample" || codes.Add(1) != 1 {
					t.Error("unexpected MFA response")
				}
				fmt.Fprint(w, head+`"is_active":true,"acl":{"requirements":{"mfa":"passed"}}}`)
			}))
			defer srv.Close()
			c, err := New(testSource(t, srv.URL), new(net.Dialer).DialContext)
			if err != nil {
				t.Fatal(err)
			}
			defer c.Close()
			c.http.Transport = srv.Client().Transport
			id, err := c.authorize(t.Context(), target, func(_ context.Context, r asset.Challenge) (string, error) {
				switch r.Step {
				case "method":
					if sends.Load() != 0 || len(r.Methods) != 2 || !r.Methods[0].Send {
						t.Fatal("premature challenge")
					}
					switch tc {
					case "cancel":
						return "", context.Canceled
					case "unknown", "otp":
						return tc, nil
					}
					return "email", nil
				case "mfa":
					if r.Method != tc {
						t.Error("asked for code after failed send or changed target")
					}
					return "sample", nil
				}
				t.Fatal("unexpected prompt")
				return "", context.Canceled
			})
			wantSends := int32(1)
			if tc == "otp" || tc == "cancel" || tc == "unknown" {
				wantSends = 0
			}
			if sends.Load() != wantSends {
				t.Fatal("sends", sends.Load())
			}
			if tc == "email" || tc == "otp" {
				if err != nil || id != "g" || codes.Load() != 1 || cancels.Load() != 0 {
					t.Fatal("authorization", err)
				}
			} else if err == nil || id != "" || codes.Load() != 0 || cancels.Load() != 1 {
				t.Fatal("unapproved authorization", err)
			}
		})
	}
}
