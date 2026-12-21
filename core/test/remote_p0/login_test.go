//go:build remote_p0

package remotep0

import (
	"crypto/x509"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/zeroy1024/Burrow/core/domain/asset"
	"github.com/zeroy1024/Burrow/core/internal/infra/jumpserver"
)

var loginRoots sync.Once

// Exercise the production client against a private, process-local TLS fixture.
// Repeated runs share httptest's static loopback certificate.
func TestLogin(t *testing.T) {
	t.Setenv("GODEBUG", os.Getenv("GODEBUG")+",x509usefallbackroots=1")
	for _, tc := range []string{"success", "redirect", "denied"} {
		t.Run(tc, func(t *testing.T) {
			srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/api/v1/authentication/auth/" {
					var credentials map[string]string
					if r.Method != "POST" || r.URL.RawQuery != "" || json.NewDecoder(r.Body).Decode(&credentials) != nil || credentials["username"] != "sample" || credentials["password"] != "test-only" {
						t.Error("unexpected credentials request")
					}
					switch tc {
					case "redirect":
						http.Redirect(w, r, "/other", http.StatusTemporaryRedirect)
					case "denied":
						w.WriteHeader(http.StatusForbidden)
					default:
						fmt.Fprintf(w, `{"user":{"id":"user"},"token":"fixture","keyword":"Bearer","date_expired":%q}`, time.Now().Add(time.Hour).Format(time.RFC3339))
					}
					return
				}
				if r.Header.Get("Authorization") != "Bearer fixture" || r.Method != "GET" {
					t.Error("unexpected authorization")
				}
				switch r.URL.Path {
				case "/api/v1/users/profile/":
					fmt.Fprint(w, `{"id":"user"}`)
				case "/api/v1/users/profile/permissions/":
					fmt.Fprint(w, `{"workbench_orgs":[{"id":"default"}]}`)
				default:
					t.Error("unexpected redirect or path")
					w.WriteHeader(404)
				}
			}))
			defer srv.Close()
			loginRoots.Do(func() { pool := x509.NewCertPool(); pool.AddCert(srv.Certificate()); x509.SetFallbackRoots(pool) })
			client, err := jumpserver.New(asset.Source{ID: "test", Name: "Demo", Username: "sample", Site: srv.URL}, new(net.Dialer).DialContext)
			if err != nil {
				t.Fatal(err)
			}
			defer client.Close()
			err = client.Login(t.Context(), "test-only", nil)
			if (err == nil) != (tc == "success") || (client.Identity().ID == "user") != (tc == "success") {
				t.Fatal("unexpected login outcome", err)
			}
		})
	}
}
