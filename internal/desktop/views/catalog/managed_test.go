package catalogview

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/zeroy1024/Burrow/internal/app"
	desktophost "github.com/zeroy1024/Burrow/internal/desktop/host"
	"github.com/zeroy1024/Burrow/internal/desktop/locales"
	"github.com/zeroy1024/Burrow/internal/desktop/uikit"
	"github.com/zeroy1024/Burrow/internal/domain/asset"
	"github.com/zeroy1024/Burrow/internal/domain/errcode"
	"github.com/zeroy1024/Burrow/internal/domain/profile"
)

func TestRDPLegacyTLSSwitch(t *testing.T) {
	core := newBootedTestApp(t, nil)
	v := New(Deps{App: core, Host: &stubShellActions{}})
	t.Cleanup(v.Close)
	in := app.NewSiteInput(app.ScopeSSH)
	in.Temporary = true
	in.ChangeProtocol("rdp")
	v.openSiteDraft(in, nil)
	d := &v.state(app.ScopeSSH).draft
	d.advanced = true
	view := ui.NewTester(func(c *ui.Context) {
		uikit.Install(c)
		v.RenderModals(c)
	}, 1024, 1100)
	view.Advance(time.Second)
	label := locales.T("rdpLegacyTLS")
	for _, enabled := range []bool{true, false} {
		sw, ok := view.AccessByRole(ui.RoleSwitch, label)
		if !ok || sw.Offscreen || sw.Checked == enabled {
			t.Fatal("unexpected TLS switch state", sw, view.Texts())
		}
		d.testVisible = true
		view.ClickAt(sw.Bounds.X+sw.Bounds.W/2, sw.Bounds.Y+sw.Bounds.H/2)
		view.Advance(time.Second)
		if d.input().RDP.LegacyTLS != enabled || d.dirty() != enabled || d.hasAdvanced() != enabled || d.testVisible {
			t.Fatal("TLS change did not update the draft or clear the test result")
		}
		if (d.advancedSummary() == label) != enabled || d.rdp.Security != "" {
			t.Fatal("wrong summary or authentication mode")
		}
	}
	d.changeProtocol("VNC")
	view.Frame()
	view.Advance(time.Second)
	if _, ok := view.AccessByRole(ui.RoleSwitch, label); ok {
		t.Fatal("RDP TLS option shown for VNC")
	}
}

func TestOpenRDPSettingsRevealsSwitch(t *testing.T) {
	core := newBootedTestApp(t, nil)
	in := app.NewSiteInput(app.ScopeSSH)
	in.ChangeProtocol("rdp")
	in.Host, in.User, in.Port, in.PortEdited = "legacy.invalid", "user", "3390", true
	in.Group, in.CreateGroup, in.RDP.Domain = "Lab", true, "EXAMPLE"
	in.Password, in.PasswordChanged = "fixture", true
	saved, err := core.SaveSite(t.Context(), in, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, temporary := range []bool{false, true} {
		v := New(Deps{App: core, Host: &stubShellActions{}})
		t.Cleanup(v.Close)
		v.OpenRDPSettings(saved.Endpoint, temporary)
		d := &v.state(app.ScopeSSH).draft
		if d.quickConnect != temporary || d.editing == temporary || d.address != in.Host || d.user != in.User ||
			d.port != in.Port || d.rdp.Domain != in.RDP.Domain || d.password != "" || d.passwordSaved == temporary ||
			d.rdp.LegacyTLS || d.dirty() || !d.advanced {
			t.Fatal("wrong RDP editor, settings, or credential scope", temporary)
		}
		view := ui.NewTester(func(c *ui.Context) { uikit.Install(c); v.RenderModals(c) }, 840, 525)
		view.Frame()
		view.Advance(time.Second)
		view.Frame()
		sw, ok := view.AccessByRole(ui.RoleSwitch, locales.T("rdpLegacyTLS"))
		if !ok || sw.Offscreen || sw.Checked || sw.Bounds.H == 0 {
			t.Fatal("switch not revealed", temporary, sw)
		}
	}
}

func TestRemoteProtocolPickerIsolatesSecretsAndKeepsCustomPort(t *testing.T) {
	core := newBootedTestApp(t, nil)
	v := New(Deps{ExtensionEnabled: func(string) bool { return true }, App: core, Host: &stubShellActions{}})
	t.Cleanup(v.Close)
	v.startHostDraft(app.ScopeSSH)
	d := &v.state(app.ScopeSSH).draft
	view := ui.NewTester(func(c *ui.Context) {
		uikit.Install(c)
		ui.Row(c).Fill().Children(func() { v.RenderSidebar(c, app.ScopeSSH) })
		v.RenderModals(c)
	}, 1024, 720)
	view.Advance(time.Second)
	if d.protocol != "SSH" || d.port != "22" {
		t.Fatal("wrong defaults", d.protocol, d.port)
	}
	for _, want := range []struct{ protocol, port string }{{"RDP", "3389"}, {"VNC", "5900"}, {"SSH", "5912"}} {
		d.password = "unrelated"
		d.passwordSaved = true
		d.credentialSource = &profile.Endpoint{}
		if d.protocol == "SSH" {
			d.auth, d.passphrase, d.keyID = "key", "unrelated", "ssh-only"
		}
		if d.protocol == "VNC" {
			d.port, d.portEdited = "5912", true
		}
		if err := view.Click(want.protocol); err != nil {
			t.Fatal(err, view.Texts())
		}
		view.Advance(time.Second)
		if d.protocol != want.protocol || d.port != want.port || d.auth != "password" {
			t.Fatal("unexpected transition", d.protocol, d.port, d.auth)
		}
		if d.passwordSaved || d.credentialSource != nil || d.password != "" || d.keyID != "" || d.passphrase != "" {
			t.Fatal("credential crossed protocol boundary")
		}
	}
}

func TestSourceEditorAndStaleResults(t *testing.T) {
	core := newBootedTestApp(t, nil)
	v := New(Deps{App: core})
	t.Cleanup(v.Close)
	v.editSource(nil, false)
	view := ui.NewTester(func(c *ui.Context) {
		uikit.Install(c)
		ui.Row(c).Fill().Children(func() { v.RenderSidebar(c, app.ScopeSSH) })
		v.RenderModals(c)
	}, 1024, 720)
	view.Advance(time.Second)
	if v.ActiveModal() != "jumpserver-dialog" {
		t.Fatal("editor not visible")
	}
	source := asset.Source{Site: "https://example.invalid/jms", Name: "Work", Gateway: app.DirectGateway}
	saved, err := core.SaveSource(t.Context(), source)
	if err != nil {
		t.Fatal(err)
	}
	v.LoadSources()
	v.selectSource(saved.ID)
	view.Frame()
	view.Advance(time.Second)
	if len(v.managed.sources) != 1 || v.managed.id == "" {
		t.Fatal("missing source")
	}
	finish := make(chan struct{})
	v.managedTask(false, func(context.Context) (func(), error) {
		<-finish
		return func() { v.managed.identity = "stale" }, nil
	}, nil)
	v.selectSource("")
	close(finish)
	v.Wait()
	if v.managed.identity != "" {
		t.Fatal("stale identity after source switch")
	}
	changed := saved
	changed.Site = "https://elsewhere.invalid"
	if _, err = core.SaveSource(t.Context(), changed); err == nil {
		t.Fatal("redirected existing references")
	}
	if err = core.RemoveSource(t.Context(), saved.ID); err != nil {
		t.Fatal(err)
	}
	v.LoadSources()
	if len(v.managed.sources) != 0 {
		t.Fatal("source retained")
	}
}

func TestRevokedAssetCannotRemoveOtherAccountRows(t *testing.T) {
	ref := asset.Ref{SourceID: "company", IdentityID: "alice", OrgID: "lab", AssetID: "vm"}
	m := managedCatalog{id: "company", identity: "alice", choose: true, choices: []asset.Choice{{Ref: ref}}, page: asset.Page{
		Total: 2, Items: []asset.Item{{ID: "vm", OrgID: "lab"}, {ID: "vm", OrgID: "other"}},
	}}
	v := &View{managed: m}
	stale := ref
	stale.IdentityID = "previous"
	v.ForgetManagedAsset(stale)
	if len(v.managed.page.Items) != 2 || !v.managed.choose {
		t.Fatal("removed a different identity's assets")
	}
	v.ForgetManagedAsset(ref)
	if v.managed.page.Total != 1 || len(v.managed.page.Items) != 1 || v.managed.page.Items[0].OrgID != "other" || v.managed.choose {
		t.Fatal("asset was not forgotten correctly")
	}
}

func TestRDPTLSGuideInDraft(t *testing.T) {
	core := newBootedTestApp(t, nil)
	v := New(Deps{App: core, Host: &stubShellActions{}})
	t.Cleanup(v.Close)
	in := app.NewSiteInput(app.ScopeSSH)
	in.ChangeProtocol("rdp")
	in.Host, in.User, in.Password = "legacy.invalid", "operator", "fixture"
	v.openSiteDraft(in, nil)
	d := &v.state(app.ScopeSSH).draft
	d.password, d.passwordChanged = in.Password, true
	d.advanced = false
	tt := ui.NewTester(func(c *ui.Context) { uikit.Install(c); v.RenderModals(c) }, 840, 525)
	tt.Advance(time.Second)
	for _, jump := range []bool{false, true} {
		d.tlsGuide = desktophost.NewRDPTLSGuide(errcode.New("rdpLegacyTLSRequired"), "legacy.invalid:3389")
		tt.Frame()
		tt.Advance(time.Second)
		if d.advanced {
			t.Fatal("jumped before user choice")
		}
		key := "commonCancel"
		if jump {
			key = "rdpTLSSettings"
		}
		if err := tt.Click(locales.T(key)); err != nil {
			t.Fatal(err, tt.Texts())
		}
		tt.Frame()
		tt.Advance(time.Second)
		tt.Frame()
		tt.Advance(time.Second)
		if d.tlsGuide.Open() || d.advanced != jump || d.rdp.LegacyTLS || d.password != in.Password || v.ActiveModal() != "host-dialog" {
			t.Fatal("unexpected draft after TLS guidance", jump, d.advanced, d.tlsGuide.Open(), v.ActiveModal())
		}
		if jump {
			sw, ok := tt.AccessByRole(ui.RoleSwitch, locales.T("rdpLegacyTLS"))
			if !ok || sw.Offscreen || sw.Checked {
				t.Fatal("switch not revealed", sw)
			}
		}
	}
}

func TestJumpServerModalPosition(t *testing.T) {
	core := newBootedTestApp(t, nil)
	src := &asset.Source{ID: "test", Name: "Test", Site: "https://example.invalid", Username: "sample"}
	for _, tc := range []struct {
		name   string
		source *asset.Source
		login  bool
		height float32
	}{
		{"add", nil, false, 720}, {"edit", src, false, 720}, {"login", src, true, 720}, {"short", nil, false, 520},
	} {
		t.Run(tc.name, func(t *testing.T) {
			v := New(Deps{App: core})
			t.Cleanup(v.Close)
			v.editSource(tc.source, false)
			v.managed.editor.signIn = tc.login
			var panel ui.Rect
			view := ui.NewTester(func(c *ui.Context) {
				uikit.Install(c)
				panel = v.managedModal(c).Bounds()
			}, 1024, int(tc.height))
			view.Frame()
			view.Advance(time.Second)
			view.Frame()
			origin := (tc.height - panel.H) / 2
			checkPosition := func() {
				t.Helper()
				wantY := min(origin, tc.height-24-panel.H)
				if panel.W != v.tokens().Size.Modal || panel.X != (1024-panel.W)/2 || panel.Y < wantY-0.5 || panel.Y > wantY+0.5 {
					t.Fatalf("unexpected panel bounds %+v, expected top %v", panel, wantY)
				}
			}
			checkPosition()
			if tc.login || tc.source == nil {
				box, ok := view.Find(locales.T("jmsSavePassword"))
				info, found := view.AccessByRole(ui.RoleTextField, locales.T("commonPassword"))
				password := info.Bounds
				if !ok || !found || box.X != password.X || box.Y-password.Y-password.H < 7.5 || box.Y-password.Y-password.H > 8.5 {
					t.Fatalf("password %v and checkbox %v misaligned", password, box)
				}
			}
			advanced := locales.T("messageAdvanced")
			if tc.login {
				if _, ok := view.Find(advanced); ok {
					t.Fatal("advanced section visible during login")
				}
				return
			}
			for _, open := range []bool{true, false} {
				if err := view.Click(advanced); err != nil {
					t.Fatal(err)
				}
				for range 20 {
					view.Advance(16 * time.Millisecond)
					checkPosition()
				}
				view.Advance(time.Second)
				view.Frame()
				checkPosition()
				if !open && (panel.Y < origin-0.5 || panel.Y > origin+0.5) {
					t.Fatal("did not return to initial position")
				}
				if _, ok := view.Find(locales.T("jmsConnector")); ok != open {
					t.Fatalf("expected advanced fields visible=%v", open)
				}
			}
		})
	}
}

func TestJumpServerLoginInputs(t *testing.T) {
	core := newBootedTestApp(t, nil)
	host := &catalogFrameHost{pending: make(chan func(), 16)}
	v := New(Deps{App: core, Host: host})
	t.Cleanup(v.Close)
	src := asset.Source{ID: "test", Name: "Test", Site: "https://example.invalid", Username: "sample"}
	v.selectSource(src.ID)
	v.editSource(&src, false)
	v.managed.editor.signIn = true
	v.managed.editor.loginAfterSave = true
	view := ui.NewTester(func(c *ui.Context) {
		uikit.Install(c)
		v.RenderModals(c)
	}, 1024, 720)
	view.Advance(time.Second)
	view.Frame()
	if !view.Focused(locales.T("commonPassword")) {
		t.Fatal("password field not focused")
	}
	view.Type("test-only")
	view.Key(0, ui.KeyEnter)
	view.Frame()
	// The source is not stored, so this stops before any network request.
	if v.managed.editor.password != "" {
		t.Fatal("password retained after submit")
	}
	v.Wait()
	host.drain()
	view.Frame()
	if !v.managed.editor.open || v.managed.editor.signingIn || v.managed.editor.err == nil {
		t.Fatalf("expected modal to stay open with login error, got open=%v signingIn=%v err=%v",
			v.managed.editor.open, v.managed.editor.signingIn, v.managed.editor.err)
	}
	if host.toastCount() != 0 {
		t.Fatalf("modal-initiated login failure should stay in modal, got toast %+v", host.lastToast())
	}
	v.managed.editor.modal.Close()
	view.Frame()
	view.Advance(time.Second)
	view.Frame()
	q := &loginChallenge{Challenge: asset.Challenge{Step: "mfa", Method: "otp"}, open: true, reply: make(chan string, 1)}
	v.managed.challenge = q
	view.Frame()
	view.Advance(time.Second)
	view.Frame()
	view.Type("012345")
	view.Key(0, ui.KeyEnter)
	view.Frame()
	select {
	case code := <-q.reply:
		if code != "012345" || q.value != "" || v.managed.challenge != nil {
			t.Fatal("incorrect OTP submission")
		}
	default:
		t.Fatal("OTP not submitted")
	}
}

func TestJumpServerModalLoginFailureKeepsModalAndAvoidsDuplicateSave(t *testing.T) {
	core := newBootedTestApp(t, nil)
	host := &catalogFrameHost{pending: make(chan func(), 16)}
	v := New(Deps{App: core, Host: host, ExtensionEnabled: func(string) bool { return true }})
	t.Cleanup(v.Close)
	v.editSource(nil, false)
	v.managed.editor.draft.Name = "Self"
	v.managed.editor.draft.Site = "https://example.invalid"
	v.managed.editor.draft.Username = "operator"
	v.managed.editor.password = "wrong-pass"

	sidebar := ui.NewTester(func(c *ui.Context) {
		uikit.Install(c)
		v.BeginFrame(c, app.ScopeSSH)
		uikit.Workspace(c, app.ScopeSSH).Children(func() { v.RenderSidebar(c, app.ScopeSSH) })
	}, 320, 600)
	modal := ui.NewTester(func(c *ui.Context) {
		uikit.Install(c)
		v.RenderModals(c)
	}, 1024, 720)
	modal.Advance(time.Second)
	modal.Frame()

	// Submit "Save and sign in". Extension is disabled in core, so save succeeds and login fails immediately.
	if err := modal.Click(locales.T("jmsSaveLogin")); err != nil {
		t.Fatal(err, modal.Texts())
	}
	v.Wait()
	host.drain()
	v.Wait()
	host.drain()
	modal.Frame()
	sidebar.Advance(time.Second)
	sidebar.Frame()

	e := &v.managed.editor
	if !e.open || e.signingIn || e.err == nil || e.draft.ID == "" {
		t.Fatalf("expected saved source modal to remain open with error: open=%v signingIn=%v err=%v id=%q",
			e.open, e.signingIn, e.err, e.draft.ID)
	}
	errMsg := locales.ErrorText(e.err).String()
	if !modal.HasText(errMsg) {
		t.Fatalf("expected modal footer to display %q, got %v", errMsg, modal.Texts())
	}
	if _, ok := modal.AccessByRole(ui.RoleTextField, locales.T("commonPassword")); !ok {
		t.Fatalf("expected password input to remain visible for retry after failed Add & Sign in")
	}
	if sidebar.HasText(errMsg) {
		t.Fatalf("login error leaked into sidebar: %v", sidebar.Texts())
	}
	if !sidebar.HasText(locales.T("jmsSignedOut")) {
		t.Fatalf("expected sidebar to keep clean signed-out status, got %v", sidebar.Texts())
	}
	if host.toastCount() != 0 {
		t.Fatalf("expected no toast when login modal stayed open, got %+v", host.lastToast())
	}

	// Retry with a different password (without SavePassword) shows "Sign in" and reuses the saved source.
	e.password = "second-pass"
	modal.Frame()
	if err := modal.Click(locales.T("jmsLogin")); err != nil {
		t.Fatal(err, modal.Texts())
	}
	v.Wait()
	host.drain()
	modal.Frame()
	sources, err := core.Sources(t.Context())
	if err != nil || len(sources) != 1 {
		t.Fatalf("expected single source after retry, got %d (err=%v)", len(sources), err)
	}

	// Canceling while a modal login is in flight aborts the request and closes cleanly.
	canceled := make(chan struct{})
	v.startManagedTask(true, true, func(ctx context.Context) (func(), error) {
		<-ctx.Done()
		close(canceled)
		return nil, ctx.Err()
	}, func(err error) {
		t.Errorf("canceled modal login should not report error: %v", err)
	})
	modal.Frame()
	if err := modal.Click(locales.T("commonCancel")); err != nil {
		t.Fatal(err, modal.Texts())
	}
	modal.Advance(time.Second)
	modal.Frame()
	select {
	case <-canceled:
	case <-time.After(time.Second):
		t.Fatal("closing modal did not cancel in-flight login")
	}
	v.Wait()
	host.drain()
	if v.managed.editor.open || v.managed.editor.signingIn || v.managed.loginModal {
		t.Fatalf("modal state not cleared after cancel: open=%v signingIn=%v loginModal=%v",
			v.managed.editor.open, v.managed.editor.signingIn, v.managed.loginModal)
	}

	// Transitioning to an MFA prompt detaches and closes the credentials modal,
	// so a subsequent login failure routes to a Danger Toast instead of sidebar.
	v.openSourceSignIn(sources[0])
	modal.Frame()
	modal.Advance(time.Second)
	modal.Frame()
	v.managed.loginModal = true
	v.managed.editor.signingIn = true
	challengeCtx, cancelChallenge := context.WithCancel(t.Context())
	donePrompt := make(chan struct{})
	go func() {
		defer close(donePrompt)
		_, _ = v.loginPrompt(challengeCtx, asset.Challenge{Step: "mfa", Method: "otp"})
	}()
	// Wait until loginPrompt queues its UI closure.
	fn := <-host.pending
	fn()
	cancelChallenge()
	<-donePrompt
	if v.managed.loginModal || v.managed.editor.signingIn {
		t.Fatal("MFA transition did not detach modal login")
	}
	modal.Frame()
	modal.Advance(time.Second)
	modal.Frame()
	if v.managed.editor.open {
		t.Fatal("credentials modal did not close on MFA transition")
	}
}

func TestJumpServerQuickLoginFailureShowsToastWithSignInAction(t *testing.T) {
	core := newBootedTestApp(t, nil)
	src, err := core.SaveSourceWithPassword(t.Context(), asset.Source{
		Name: "Self", Site: "https://example.invalid", Username: "operator", PasswordSaved: true, Gateway: app.DirectGateway,
	}, "secret")
	if err != nil {
		t.Fatal(err)
	}
	host := &catalogFrameHost{pending: make(chan func(), 16)}
	v := New(Deps{App: core, Host: host, ExtensionEnabled: func(string) bool { return true }})
	t.Cleanup(v.Close)
	v.LoadSources()

	sidebar := ui.NewTester(func(c *ui.Context) {
		uikit.Install(c)
		v.BeginFrame(c, app.ScopeSSH)
		uikit.Workspace(c, app.ScopeSSH).Children(func() { v.RenderSidebar(c, app.ScopeSSH) })
	}, 320, 600)

	// One-click sign-in with saved password fails (jumpserver extension disabled in core).
	v.signInSource(src)
	v.Wait()
	host.drain()
	sidebar.Advance(time.Second)
	sidebar.Frame()

	if host.toastCount() != 1 {
		t.Fatalf("expected 1 danger toast, got %d", host.toastCount())
	}
	toast := host.lastToast()
	if toast.Tone != uikit.ToneDanger {
		t.Fatalf("expected danger toast, got %+v", toast)
	}
	if !strings.Contains(toast.TitleText.String(), "Self") {
		t.Fatalf("expected toast title to name source, got %q", toast.TitleText.String())
	}
	if toast.DetailText.Empty() {
		t.Fatalf("expected non-empty error detail in toast: %+v", toast)
	}
	if toast.ActionText.String() != locales.T("jmsLogin") || toast.OnAction == nil {
		t.Fatalf("expected sign-in action on toast, got action=%q fn=%v", toast.ActionText.String(), toast.OnAction != nil)
	}
	if sidebar.HasText(toast.DetailText.String()) {
		t.Fatalf("quick login error leaked into sidebar: %v", sidebar.Texts())
	}
	if !sidebar.HasText(locales.T("jmsSignedOut")) {
		t.Fatalf("expected clean signed-out sidebar message, got %v", sidebar.Texts())
	}

	// Clicking the Toast action opens the sign-in modal for that source.
	toast.OnAction()
	if !v.managed.editor.open || !v.managed.editor.signIn || v.managed.editor.draft.ID != src.ID {
		t.Fatalf("toast action did not open sign-in modal: %+v", v.managed.editor)
	}
}

func TestJumpServerAssetErrorsRouteToToastWithoutInlineDanger(t *testing.T) {
	core := newBootedTestApp(t, nil)
	src, err := core.SaveSource(t.Context(), asset.Source{
		Name: "Self", Site: "https://example.invalid", Username: "operator", Gateway: app.DirectGateway,
	})
	if err != nil {
		t.Fatal(err)
	}
	host := &catalogFrameHost{pending: make(chan func(), 16)}
	v := New(Deps{App: core, Host: host, ExtensionEnabled: func(string) bool { return true }})
	t.Cleanup(v.Close)
	v.LoadSources()
	v.selectSource(src.ID)
	v.managed.identity = "user-1"
	v.managed.org = "org-1"
	v.managed.directory = asset.All

	// Root list fetch fails -> Danger Toast with Retry + compact sidebar retry state (no raw error text).
	v.fetchAssets(0)
	v.Wait()
	host.drain()
	if !v.managed.loadFailed {
		t.Fatal("expected loadFailed after fetchAssets error")
	}
	if host.toastCount() != 1 {
		t.Fatalf("expected asset load error toast, got %d", host.toastCount())
	}
	toast := host.lastToast()
	if toast.Tone != uikit.ToneDanger || toast.TitleText.String() != locales.T("jmsLoadAssetsFailed") || toast.ActionText.String() != locales.T("messageRetry") {
		t.Fatalf("unexpected asset error toast: %+v", toast)
	}

	// Leaf branch load failure collapses the leaf and sends a Danger Toast;
	// parent branch with children stays open with loadFailed=true.
	session := make(chan struct{})
	tree, err := buildManagedTree([]asset.Node{
		{ID: "parent", OrgID: "org-1", Key: "1", Name: "Prod"},
		{ID: "leaf", OrgID: "org-1", Key: "1:0", Name: "Web"},
	})
	if err != nil {
		t.Fatal(err)
	}
	tree.identity, tree.org, tree.session, tree.expires = "user-1", "org-1", session, time.Now().Add(time.Minute)
	v.managed.tree = tree
	v.managed.session = session
	leaf := tree.branches["leaf"]
	leaf.open = true
	v.loadBranch(leaf, 0)
	v.Wait()
	host.drain()
	if leaf.open {
		t.Fatal("expected failed leaf branch to collapse")
	}
	if host.toastCount() != 2 || host.lastToast().Tone != uikit.ToneDanger {
		t.Fatalf("expected danger toast for leaf branch load failure, got %+v", host.lastToast())
	}
	parent := tree.branches["parent"]
	parent.open = true
	v.loadBranch(parent, 0)
	v.Wait()
	host.drain()
	if !parent.open || !parent.loadFailed {
		t.Fatalf("expected parent branch with subfolders to stay open with loadFailed=true, got open=%v loadFailed=%v", parent.open, parent.loadFailed)
	}

	// chooseManaged failure sends a Danger Toast with connection-failed title.
	v.chooseManaged(asset.Item{ID: "asset-1", OrgID: "org-1", Name: "db-01"})
	v.Wait()
	host.drain()
	if host.toastCount() != 4 || host.lastToast().TitleText.String() != locales.T("messageConnectionFailed") {
		t.Fatalf("expected connection failed toast for chooseManaged error, got %+v", host.lastToast())
	}
}

func TestJumpServerAuthPicker(t *testing.T) {
	core := newBootedTestApp(t, nil)
	v := New(Deps{App: core})
	t.Cleanup(v.Close)
	v.editSource(nil, false)
	view := ui.NewTester(func(c *ui.Context) { uikit.Install(c); v.RenderModals(c) }, 1024, 800)
	settle := func() { view.Frame(); view.Advance(time.Second); view.Frame() }
	settle()
	e := &v.managed.editor
	if e.oauth || e.draft.PasswordSaved || view.HasText(locales.T("jmsPasswordMode")) != asset.JumpServerOAuth || view.HasText(locales.T("jmsClientID")) {
		t.Fatal("wrong login defaults")
	}
	click := func(k string) {
		t.Helper()
		if err := view.Click(locales.T(k)); err != nil {
			t.Fatal(k, err, view.Texts())
		}
		settle()
	}
	click("jmsSavePassword")
	if !e.draft.PasswordSaved {
		t.Fatal("password opt-in missing")
	}
	if !asset.JumpServerOAuth {
		if view.HasText(locales.T("messageAuthenticationMethod")) || view.HasText(locales.T("jmsOAuthMode")) || !view.HasText(locales.T("commonPassword")) {
			t.Fatal("unexpected sign-in controls")
		}
		legacy := asset.Source{ID: "old", Site: "https://example.invalid", Name: "Old", ClientID: "legacy", CallbackPort: 14876, HTTPSCallback: true}
		v.editSource(&legacy, false)
		settle()
		if e.draft.OAuth() || e.draft.CallbackPort != 0 || e.draft.HTTPSCallback || view.HasText(locales.T("jmsClientID")) || !view.HasText(locales.T("messageUsername")) || !legacy.OAuth() {
			t.Fatal("legacy source exposed disabled fields or changed on open")
		}
		return
	}
	e.password = "transient"
	e.draft.Username = "sample"
	click("jmsPasswordMode")
	click("jmsOAuthMode")
	if !e.oauth || e.draft.Username != "" || e.draft.PasswordSaved || e.password != "" || !e.draft.HTTPSCallback || !view.HasText(locales.T("jmsClientID")) || view.HasText(locales.T("jmsSavePassword")) {
		t.Fatal("failed to isolate OAuth fields")
	}
	e.draft.ClientID = "client"
	click("jmsOAuthMode")
	click("jmsPasswordMode")
	if e.oauth || e.draft.HTTPSCallback || e.draft.ClientID != "" || e.draft.PasswordSaved || e.password != "" {
		t.Fatal("wrong password mode after switching")
	}
}

func TestDesktopSidebarMatchesSSH(t *testing.T) {
	core := newBootedTestApp(t, nil)
	for i, proto := range []string{"ssh", "rdp", "vnc"} {
		in := app.NewSiteInput(app.ScopeSSH)
		in.ChangeProtocol(proto)
		in.Name, in.Host, in.User = []string{"linux-host", "win-host", "desktop-host"}[i], "192.0.2.24", "operator"
		if proto == "vnc" {
			in.User = ""
		}
		in.Group, in.CreateGroup = "Lab", i == 0
		saved, err := core.SaveSite(t.Context(), in, nil)
		if err != nil {
			t.Fatal(err)
		}
		if proto == "rdp" && saved.Endpoint.OS != profile.SystemWindows {
			t.Fatal("missing Windows logo")
		}
	}
	v := New(Deps{App: core, Host: &stubShellActions{}})
	t.Cleanup(v.Close)
	tt := ui.NewTester(func(c *ui.Context) {
		uikit.Install(c)
		v.BeginFrame(c, app.ScopeSSH)
		ui.Row(c).Fill().Children(func() { v.RenderSidebar(c, app.ScopeSSH) })
	}, 300, 420)
	tt.Frame()
	tt.Advance(time.Second)
	tt.Frame()
	ssh, ok := tt.Find("linux-host")
	if !ok {
		t.Fatal("SSH row missing")
	}
	for _, name := range []string{"win-host", "desktop-host"} {
		row, ok := tt.Find(name)
		if !ok || row.X != ssh.X || row.H != ssh.H {
			t.Fatalf("%s title bounds %v, SSH %v", name, row, ssh)
		}
	}
	if !tt.HasText("VNC · 192.0.2.24") {
		t.Fatal("missing VNC address")
	}
	for _, query := range []string{"Windows", "RDP"} {
		v.SetQuery(app.ScopeSSH, query)
		tt.Frame()
		tt.Advance(time.Second)
		tt.Frame()
		if !tt.HasText("win-host") || !tt.HasText("operator@192.0.2.24") || tt.HasText("linux-host") || tt.HasText("desktop-host") {
			t.Fatal(query, tt.Texts())
		}
	}
}

func TestDesktopProtocolsBuiltIn(t *testing.T) {
	core := newBootedTestApp(t, nil)
	v := New(Deps{App: core})
	t.Cleanup(v.Close)
	d := hostDraft{protocol: "SSH"}
	view := ui.NewTester(func(c *ui.Context) { uikit.Install(c); v.remoteProtocolPicker(c, &d) }, 680, 220)
	for _, name := range []string{"SSH", "RDP", "VNC"} {
		if !view.HasText(name) {
			t.Fatal("missing built-in desktop protocol option", name, view.Texts())
		}
	}
	for _, name := range []string{"RDP", "VNC"} {
		d.protocol = name
		view.Frame()
		if !view.HasText(name) {
			t.Fatal("existing profile cannot be edited", name)
		}
	}
}
