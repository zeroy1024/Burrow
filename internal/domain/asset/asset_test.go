package asset

import (
	"strings"
	"testing"
)

func TestSourceValidation(t *testing.T) {
	s := Source{ID: "src", Site: "https://site.test/jms/", Username: "user@example.org", Name: "Example"}
	if err := s.Validate(); err != nil {
		t.Fatal(err)
	}
	for _, site := range []string{"https://[::1]:8443/", "https://example.org", "https://example.org:443/proxy"} {
		v := s
		v.Site = site
		v.Connector = site
		if v.Validate() != nil {
			t.Fatal("valid source rejected", site)
		}
	}
	for _, site := range []string{"", "http://site.test", "https://site.test:0", "https://site.test:65536", "https://site.test:", "https://user@site.test", "https://site.test/p?auth=test", "https://site.test/#key", "https://site.test/a/../b", "https://site.test/a//b", "https://site.test/%2e%2e", "https://site.test/%0A", "https://example.org/path%20name", "https://site.test\\evil", "https://site.test/%5c"} {
		v := s
		v.Site = site
		if v.Validate() == nil {
			t.Error("accepted invalid site", site)
		}
		if site != "" {
			v = s
			v.Connector = site
			if v.Validate() == nil {
				t.Error("accepted invalid connector", site)
			}
		}
	}
	for _, change := range []func(*Source){func(v *Source) { v.ID = "" }, func(v *Source) { v.Username = "x\ny" }, func(v *Source) { v.Gateway = "bad/path" }, func(v *Source) { v.Name = " " }, func(v *Source) { v.Name = "A\rB" }} {
		v := s
		change(&v)
		if v.Validate() == nil {
			t.Error("accepted invalid source")
		}
	}
}

func TestManagedRefRequiresExplicitAuthority(t *testing.T) {
	for _, bad := range []string{"", ".", "..", "/other", "@INPUT", "?token=test", "one\ntwo", strings.Repeat("a", 257)} {
		if ValidID(bad) {
			t.Fatal("accepted invalid reference")
		}
	}
	ref := Ref{SourceID: "company", IdentityID: "identity", OrgID: "org", AssetID: "asset", AccountID: "account"}
	for _, proto := range []string{"ssh", "rdp", "vnc", "sftp", "ftp", "http", "rdp/ssh", "", "database"} {
		ref.Protocol = proto
		if (ref.Validate() == nil) != (proto == "ssh" || proto == "rdp" || proto == "vnc") {
			t.Fatal(proto)
		}
	}
	ref.Protocol = "rdp"
	for _, key := range []*string{&ref.SourceID, &ref.IdentityID, &ref.OrgID, &ref.AssetID, &ref.AccountID} {
		previous := *key
		*key = ""
		if ref.Validate() == nil {
			t.Fatal("allowed unbound managed leaf")
		}
		*key = previous
	}
}

func TestSourceAuthenticationIsolation(t *testing.T) {
	s := Source{ID: "src", Site: "https://site.test/jms/", ClientID: "burrow", Name: "Example", CallbackPort: 14876, HTTPSCallback: true}
	if s.Validate() != nil || !s.OAuth() || s.RedirectURI() != "https://site.test/jms/burrow/auth/callback" {
		t.Fatal("invalid OAuth registration")
	}
	s.HTTPSCallback = false
	if s.RedirectURI() != "http://127.0.0.1:14876/auth/callback" {
		t.Fatal("invalid loopback redirect")
	}
	for _, port := range []int{-1, 0, 22, 1023, 65536} {
		bad := s
		bad.CallbackPort = port
		if bad.Validate() == nil {
			t.Fatal("invalid port accepted", port)
		}
	}
	for _, change := range []func(*Source){
		func(s *Source) { s.Username = "other" },
		func(s *Source) { s.PasswordSaved = true },
		func(s *Source) { s.ClientID = "" },
		func(s *Source) { s.ClientID = ".." },
		func(s *Source) { s.ClientID = ""; s.CallbackPort = 0; s.HTTPSCallback = true },
	} {
		bad := s
		change(&bad)
		if bad.Validate() == nil {
			t.Fatal("ambiguous authentication accepted")
		}
	}
}
