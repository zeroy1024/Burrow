//go:build jumpserverintegration

package jumpserver

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"io"
	"net"
	"net/http"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/zeroy1024/Burrow/core/domain/asset"
	"github.com/zeroy1024/Burrow/core/domain/remote"
	"github.com/zeroy1024/Burrow/core/internal/infra/koko"
	"github.com/zeroy1024/Burrow/core/internal/infra/lion"
	fixture "github.com/zeroy1024/Burrow/core/testkit/jumpserver"
)

type site struct {
	*fixture.Site
	client *Client
}

func setupSite(t *testing.T) *site {
	t.Helper()
	s := &site{Site: fixture.Start(t)}
	src := s.Source
	src.ID = "corp"
	var err error
	s.client, err = New(src, new(net.Dialer).DialContext)
	if err != nil {
		t.Fatal(err)
	}
	s.client.http.Transport.(*http.Transport).TLSClientConfig = s.Server.Client().Transport.(*http.Transport).TLSClientConfig.Clone()
	t.Cleanup(s.client.Close)
	return s
}

func (s *site) login(t *testing.T, ctx context.Context) {
	t.Helper()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	err := s.client.Login(ctx, s.Password, nil)
	if err != nil {
		t.Fatal("login", err)
	}
}

func TestRealJumpServer(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Minute)
	defer cancel()
	if asset.JumpServerOAuth {
		t.Run("independent-oauth", func(t *testing.T) {
			site := fixture.StartOAuth(t)
			src := site.Source
			src.ID = "independent"
			client, err := New(src, new(net.Dialer).DialContext)
			if err != nil {
				t.Fatal(err)
			}
			defer client.Close()
			client.http.Transport = site.Server.Client().Transport
			ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
			defer cancel()
			if _, err = client.LoginOAuth(ctx, site.Browser(t, ctx, cancel)); err != nil {
				t.Fatal(err)
			}
			page, err := client.List(ctx, client.Identity().Organizations[0].ID, "burrow-", 0)
			if err != nil || len(page.Items) != 3 {
				t.Fatal("OAuth asset list", err, len(page.Items))
			}
			if err = client.Revoke(ctx, false); err != nil {
				t.Fatal(err)
			}
			if _, err = client.CheckLogin(ctx); err == nil {
				t.Fatal("revoked OAuth token accepted")
			}
		})
	}
	s := setupSite(t)
	s.login(t, ctx)
	identity := s.client.Identity()
	t.Logf("authorized organizations: %v", identity.Organizations)
	org := "00000000-0000-0000-0000-000000000002"
	if !s.client.allowsOrg(org) {
		t.Fatal("default organization not authorized")
	}
	all, err := s.client.List(ctx, identity.Organizations[0].ID, "burrow-", 0)
	if err != nil || len(all.Items) != 3 {
		t.Fatal("all organizations", err, len(all.Items))
	}
	for _, item := range all.Items {
		if item.OrgID != org {
			t.Fatal("lost asset organization")
		}
		if item.Name == "burrow-rdp" && item.Device.Type != "windows" {
			t.Fatalf("missing Windows list icon: %q", item.Device.Type)
		}
	}
	expected := map[string]asset.Device{
		"demo-mac":    {Category: "host", Type: "unix", Platform: "macOS", IconSkin: "macos"},
		"demo-switch": {Category: "device", Type: "cisco", Platform: "Cisco", IconSkin: "switch"},
		"demo-mysql":  {Category: "database", Type: "mysql", Platform: "MySQL"},
	}
	examples, err := s.client.List(ctx, org, "demo-", 0)
	if err != nil || len(examples.Items) != len(expected) {
		t.Fatal("classified assets", len(examples.Items), err)
	}
	for _, item := range examples.Items {
		want, ok := expected[item.Name]
		if !ok || item.Device.Category != want.Category || item.Device.Type != want.Type || item.Device.Platform != want.Platform {
			t.Fatalf("wrong list metadata for %s: %+v", item.Name, item.Device)
		}
	}
	page, err := s.client.List(ctx, org, "burrow-", 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Items) != 3 || page.Total != 3 {
		t.Fatal("unexpected authorized assets", len(page.Items), page.Total)
	}
	nodes, err := s.client.Browse(ctx, org, asset.Query{Directory: asset.Nodes})
	if err != nil {
		t.Fatal("nodes", err)
	}
	found := false
	for _, node := range nodes.Nodes {
		if node.Key == "favorite" || node.Key == "ungrouped" {
			continue
		}
		direct, err := s.client.Browse(ctx, node.OrgID, asset.Query{Directory: asset.Nodes, NodeID: node.ID, NodeKey: node.Key})
		if err != nil {
			t.Fatal("direct membership", err)
		}
		if node.Name == "Burrow fixtures" {
			if len(direct.Items) != 1 || direct.Items[0].Name != "burrow-vnc" || direct.Items[0].OrgID != node.OrgID {
				t.Fatal("incorrect direct child membership")
			}
		} else {
			for _, item := range direct.Items {
				if want, ok := expected[item.Name]; ok {
					if item.Device.Category != want.Category || item.Device.Type != want.Type || item.Device.Platform != want.Platform || want.IconSkin != "" && item.Device.IconSkin != want.IconSkin {
						t.Fatalf("wrong tree metadata for %s: %+v", item.Name, item.Device)
					}
					delete(expected, item.Name)
				}
				if item.Name == "burrow-rdp" && item.Device.Type != "windows" {
					t.Fatalf("missing Windows tree icon: %q", item.Device.Type)
				}
				if item.Name == "burrow-vnc" {
					t.Fatal("child asset appeared in ancestor")
				}
			}
		}

		if node.Name == "Burrow fixtures" || strings.HasSuffix(node.Path, "Burrow fixtures") {
			found = true
			group, err := s.client.Browse(ctx, node.OrgID, asset.Query{Directory: asset.Nodes, NodeID: node.ID})
			if err != nil || group.Total != 1 || len(group.Items) != 1 || group.Items[0].Name != "burrow-vnc" {
				t.Fatal("node selection", group.Total, err)
			}
		}
	}
	if len(expected) > 0 {
		t.Fatal("missing classified nodes", expected)
	}
	t.Log("verified macOS, Cisco and MySQL in authorized list and node tree")
	if !found {
		t.Fatal("missing authorized folder", len(nodes.Nodes))
	}
	fav, err := s.client.Browse(ctx, org, asset.Query{Directory: asset.Favorites})
	if err != nil || fav.Total != 1 || len(fav.Items) != 1 || fav.Items[0].Name != "burrow-rdp" {
		t.Fatal("favorites", fav.Total, err)
	}
	t.Log("authorized node and favorites verified")
	choices := map[string]asset.Choice{}
	for _, item := range page.Items {
		if item.Name == "burrow-ungranted" {
			t.Fatal("unauthorized asset")
		}
		list, err := s.client.Choices(ctx, org, item.ID)
		if err != nil {
			t.Fatal(item.Name, err)
		}
		if len(list) != 1 {
			t.Fatal(item.Name, "unexpected choices", len(list))
		}
		choices[list[0].Ref.Protocol] = list[0]
	}
	for _, proto := range []string{"ssh", "rdp", "vnc"} {
		selection := choices[proto]
		if selection.Ref.Protocol != proto {
			t.Fatal(fmt.Sprintf("no %s choice", proto))
		}
		t.Run(proto, func(t *testing.T) {
			parent, cancel := context.WithTimeout(ctx, 55*time.Second)
			defer cancel()
			w, h := 1024, 768
			if proto == "ssh" {
				w, h = 100, 40
			}
			var ws *websocket.Conn
			var resolved asset.Choice
			var err error
			if proto == "ssh" {
				ws, resolved = s.testReview(t, parent, selection.Ref, w, h)
			} else {
				ws, resolved, err = s.client.Connect(parent, selection.Ref, w, h, nil)
			}
			if err != nil {
				t.Fatal("token and ticket", err)
			}
			defer ws.CloseNow()
			if resolved.Ref != selection.Ref {
				t.Fatal("target changed")
			}
			if proto == "ssh" {
				stream, err := koko.Open(parent, ws, w, h, nil)
				if err != nil {
					t.Fatal("Koko terminal", err)
				}
				defer stream.Close()
				if err := stream.Resize(111, 32); err != nil {
					t.Fatal(err)
				}
				if _, err := io.WriteString(stream, "printf 'burrow-%s\\n' terminal-ok\r"); err != nil {
					t.Fatal(err)
				}
				var got bytes.Buffer
				b := make([]byte, 4096)
				for got.Len() < 256<<10 {
					n, err := stream.Read(b)
					got.Write(b[:n])
					if bytes.Contains(got.Bytes(), []byte("burrow-terminal-ok")) {
						t.Log("Koko shell returned expected output")
						checkClipboardGrant(t, stream.Policy())
						exit := make(chan error, 1)
						go func() { _, _ = io.Copy(io.Discard, stream); exit <- stream.Wait() }()
						s.testControl(t, proto, stream.Policy(), exit)
						return
					}
					if err != nil {
						t.Fatal("terminal output", got.Len(), err)
					}
				}
				t.Fatal("terminal reply not found")
			}
			policy := remote.NewPolicy(nil)
			peer, err := lion.Open(parent, ws, proto, policy, nil)
			if err != nil {
				t.Fatal("Lion", err)
			}
			defer peer.Close()
			wake := make(chan struct{}, 1)
			d := remote.NewDisplay(func() {
				select {
				case wake <- struct{}{}:
				default:
				}
			})
			exit := make(chan error, 1)
			go func() { exit <- peer.Receive(parent, d) }()
			var size image.Point
			for size.X == 0 {
				select {
				case <-wake:
					d.Present(func(img *image.RGBA) { size = img.Rect.Size() })
				case err := <-exit:
					t.Fatal("Lion reader", err)
				case <-parent.Done():
					t.Fatal("no display")
				}
			}
			t.Log("Lion frame", size)
			if size != image.Pt(1024, 768) {
				t.Fatal("unexpected managed resolution", size)
			}
			checkClipboardGrant(t, policy)
			s.testDesktop(t, parent, proto, peer, d, wake, exit)
			s.testControl(t, proto, policy, exit)
		})
	}
	if t.Failed() {
		return
	}
	if string(s.Django(t, "revoke.py")) != "1" {
		t.Fatal("revoke failed")
	}
	for _, proto := range []string{"ssh", "rdp", "vnc"} {
		socket, _, err := s.client.Connect(ctx, choices[proto].Ref, 1024, 768, nil)
		if socket != nil {
			socket.CloseNow()
			t.Fatal("reopened a revoked asset", proto)
		}
		if !errors.Is(err, ErrAssetUnavailable) {
			t.Fatal("expected revoked grant with login intact", err)
		}
	}
	// v5.2.1 caches permission IDs for 15s. The detail requests above
	// must be denied immediately. Only the directory may lag behind.
	for limit := time.Now().Add(20 * time.Second); ; {
		page, err = s.client.List(ctx, org, "burrow-", 0)
		if err != nil {
			t.Fatal(err)
		}
		if page.Total == 0 && len(page.Items) == 0 {
			break
		}
		if time.Now().After(limit) {
			t.Fatal("revoked assets still listed", page.Total)
		}
		time.Sleep(time.Second)
	}
	t.Log("revoked asset grants prevent new connections")
	for limit := time.Now().Add(20 * time.Second); ; {
		var report map[string]int
		if err := json.Unmarshal(s.Django(t, "audit.py"), &report); err != nil {
			t.Fatal(err)
		}
		if report["ssh"] > 0 && report["rdp"] > 0 && report["vnc"] > 0 {
			t.Log("finished, replay bytes", report)
			break
		}
		if time.Now().After(limit) {
			t.Fatal("missing replays", report)
		}
		time.Sleep(time.Second)
	}
	// Exercise a fresh password login with an enrolled authenticator, independently of asset MFA.
	second, err := New(s.client.source, new(net.Dialer).DialContext)
	if err != nil {
		t.Fatal(err)
	}
	defer second.Close()
	second.http.Transport.(*http.Transport).TLSClientConfig = s.Server.Client().Transport.(*http.Transport).TLSClientConfig.Clone()
	otp := string(s.Django(t, "enroll.py"))
	prompted := false
	err = second.Login(ctx, s.Password, func(_ context.Context, q asset.Challenge) (string, error) {
		if q.Step != "mfa" || q.Method != "otp" || prompted {
			return "", errors.New("unexpected login challenge")
		}
		prompted = true
		return otp, nil
	})
	if err != nil || !prompted || second.Identity().ID != identity.ID {
		t.Fatal("password and OTP login", err)
	}
	t.Log("verified password and OTP login")

}

func checkClipboardGrant(t *testing.T, p *remote.Policy) {
	t.Helper()
	if p.AllowsClipboard(true, "sample") || p.AllowsClipboard(false, "sample") {
		t.Fatal("clipboard enabled before opt-in")
	}
	p.EnableClipboard(true)
	if !p.AllowsClipboard(true, "sample") || !p.AllowsClipboard(false, "sample") {
		t.Fatal("clipboard does not reflect explicit copy and paste grants")
	}
}

func (s *site) testControl(t *testing.T, proto string, p *remote.Policy, exit <-chan error) {
	t.Helper()
	for _, action := range []string{"lock_session", "unlock_session", "kill_session"} {
		if string(s.Django(t, "site_task.py", "TEST_CONTROL="+action, "TEST_PROTOCOL="+proto)) != "1" {
			t.Fatal("task refused", action)
		}
		timer := time.NewTimer(12 * time.Second)
		for {
			select {
			case <-timer.C:
				t.Fatalf("%s did not reach %s", action, proto)
			case <-exit:
				timer.Stop()
				if action != "kill_session" {
					t.Fatal("early exit", action)
				}
				t.Log("server terminated", proto)
				return
			case <-time.After(20 * time.Millisecond):
			}
			if action != "kill_session" && p.State().Paused == (action == "lock_session") {
				break
			}
		}
		timer.Stop()
		want := action == "unlock_session"
		if p.AllowsClipboard(true, "sample") != want || p.AllowsClipboard(false, "sample") != want {
			t.Fatal("clipboard active state differs from control", action)
		}
		t.Log("control verified", action)
	}
}

func (s *site) testDesktop(t *testing.T, ctx context.Context, proto string, peer *lion.Client, d *remote.Display, wake chan struct{}, exit <-chan error) {
	t.Helper()
	display := "DISPLAY=:1"
	if proto == "rdp" {
		display = "DISPLAY=:10"
	}
	command := func(script string) {
		t.Helper()
		cmd := exec.CommandContext(ctx, "docker", "exec", "-u", "desktop", "-e", display, s.Project+"-"+proto+"-1", "sh", "-c", script)
		if err := cmd.Run(); err != nil {
			t.Fatal("fixture desktop check failed", err)
		}
	}
	command(`for i in $(seq 1 100);do if xprop -root _NET_SUPPORTING_WM_CHECK 2>/dev/null |grep -q 'window id';then exit 0;fi;sleep .1;done;exit 1`)
	for i, col := range []string{"#ff0000", "#00ff00"} {
		command("xsetroot -solid '" + col + "'")
		matched := false
		timer := time.NewTimer(10 * time.Second)
		for !matched {
			select {
			case <-timer.C:
				t.Fatal("no frame delta from asset", i)
			case err := <-exit:
				t.Fatal("Lion reader", err)
			case <-wake:
				d.Present(func(img *image.RGBA) {
					sample := img.RGBAAt(10, 10)
					matched = (i == 0 && sample.R > 240 && sample.G < 15 || i == 1 && sample.G > 240 && sample.R < 15) && sample.B < 15 && sample.A == 255
				})
			}
		}
		timer.Stop()
	}
	if err := peer.Send(ctx, remote.Input{Kind: remote.Pointer, X: 129, Y: 217}); err != nil {
		t.Fatal(err)
	}
	command(`for i in $(seq 1 40); do if xdotool getmouselocation|grep -q "x:129 y:217";then exit 0;fi;sleep .05;done;exit 1`)
	if err := exec.CommandContext(ctx, "docker", "exec", "-d", "-u", "desktop", "-e", display, s.Project+"-"+proto+"-1", "sh", "-c", `exec timeout 12s stdbuf -oL xev -name BurrowJMS -event keyboard >/tmp/jms-inputs`).Run(); err != nil {
		t.Fatal(err)
	}
	command(`for i in $(seq 1 50);do if id=$(xdotool search --name BurrowJMS|head -1) && [ -n "$id" ] && xdotool windowmap "$id" windowfocus "$id" 2>/dev/null && [ "$(xdotool getwindowfocus -f)" = "$id" ];then exit 0;fi;sleep .1;done;exit 1`)
	for _, e := range []remote.Input{{Kind: remote.Key, Keysym: 'p', Down: true}, {Kind: remote.Release}} {
		if err := peer.Send(ctx, e); err != nil {
			t.Fatal(err)
		}
	}
	command(`for i in $(seq 1 50);do if grep -q 'keysym 0x70' /tmp/jms-inputs && grep -q KeyRelease /tmp/jms-inputs;then exit 0;fi;sleep .1;done;exit 1`)
	t.Log("display, pointer and key verified", proto)
	paste, copyText := "sent-to-"+proto, "from-"+proto
	if proto == "rdp" {
		paste += "-测试"
		copyText += "-文本"
	}
	if err := peer.Send(ctx, remote.Input{Kind: remote.Clipboard, Text: paste}); err != nil {
		t.Fatal(err)
	}
	const clip = "python3 /usr/local/bin/clipboard.py"
	command("for i in $(seq 1 35);do if [ \"$(" + clip + " 2>/dev/null)\" = '" + paste + "' ];then exit 0;fi;sleep .1;done;exit 1")
	if err := exec.CommandContext(ctx, "docker", "exec", "-d", "-u", "desktop", "-e", display, s.Project+"-"+proto+"-1", "python3", "/usr/local/bin/clipboard.py", copyText).Run(); err != nil {
		t.Fatal(err)
	}
	timer := time.NewTimer(7 * time.Second)
	defer timer.Stop()
	for d.Clipboard() != copyText {
		select {
		case err := <-exit:
			t.Fatal("Lion reader", err)
		case <-timer.C:
			t.Fatal("missing copy from", proto)
		case <-time.After(20 * time.Millisecond):
		}
	}
	t.Log("bidirectional clipboard verified", proto)
}

func (s *site) testReview(t *testing.T, ctx context.Context, ref asset.Ref, w, h int) (*websocket.Conn, asset.Choice) {
	t.Helper()
	type result struct {
		ws     *websocket.Conn
		choice asset.Choice
		err    error
	}
	for _, decision := range []string{"reject", "cancel", "approve"} {
		var otp string
		if decision == "approve" {
			otp = string(s.Django(t, "enroll.py"))
			if len(otp) != 6 {
				t.Fatal("missing test OTP")
			}
		}
		used := false
		attempt, cancel := context.WithCancel(ctx)
		defer cancel()
		review := make(chan struct{}, 1)
		done := make(chan result, 1)
		prompt := func(ctx context.Context, request asset.Challenge) (string, error) {
			switch request.Step {
			case "reason":
				return "Burrow test " + decision, nil
			case "mfa":
				if request.Method != "otp" || otp == "" || used {
					return "", errors.New("unexpected MFA challenge")
				}
				used = true
				return otp, nil
			case "review":
				if len(request.Reviewers) != 1 || request.Reviewers[0] != "Reviewer" {
					return "", errors.New("wrong reviewers")
				}
				review <- struct{}{}
				return "", nil
			}
			return "", errors.New("unexpected challenge")
		}
		go func() {
			ws, choice, err := s.client.Connect(attempt, ref, w, h, prompt)
			done <- result{ws, choice, err}
		}()
		select {
		case <-ctx.Done():
			t.Fatal("approval did not start")
		case out := <-done:
			if out.ws != nil {
				out.ws.CloseNow()
			}
			t.Fatal("did not wait for review", out.err)
		case <-review:
		}
		if string(s.Django(t, "review.py", "TEST_REVIEW="+decision)) != "1" {
			t.Fatal("missing approval")
		}
		if decision == "cancel" {
			cancel()
		}
		select {
		case <-ctx.Done():
			t.Fatal("review did not finish")
		case out := <-done:
			if decision == "approve" {
				if out.err != nil || out.ws == nil {
					t.Fatal("approved ticket", out.err)
				}
				if !used {
					out.ws.CloseNow()
					t.Fatal("missing OTP challenge")
				}
				t.Log("OTP and approved ticket opened a new tunnel")
				return out.ws, out.choice
			}
			if out.ws != nil {
				out.ws.CloseNow()
				t.Fatal("unapproved tunnel")
			}
			if out.err == nil {
				t.Fatal("no result for refused ticket")
			}
			if decision == "cancel" {
				if !errors.Is(out.err, context.Canceled) {
					t.Fatal("canceled ticket", out.err)
				}
				if string(s.Django(t, "review.py", "TEST_REVIEW=closed")) != "1" {
					t.Fatal("ticket left open")
				}
			}
			t.Log("no tunnel after", decision)
		}
	}
	t.Fatal("missing approval")
	return nil, asset.Choice{}
}
