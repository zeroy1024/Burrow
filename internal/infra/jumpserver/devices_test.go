package jumpserver

import (
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/zeroy1024/Burrow/internal/domain/asset"
)

func TestTreeDeviceBatchIsScopedAndOptional(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != assetsPath || r.Header.Get("X-JMS-ORG") != "org" {
			t.Error("wrong endpoint or organization")
		}
		switch r.URL.Query().Get("id__in") {
		case "one,two":
			fmt.Fprint(w, `{"results":[{"id":"two","org_id":"other","category":"host","platform":"Linux"},{"id":"one","org_id":"org","category":{"value":"host"},"type":"unix","platform":{"id":2,"name":"macOS"}},{"id":"extra","org_id":"org","category":"device"}]}`)
		case "unavailable":
			w.WriteHeader(http.StatusNotFound)
		case "expired":
			w.WriteHeader(http.StatusUnauthorized)
		default:
			t.Error("expected a batch of requested IDs")
		}
	}))
	defer srv.Close()
	c, err := New(testSource(t, srv.URL), new(net.Dialer).DialContext)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	c.http.Transport = srv.Client().Transport
	c.token, c.expires = "private", time.Now().Add(time.Hour)
	items := []asset.Item{{ID: "one", Device: asset.Device{IconSkin: "macos"}}, {ID: "two", Device: asset.Device{IconSkin: "switch"}}}
	if err = c.enrichTreeDevices(t.Context(), "org", items); err != nil {
		t.Fatal(err)
	}
	if items[0].Device != (asset.Device{Category: "host", Type: "unix", Platform: "macOS", IconSkin: "macos"}) || items[1].Device != (asset.Device{IconSkin: "switch"}) {
		t.Fatal(items)
	}
	items[1].ID = "unavailable"
	if err = c.enrichTreeDevices(t.Context(), "org", items[1:]); err != nil || items[1].Device.IconSkin != "switch" {
		t.Fatal("optional lookup lost tree hints", err)
	}
	items[1].ID = "expired"
	if err = c.enrichTreeDevices(t.Context(), "org", items[1:]); !LoginRequired(err) {
		t.Fatal("expired login ignored", err)
	}
}
