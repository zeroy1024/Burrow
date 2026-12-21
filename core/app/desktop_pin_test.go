package app

import (
	"context"
	"strings"
	"testing"

	"github.com/zeroy1024/Burrow/core/domain/errcode"
	"github.com/zeroy1024/Burrow/core/internal/service/conn"
)

type certificatePrompt struct {
	conn.Prompter
	decision     HostKeyDecision
	request      conn.HostKeyPromptRequest
	beforeAnswer func()
}

func (p *certificatePrompt) PromptHostKey(_ context.Context, req conn.HostKeyPromptRequest) (HostKeyDecision, error) {
	p.request = req
	if p.beforeAnswer != nil {
		p.beforeAnswer()
	}
	return p.decision, nil
}

func TestDesktopCertificateChoice(t *testing.T) {
	for _, protocol := range []string{"rdp", "vnc"} {
		t.Run(protocol, func(t *testing.T) {
			ctx, dir := t.Context(), t.TempDir()
			p := &certificatePrompt{}
			a := New(Capabilities{DataDir: dir, Prompter: p}, DesktopProfile())
			t.Cleanup(func() { _ = a.Close() })
			if err := a.Boot(ctx); err != nil {
				t.Fatal(err)
			}
			in := NewSiteInput(ScopeSSH)
			in.ChangeProtocol(protocol)
			in.Host, in.Group, in.User, in.CreateGroup = "desktop.test", "Lab", "operator", true
			if protocol == "vnc" {
				in.VNC.Security = "x509-vnc"
			}
			site, err := a.SaveSite(ctx, in, nil)
			if err != nil {
				t.Fatal(err)
			}
			ep := site.Endpoint
			pin := strings.Repeat("ab", 32)
			verify := func(draft *string) error { return a.verifyDesktopCertificate(ctx, ep, ep.Host, pin, draft) }
			if err := verify(nil); err == nil {
				t.Fatal("cancel accepted")
			}
			p.decision.Trusted = true
			if err := verify(nil); err != nil || !p.request.CanSaveCertificate || p.request.CertificateDraft {
				t.Fatal("single trust", err)
			}
			p.decision.SaveCertificate = true
			var draft string
			if err := verify(&draft); err != nil || draft != pin || !p.request.CertificateDraft {
				t.Fatal("draft trust", err)
			}
			rec, _ := a.Host(ep.ID)
			if rec.Endpoint.Display().CertificateSHA256 != "" {
				t.Fatal("draft or single trust persisted")
			}
			tmp := ep
			tmp.ID = "temporary"
			if err := a.verifyDesktopCertificate(ctx, tmp, tmp.Host, pin, nil); err == nil || p.request.CanSaveCertificate {
				t.Fatal("temporary pin accepted")
			}
			if err := verify(nil); err != nil {
				t.Fatal(err)
			}
			if err := a.verifyDesktopCertificate(ctx, ep, ep.Host, strings.Repeat("cd", 32), nil); !errcode.IsCode(err, "desktopCertificateChanged") {
				t.Fatal("stale tab bypassed pin", err)
			}
			if err := a.Close(); err != nil {
				t.Fatal(err)
			}
			reopened := remoteCore(t, dir)
			rec, ok := reopened.Host(ep.ID)
			if !ok || rec.Endpoint.Display().CertificateSHA256 != pin {
				t.Fatal("pin missing after restart")
			}
		})
	}
}

func TestDesktopPinTargetChanged(t *testing.T) {
	p := &certificatePrompt{decision: HostKeyDecision{Trusted: true, SaveCertificate: true}}
	a := New(Capabilities{DataDir: t.TempDir(), Prompter: p}, DesktopProfile())
	t.Cleanup(func() { _ = a.Close() })
	if err := a.Boot(t.Context()); err != nil {
		t.Fatal(err)
	}
	in := NewSiteInput(ScopeSSH)
	in.ChangeProtocol("rdp")
	in.Host, in.Group, in.User, in.CreateGroup = "desktop.test", "Lab", "operator", true
	site, err := a.SaveSite(t.Context(), in, nil)
	if err != nil {
		t.Fatal(err)
	}
	p.beforeAnswer = func() {
		edit := EditSiteInput(site.HostRecord, a.CatalogSnapshot().Groups)
		edit.Host = "other.test"
		if _, err := a.SaveSite(t.Context(), edit, nil); err != nil {
			t.Fatal(err)
		}
	}
	err = a.verifyDesktopCertificate(t.Context(), site.Endpoint, in.Host, strings.Repeat("ab", 32), nil)
	rec, _ := a.Host(site.ID)
	if !errcode.IsCode(err, "desktopPinTargetChanged") || rec.Endpoint.Host != "other.test" || rec.Endpoint.Display().CertificateSHA256 != "" {
		t.Fatal("stale pin applied", err)
	}
}
