package remote

import "testing"

func TestClipboardAndInputEpoch(t *testing.T) {
	p := NewPolicy(nil)
	p.SetGrants(Grants{Copy: true, Paste: true, Clipboard: ClipboardPolicy{Paste: Direction{Limit: 2}}})
	if p.AllowsClipboard(true, "a") {
		t.Fatal("clipboard must require local consent")
	}
	p.EnableClipboard(true)
	if !p.AllowsClipboard(true, "测试") || p.AllowsClipboard(true, "测试a") || !p.AllowsClipboard(false, "测试a") {
		t.Fatal("directional limit")
	}
	before := p.State()
	p.Pause(true)
	p.Expire(true)
	p.Pause(false)
	if p.AllowsClipboard(false, "secret") || p.State().Active() {
		t.Fatal("resume cleared expiry")
	}
	p.Expire(false)
	if p.State().Epoch == before.Epoch || !p.State().Active() {
		t.Fatal("queued input could survive pause")
	}
	off := false
	p.SetGrants(Grants{Copy: true, Clipboard: ClipboardPolicy{Copy: Direction{Enabled: &off}}})
	if p.AllowsClipboard(true, "x") || p.AllowsClipboard(false, "x") {
		t.Fatal("policy denial ignored")
	}
	p.Close()
	p.Pause(false)
	if p.State().Active() {
		t.Fatal("closed policy reopened")
	}
}
