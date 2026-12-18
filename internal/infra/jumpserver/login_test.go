package jumpserver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/zeroy1024/Burrow/internal/domain/asset"
)

func TestPasswordLogin(t *testing.T) {
	for _, tc := range []string{"plain", "otp", "email", "sms", "wrong", "redirect", "expired", "mismatch", "unsupported", "cancel", "review", "deny"} {
		t.Run(tc, func(t *testing.T) {
			var submitted, verified, closed, sent atomic.Int32
			var consent atomic.Bool
			srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.RawQuery != "" {
					t.Error("unexpected query")
				}
				switch r.URL.Path {
				case loginPath:
					var body map[string]string
					if r.Method != "POST" || json.NewDecoder(r.Body).Decode(&body) != nil || r.Header.Get("Authorization") != "" {
						t.Error("invalid password request")
					}
					if submitted.Add(1) == 1 {
						if body["username"] != "qa" || body["password"] != "private input" {
							t.Error("missing credentials")
						}
						http.SetCookie(w, &http.Cookie{Name: "sessionid", Value: "pending", Path: "/", Secure: true})
						switch tc {
						case "wrong":
							http.Error(w, "private input", 400)
							return
						case "redirect":
							http.Redirect(w, r, "/other", 307)
							return
						case "otp":
							fmt.Fprint(w, `{"error":"mfa_required","data":{"choices":["otp"],"url":"https://other.invalid/"}}`)
							return
						case "email", "sms":
							fmt.Fprintf(w, `{"error":"mfa_required","data":{"choices":[%q]}}`, tc)
							return
						case "unsupported":
							fmt.Fprint(w, `{"error":"mfa_required","data":{"choices":["face"]}}`)
							return
						case "review", "cancel", "deny":
							fmt.Fprint(w, `{"error":"login_confirm_wait"}`)
							return
						}
					} else if len(body) != 0 || verified.Load() != 1 {
						t.Error("credentials replayed or challenge skipped")
					}
					expiry := time.Now().Add(time.Hour)
					if tc == "expired" {
						expiry = time.Now().Add(-time.Hour)
					}
					fmt.Fprintf(w, `{"keyword":"Bearer","token":"access","date_expired":%q,"user":{"id":"me"}}`, expiry.Format(time.RFC3339))
				case "/api/v1/authentication/mfa/send-code/":
					var data map[string]string
					if !consent.Load() || sent.Add(1) != 1 || json.NewDecoder(r.Body).Decode(&data) != nil || data["type"] != tc {
						t.Error("unexpected or unapproved send")
					}
					w.WriteHeader(201)
				case verifyPath, reviewPath:
					cookie, err := r.Cookie("sessionid")
					if err != nil || cookie.Value != "pending" {
						t.Error("lost challenge cookie")
					}
					if r.Method == "DELETE" {
						closed.Add(1)
						return
					}
					if tc == "deny" {
						fmt.Fprint(w, `{"error":"login_confirm_error"}`)
						return
					}
					if tc == "otp" || tc == "sms" || tc == "email" {
						var body map[string]string
						if json.NewDecoder(r.Body).Decode(&body) != nil || body["code"] != "123456" || body["type"] != tc {
							t.Error("OTP missing")
						}
					}
					verified.Add(1)
					fmt.Fprint(w, `{"msg":"ok"}`)
				case "/api/v1/users/profile/", "/api/v1/users/profile/permissions/":
					if r.Header.Get("Cookie") != "" || r.Header.Get("Authorization") != "Bearer access" {
						t.Error("unexpected profile credentials")
					}
					id := "me"
					if tc == "mismatch" {
						id = "other"
					}
					fmt.Fprintf(w, `{"id":%q,"workbench_orgs":[{"id":"org"}]}`, id)
				default:
					t.Error("unexpected request")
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
			err = c.Login(t.Context(), "private input", func(ctx context.Context, r asset.Challenge) (string, error) {
				if tc == "cancel" {
					return "", context.Canceled
				}
				if r.Step == "review" {
					return "", nil
				}
				if r.Step == "method" {
					if len(r.Methods) != 1 || !r.Methods[0].Send {
						t.Error("unexpected consent prompt")
					}
					consent.Store(true)
					return tc, nil
				}
				if r.Method != tc || (tc != "otp" && sent.Load() != 1) {
					t.Error("unexpected method")
				}
				return "123456", nil
			})
			success := tc == "plain" || tc == "otp" || tc == "email" || tc == "sms" || tc == "review"
			if success != (err == nil) || err != nil && strings.Contains(err.Error(), "private input") {
				t.Fatal("unexpected login outcome")
			}
			if success {
				if _, err := c.CheckLogin(t.Context()); err != nil || c.Identity().ID != "me" {
					t.Fatal("invalid identity")
				}
			} else if c.token != "" || c.Identity().ID != "" {
				t.Error("failed login published credentials")
			}
			if tc == "cancel" && (!errors.Is(err, context.Canceled) || closed.Load() != 1) {
				t.Error("pending login was not canceled")
			}
		})
	}
}
