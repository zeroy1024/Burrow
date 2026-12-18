package catalogview

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/zeroy1024/Burrow/internal/app"
	"github.com/zeroy1024/Burrow/internal/desktop/host"
	"github.com/zeroy1024/Burrow/internal/desktop/locales"
	"github.com/zeroy1024/Burrow/internal/desktop/uikit"
	"github.com/zeroy1024/Burrow/internal/domain/asset"
	"github.com/zeroy1024/Burrow/internal/domain/errcode"
)

type sourceEditor struct {
	open, remove     bool
	draft, initial   asset.Source
	password, port   string
	oauth            bool
	scroll           ui.ScrollState
	advanced, signIn bool
	modal            uikit.ModalController
	err              error
}

func (e *sourceEditor) usesOAuth() bool { return asset.JumpServerOAuth && e.oauth }
func (e *sourceEditor) dirty() bool {
	if e.remove {
		return false
	}
	return e.initial != e.draft || e.password != "" || e.usesOAuth() && e.port != strconv.Itoa(e.initial.CallbackPort)
}

type managedCatalog struct {
	sources                  []asset.Source
	id, org, identity, query string
	offset                   int
	page                     asset.Page
	directory                asset.Directory
	tree                     *managedTree
	session                  <-chan struct{}
	editor                   sourceEditor
	challenge                *loginChallenge
	reviewing                bool
	generation               uint64
	cancel                   context.CancelFunc
	busy, login              bool
	err                      error
	searchAt                 time.Time
	choose                   bool
	choices                  []asset.Choice
	choice                   int
	modal                    uikit.ModalController
}

func (v *View) ManagedPasswordCount() int {
	n := 0
	for _, src := range v.managed.sources {
		if src.PasswordSaved {
			n++
		}
	}
	return n
}

func (v *View) HasSources() bool { return len(v.managed.sources) > 0 }

func (v *View) LoadSources() {
	sources, err := v.deps.App.Sources(v.baseContext())
	if err != nil {
		v.persistenceNotice(locales.Fn("jmsLoadError"), err)
		return
	}
	v.managed.sources = sources
	order, err := v.deps.App.SourceOrder(v.baseContext())
	if err != nil {
		v.persistenceNotice(locales.Fn("jmsLoadError"), err)
		return
	}
	v.sourceOrder = order
}
func (m *managedCatalog) stop() {
	if m.cancel != nil {
		m.cancel()
		m.cancel = nil
	}
	m.generation++
	m.login, m.busy = false, false
	m.challenge = nil
	m.reviewing = false
	m.searchAt = time.Time{}
}
func (v *View) selectSource(id string) {
	m := &v.managed
	m.stop()
	*m = managedCatalog{sources: m.sources, id: id, generation: m.generation, directory: asset.Nodes}
	v.state(app.ScopeSSH).managedHeight = 0
	v.state(app.ScopeSSH).query = ""
	v.notifyDirty()
}
func (v *View) editSource(src *asset.Source, remove bool) {
	e := sourceEditor{open: true, remove: remove}
	if asset.JumpServerOAuth {
		e.port = "14876"
	}
	if src != nil {
		e.draft = *src
		e.oauth = asset.JumpServerOAuth && src.OAuth()
		if !asset.JumpServerOAuth && src.OAuth() && !remove {
			e.draft.ClientID = ""
			e.draft.CallbackPort = 0
			e.draft.HTTPSCallback = false
		}
		if e.usesOAuth() {
			e.port = strconv.Itoa(src.CallbackPort)
		}
		e.advanced = src.Connector != "" || src.Gateway != ""
	}
	e.initial = e.draft
	v.managed.editor = e
}
func (v *View) managedModal(c *ui.Context) ui.Element {
	m := &v.managed
	if m.choose && len(m.choices) > 0 {
		if v.deps.App.SourceIdentity(m.id).ID != m.identity {
			m.choices = nil
			m.choose = false
			return ui.Element{}
		}
		item := m.choices[0]
		opts := make([]uikit.Option[int], 0, len(m.choices))
		for i, choice := range m.choices {
			opts = append(opts, uikit.Option[int]{Value: i, Label: strings.ToUpper(choice.Ref.Protocol) + " · " + choice.Account})
		}
		submit := false
		result := uikit.Modal(c.Key("managed-choice"), &m.choose, uikit.ModalProps{Controller: &m.modal, Title: item.Name, Width: v.tokens().Size.GroupDialogWidth, Compact: true, Motion: v.motion(c)}, func(parts uikit.ModalParts) {
			uikit.Text(c, locales.T("jmsChoose"), uikit.TextProps{Style: uikit.TextSmall, Tone: uikit.ToneSecondary})
			uikit.Select(c, &m.choice, opts, uikit.SelectProps{Label: locales.T("jmsChoose"), Motion: v.motion(c)})
			ui.Row(c).Gap(8).Justify(ui.End).Children(func() {
				uikit.Button(c, locales.T("commonCancel"), uikit.ButtonProps{}).OnClick(parts.RequestDismiss)
				submit = uikit.Button(c, locales.T("messageConnectSession"), uikit.ButtonProps{Variant: uikit.ButtonPrimary}).Clicked()
			})
		})
		if (submit || result.Submit) && !result.Closing && m.choice >= 0 && m.choice < len(m.choices) {
			if v.deps.OnOpenManaged != nil {
				v.deps.OnOpenManaged(m.choices[m.choice])
			}
			m.modal.Close()
		}
		if result.Dismissed {
			m.choices = nil
		}
		return result.Panel
	}
	e := &m.editor
	if !e.open {
		return v.loginChallengeModal(c)
	}
	title, action := locales.T("jmsAdd"), locales.T("commonSave")
	if e.draft.ID != "" {
		title = locales.T("jmsEdit")
	} else {
		action = locales.T("jmsSaveLogin")
	}
	if e.signIn {
		title = "JumpServer"
		action = locales.T("jmsLogin")
	}
	if e.remove {
		title, action = locales.T("jmsRemove"), locales.T("commonDelete")
	}
	var submit bool
	props := uikit.ModalProps{
		Title: title, Controller: &e.modal, Disabled: v.catalogSaving, DismissDisabled: v.catalogSaving,
		Motion: v.motion(c), Centered: !e.remove, Compact: e.remove, Dirty: e.dirty(),
	}
	if !e.remove {
		props.Icon, props.IconColor = jumpServerMark, jumpServerColor
		if e.usesOAuth() {
			props.Subtitle = locales.T("jmsPublicClient")
		} else if e.signIn || e.draft.ID == "" {
			props.Subtitle = locales.T("jmsPasswordHint")
		}
	}
	result := uikit.Modal(c.Key("managed-source"), &e.open, props, func(parts uikit.ModalParts) {
		variant := uikit.ButtonPrimary
		if e.remove {
			variant = uikit.ButtonDanger
			uikit.Text(c, e.draft.Name, uikit.TextProps{Style: uikit.TextBodyStrong})
			uikit.Text(c, locales.T("jmsRemoveHint"), uikit.TextProps{})
		} else {
			t := v.tokens()
			form := ui.Scroll(c.Key("source-fields")).FillWidth().MinHeight(0).Shrink(1).
				MaxHeight(max(0, parts.Bounds.MaxHeight-t.Size.ModalIconTile-t.Size.Control-72)).TrackScroll(&e.scroll).
				Children(func() { submit = v.sourceFields(c, e) })
			uikit.Scrollbars(c, parts.Panel, form, &e.scroll, uikit.ScrollbarProps{Label: locales.T("messageSessionFormScrollbar")})
		}
		footer := uikit.ModalFooter(c)
		if e.remove {
			footer.Padding(0).BorderWidth(0)
		}
		footer.Children(func() {
			if e.err != nil {
				uikit.Text(c, locales.ErrorText(e.err).String(), uikit.TextProps{Style: uikit.TextSmall, Tone: uikit.ToneDanger}).MinWidth(0).Grow(1)
			} else {
				ui.Spacer(c)
			}
			uikit.Button(c, locales.T("commonCancel"), uikit.ButtonProps{}).OnClick(parts.RequestDismiss)
			submit = uikit.Button(c, action, uikit.ButtonProps{Variant: variant, Loading: v.catalogSaving}).Clicked() || submit
		})
	})
	if !v.catalogSaving && !result.Closing && (submit || result.Submit) {
		draft := e.draft
		draft.Name = strings.TrimSpace(draft.Name)
		draft.Site = strings.TrimSuffix(strings.TrimSpace(draft.Site), "/")
		draft.Username = strings.TrimSpace(draft.Username)
		if draft.Name == "" {
			if u, err := url.Parse(draft.Site); err == nil {
				draft.Name = u.Hostname()
			}
		}
		draft.Connector = strings.TrimSuffix(strings.TrimSpace(draft.Connector), "/")
		password := e.password
		login := draft.ID == "" || e.signIn
		if !e.remove {
			if e.usesOAuth() {
				draft.ClientID = strings.TrimSpace(draft.ClientID)
				draft.CallbackPort, _ = strconv.Atoi(e.port)
				if !draft.OAuth() || !draft.ValidCallback() {
					e.err = errcode.New("jmsInvalidOAuth")
					return result.Panel
				}
			} else {
				keep := e.initial.PasswordSaved && draft.PasswordSaved && e.initial.Username == draft.Username
				if draft.Username == "" || (login || draft.PasswordSaved) && password == "" && !keep {
					e.err = errcode.New("jmsCredentialsRequired")
					return result.Panel
				}
			}
		}
		if e.signIn && draft == e.initial && !draft.PasswordSaved {
			e.password = ""
			e.modal.Close()
			v.loginSource(password)
			return result.Panel
		}
		remove := e.remove
		var saved asset.Source
		v.runCatalogEdit(func(ctx context.Context) error {
			if remove {
				return v.deps.App.RemoveSource(ctx, draft.ID)
			}
			var err error
			saved, err = v.deps.App.SaveSourceWithPassword(ctx, draft, password)
			return err
		}, func(err error) {
			if err != nil {
				e.err = err
				return
			}
			e.password = ""
			e.modal.Close()
			v.LoadSources()
			// Retain only the closing dialog. A selected node, account or
			// pending filter belongs to the previous login.
			closing := m.editor
			v.selectSource(saved.ID)
			m.editor = closing
			if !remove && login {
				v.loginSource(password)
			}
		})
	}
	if result.Dismissed {
		e.password = ""
	}
	return result.Panel
}

func (v *View) sourceFields(c *ui.Context, e *sourceEditor) (submit bool) {
	field := func(label string, body func(string) ui.Element) uikit.FormRowParts {
		parts := uikit.FormRow(c, label, uikit.FormRowProps{Key: label}, func() ui.Element { return body(label) })
		parts.Label.Width(105)
		parts.Body.Basis(0)
		return parts
	}
	uikit.ModalBody(c).Children(func() {
		editing := e.draft.ID != ""
		if !e.signIn {
			field(locales.T("commonName"), func(label string) ui.Element {
				return uikit.Input(c.Key("name"), &e.draft.Name, uikit.InputProps{Label: label, Placeholder: locales.T("jmsNameHint")}).FillWidth()
			})
		}
		field(locales.T("jmsSite"), func(label string) ui.Element {
			input := uikit.Input(c.Key("site"), &e.draft.Site, uikit.InputProps{Label: label, Placeholder: "https://jms.example.com", ReadOnly: editing}).FillWidth()
			if !editing {
				input.AutoFocus()
			}
			return input
		})
		if asset.JumpServerOAuth && !e.signIn {
			wasOAuth := e.oauth
			field(locales.T("messageAuthenticationMethod"), func(label string) ui.Element {
				return uikit.Select(c, &e.oauth, []uikit.Option[bool]{{Value: false, Label: locales.T("jmsPasswordMode")}, {Value: true, Label: locales.T("jmsOAuthMode")}}, uikit.SelectProps{Label: label, Motion: v.motion(c)})
			})
			if wasOAuth != e.oauth {
				e.err = nil
				e.password = ""
				e.draft.PasswordSaved = false
				e.draft.Username = ""
				e.draft.ClientID = ""
				e.draft.CallbackPort = 0
				e.draft.HTTPSCallback = e.oauth
				e.port = "14876"
			}
		}
		if e.usesOAuth() {
			field(locales.T("jmsClientID"), func(label string) ui.Element {
				return uikit.Input(c.Key("client"), &e.draft.ClientID, uikit.InputProps{Label: label, Mono: true}).FillWidth()
			})
			field(locales.T("jmsPort"), func(label string) ui.Element {
				var port ui.Element
				ui.Row(c).FillWidth().Gap(12).AlignItems(ui.Center).Children(func() {
					port = uikit.PortInput(c.Key("redirect-port"), &e.port, uikit.InputProps{Label: label, Mono: true}).Width(82)
					uikit.Checkbox(c, &e.draft.HTTPSCallback, locales.T("jmsHTTPSCallback"))
				})
				return port
			})
			preview := e.draft
			preview.Site = strings.TrimSuffix(strings.TrimSpace(preview.Site), "/")
			preview.CallbackPort, _ = strconv.Atoi(e.port)
			enabled := preview.ValidCallback()
			if preview.Site == "" {
				preview.Site = "https://jms.example.com"
			}
			if preview.CallbackPort == 0 {
				preview.CallbackPort = 14876
			}
			uri := preview.RedirectURI()
			redirect := field(locales.T("jmsRedirect"), func(label string) ui.Element {
				return ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
					uikit.Text(c, uri, uikit.TextProps{Style: uikit.TextSmall}).Selectable().Grow(1).MinWidth(0)
					if uikit.IconButton(c, uikit.IconCopy, uikit.IconButtonProps{Label: locales.T("jmsCopyRedirect"), Size: uikit.SizeSm, Disabled: !enabled}).Clicked() && enabled {
						c.Services().WriteClipboard(uri)
					}
				})
			})
			if preview.HTTPSCallback {
				redirect.Body.Children(func() {
					uikit.FieldMessage(c, fmt.Sprintf(locales.T("jmsRelayHint"), strconv.Itoa(preview.CallbackPort)), uikit.FieldMessageProps{})
				})
			}

		} else {
			field(locales.T("messageUsername"), func(label string) ui.Element {
				input := uikit.Input(c.Key("username"), &e.draft.Username, uikit.InputProps{Label: label}).FillWidth()
				if e.signIn && e.initial.Username == "" {
					input.AutoFocus()
				}
				return input
			})
			var password uikit.FormRowParts
			if !editing || e.signIn || e.draft.PasswordSaved {
				password = field(locales.T("commonPassword"), func(label string) ui.Element {
					hint := ""
					if e.draft.PasswordSaved && e.initial.PasswordSaved && e.initial.Username == e.draft.Username {
						hint = locales.T("messageSavedInVaultLeaveBlankToKeepUnchanged")
					}
					parts := uikit.PasswordInput(c.Key("password"), &e.password, uikit.InputProps{Label: label, Placeholder: hint})
					if e.signIn && e.initial.Username != "" {
						parts.Input.AutoFocus()
					}
					submit = parts.Input.Submitted()
					return parts.Input
				})
			}
			if !password.Body.Valid() {
				password = uikit.FormRow(c, "", uikit.FormRowProps{Key: "save-password", Inline: true})
				password.Label.Width(105)
			}
			password.Body.Gap(8).Children(func() {
				ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
					uikit.Checkbox(c, &e.draft.PasswordSaved, locales.T("jmsSavePassword")).Shrink(0)
					uikit.Text(c, locales.T("messageSavedPasswordsAreEncryptedInVault"), uikit.TextProps{Style: uikit.TextSmall, Tone: uikit.ToneSecondary}).MinWidth(0).Shrink(1)
				})
			})
			if editing && !e.signIn && !e.draft.PasswordSaved {
				e.password = ""
			}
		}
	})
	if e.signIn {
		return
	}
	var parts []string
	if e.draft.Connector != "" {
		parts = append(parts, locales.T("jmsConnector"))
	}
	if e.draft.Gateway != "" {
		parts = append(parts, locales.T("messageConnectionGateway"))
	}
	summary := strings.Join(parts, " · ")
	if summary == "" {
		summary = locales.T("messageAllDefaults")
	}
	uikit.Section(c, &e.advanced, uikit.SectionProps{
		Key: "advanced", Title: locales.T("messageAdvanced"), Summary: summary,
		Chevron: chevronIcon, Reduced: v.reduceMotion(c),
	}, func() {
		connector := field(locales.T("jmsConnector"), func(label string) ui.Element {
			return uikit.Input(c.Key("connector"), &e.draft.Connector, uikit.InputProps{Label: label, Placeholder: locales.T("jmsConnectorExample")}).FillWidth()
		})
		if e.draft.Connector != "" {
			connector.Body.Children(func() {
				uikit.FieldMessage(c, locales.T("jmsConnectorHint"), uikit.FieldMessageProps{Tone: uikit.ToneWarning})
			})
		}
		field(locales.T("messageConnectionGateway"), func(label string) ui.Element {
			return uikit.Select(c, &e.draft.Gateway, v.hostGatewayOptions(&hostDraft{}), uikit.SelectProps{Motion: v.motion(c), Label: label})
		})
	})
	return submit
}

// Only apply results for the current source/identity/organization/query.
func (v *View) managedTask(login bool, load func(context.Context) (func(), error)) {
	m := &v.managed
	m.stop()
	generation := m.generation
	ctx, cancel := context.WithCancel(v.baseContext())
	m.busy, m.login, m.cancel, m.err = true, login, cancel, nil
	v.workers.Go(func() {
		apply, err := load(ctx)
		v.runOnUI(func() {
			defer cancel()
			if generation != m.generation || ctx.Err() != nil {
				return
			}
			m.busy, m.login, m.cancel = false, false, nil
			m.challenge = nil
			m.reviewing = false
			if err != nil {
				if !errors.Is(err, context.Canceled) {
					m.err = err
				}
			} else {
				apply()
			}
			v.notifyDirty()
		})
	})
}
func (v *View) loginSource(password string) {
	m := &v.managed
	id := m.id
	v.managedTask(true, func(ctx context.Context) (func(), error) {
		identity, err := v.deps.App.LoginSource(ctx, id, password, v.loginPrompt)
		return func() { v.showIdentity(identity) }, err
	})
}

func (v *View) logoutSource(id string) {
	delete(v.managedTrees, id)
	done := v.deps.App.LogoutSource(id)
	v.selectSource(id)
	if done == nil {
		return
	}
	v.workers.Go(func() {
		if err := <-done; err != nil {
			v.runOnUI(func() {
				v.showToast(host.Toast{Tone: uikit.ToneDanger, TitleText: locales.Key("jmsRevokeFailed"), DetailText: locales.ErrorText(err)})
			})
		}
	})
}
func (v *View) showIdentity(i asset.Identity) {
	m := &v.managed
	if len(i.Organizations) == 0 {
		return
	}
	m.identity, m.org = i.ID, i.Organizations[0].ID
	m.session = v.deps.App.ManagedLoginDone(asset.Ref{SourceID: m.id, IdentityID: i.ID})
	if tree := v.managedTrees[m.id]; tree != nil && tree.identity == i.ID && tree.session == m.session && tree.live() && slices.ContainsFunc(i.Organizations, func(o asset.Organization) bool { return o.ID == tree.org }) {
		m.org, m.tree = tree.org, tree
	}
	v.fetchAssets(0)
}

func (v *View) fetchAssets(offset int) {
	m := &v.managed
	m.searchAt = time.Time{}
	m.err = nil
	id, org, query := m.id, m.org, v.state(app.ScopeSSH).query
	directory := m.directory
	if directory == asset.Nodes {
		if query == "" {
			m.offset, m.query, m.page = 0, "", asset.Page{}
			if m.tree == nil || m.tree.org != org || !m.tree.valid(m.session, time.Now()) {
				v.loadManagedTree()
			}
			return
		}
		// Asset search must include closed and not-yet-loaded branches.
		directory = asset.All
	}
	browse := asset.Query{Directory: directory, Search: query, Offset: offset}
	m.offset, m.query = offset, query
	m.page = asset.Page{}
	v.managedTask(false, func(ctx context.Context) (func(), error) {
		page, err := v.deps.App.ManagedAssets(ctx, id, org, browse)
		return func() { m.page = page }, err
	})
}

// A JumpServer asset detail can be revoked before the cached asset list
// expires. Keep other identities, sources and folders untouched.
func (v *View) ForgetManagedAsset(ref asset.Ref) {
	m := &v.managed
	if tree := v.managedTrees[ref.SourceID]; tree != nil && tree.identity == ref.IdentityID {
		tree.forget(ref)
	}
	if m.id != ref.SourceID || m.identity != ref.IdentityID {
		return
	}
	prev := len(m.page.Items)
	m.page.Items = slices.DeleteFunc(m.page.Items, func(item asset.Item) bool { return item.OrgID == ref.OrgID && item.ID == ref.AssetID })
	m.page.Total = max(0, m.page.Total-(prev-len(m.page.Items)))
	if len(m.choices) > 0 && m.choices[0].Ref.AssetID == ref.AssetID && m.choices[0].Ref.OrgID == ref.OrgID {
		m.choices = nil
		m.choose = false
	}
	v.notifyDirty()
}

func (v *View) chooseManaged(item asset.Item) {
	m := &v.managed
	id, identity := m.id, m.identity
	v.managedTask(false, func(ctx context.Context) (func(), error) {
		choices, err := v.deps.App.ManagedChoices(ctx, id, item.OrgID, item.ID)
		if errors.Is(err, app.ErrManagedAssetUnavailable) {
			return func() {
				m.err = err
				v.ForgetManagedAsset(asset.Ref{SourceID: id, IdentityID: identity, OrgID: item.OrgID, AssetID: item.ID})
			}, nil
		}
		return func() {
			m.choices = choices
			m.choice = 0
			m.choose = true
			m.modal = uikit.ModalController{}
		}, err
	})
}

func (v *View) managedContents(c *ui.Context, src asset.Source, person asset.Identity) {
	m := &v.managed
	if m.identity != "" && (person.ID != m.identity || m.session != v.deps.App.ManagedLoginDone(asset.Ref{SourceID: m.id, IdentityID: person.ID})) {
		v.selectSource(m.id)
	}
	if person.ID != "" && m.identity == "" && !m.busy {
		v.showIdentity(person)
	}
	indent := catalogIndent
	if person.ID == "" && !m.login {
		indent = 0
	}
	body := ui.Column(c).Key("assets-"+src.ID).Transition(v.managedBranchTransition()).FillWidth().Shrink(0).Padding(catalogRowGap, 0, 0, indent).Gap(catalogRowGap)
	v.state(app.ScopeSSH).managedHeight = body.LayoutBounds().H
	body.Children(func() {
		if m.err != nil {
			uikit.Text(c, locales.ErrorText(m.err).String(), uikit.TextProps{Style: uikit.TextSmall, Tone: uikit.ToneDanger})
		}
		if m.login {
			status := locales.T("jmsSigningIn")
			if m.reviewing {
				status = locales.T("jmsWaiting")
			}
			uikit.Text(c, status, uikit.TextProps{Style: uikit.TextSmall})
			uikit.Button(c, locales.T("commonCancel"), uikit.ButtonProps{}).OnClick(m.stop)
			return
		}
		if person.ID == "" {
			message := locales.T("jmsSignedOut")
			if !v.deps.PluginEnabled("jumpserver") {
				message = locales.T("jmsPluginInactive")
			} else if !asset.JumpServerOAuth && src.OAuth() {
				message = locales.T("jmsPasswordSetup")
			} else if v.deps.App.SourceLoginPending(src.ID) {
				message = locales.T("jmsRestoring")
			}
			uikit.EmptyMessage(c, message, uikit.EmptyCompact)
			return
		}
		if query := v.state(app.ScopeSSH).query; query != m.query {
			m.stop()
			m.query = query
			m.page = asset.Page{}
			m.searchAt = c.Now().Add(300 * time.Millisecond)
		}
		if !m.searchAt.IsZero() {
			if delay := m.searchAt.Sub(c.Now()); delay > 0 {
				c.After(delay)
			} else {
				v.fetchAssets(0)
			}
		}
		if !m.searchAt.IsZero() {
			return
		}
		if m.directory == asset.Nodes && m.query == "" {
			if m.tree != nil {
				v.renderManagedTree(c, m.tree)
			} else if m.busy {
				v.managedSpinner(c)
			}
			return
		}
		if m.busy && len(m.page.Items) == 0 {
			v.managedSpinner(c)
		}
		if !m.busy && m.err == nil && len(m.page.Items) == 0 {
			uikit.EmptyMessage(c, locales.T("jmsEmpty"), uikit.EmptyCompact)
		}
		v.managedRows(c, m.page.Items)
		if m.offset > 0 || m.page.Total > app.ManagedPageSize {
			ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(4).Children(func() {
				if uikit.IconButton(c, uikit.IconArrowLeft, uikit.IconButtonProps{Label: locales.T("jmsPrevious"), Disabled: m.busy || m.offset == 0}).Clicked() {
					v.fetchAssets(max(0, m.offset-app.ManagedPageSize))
				}
				ui.Spacer(c)
				uikit.Text(c, fmt.Sprintf(locales.T("jmsCount"), m.offset+1, m.offset+len(m.page.Items)+len(m.page.Nodes), m.page.Total), uikit.TextProps{Style: uikit.TextFootnote, Tone: uikit.ToneSecondary}).SingleLine()
				ui.Spacer(c)
				if uikit.IconButton(c, uikit.IconArrowRight, uikit.IconButtonProps{Label: locales.T("jmsNext"), Disabled: m.busy || m.offset+app.ManagedPageSize >= m.page.Total}).Clicked() {
					v.fetchAssets(m.offset + app.ManagedPageSize)
				}
			})
		}
	})
}
