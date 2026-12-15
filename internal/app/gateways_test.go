package app

import (
	"testing"

	"github.com/zeroy1024/Burrow/internal/domain/errcode"
	"github.com/zeroy1024/Burrow/internal/domain/profile"
)

func TestAuthenticatedSOCKSRequiresUsernameBeforeChangingCredentials(t *testing.T) {
	ctx := t.Context()
	a := New(Capabilities{DataDir: t.TempDir()}, PhoneProfile())
	defer func() { _ = a.Close() }()
	if err := a.Boot(ctx); err != nil {
		t.Fatal(err)
	}
	const original = "sample-value"
	input := GatewayInput{
		Gateway: GatewayRecord{
			Name: "Proxy", Kind: "socks5",
			SOCKS: &profile.SOCKSGateway{Address: "proxy.example", Username: "user"},
		},
		Port: "1080", Authenticate: true, Password: original, PasswordChanged: true,
	}
	saved, err := a.SaveGateway(ctx, input)
	if err != nil {
		t.Fatal(err)
	}
	input.Gateway, input.Password, input.PasswordChanged = saved, "", false
	for _, username := range []string{"", " \t\u3000"} {
		input.Gateway.SOCKS.Username = username
		if _, err := a.SaveGateway(ctx, input); !errcode.IsCode(err, "messageEnterAUsername") {
			t.Fatalf("username %q: got %v, want username error", username, err)
		}
		if password, err := a.catalog.GatewayPassword(ctx, saved.ID); err != nil || password != original {
			t.Fatal("rejected edit changed the saved password")
		}
	}
	input.Authenticate = false
	updated, err := a.SaveGateway(ctx, input)
	if err != nil {
		t.Fatal(err)
	}
	if updated.SOCKS.PasswordSaved || updated.SOCKS.Username != "" {
		t.Fatal("explicitly disabling authentication retained saved credentials")
	}
}
