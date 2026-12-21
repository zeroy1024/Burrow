package jumpserver

import (
	"context"
	"net/url"
	"strings"
	"time"

	"github.com/zeroy1024/Burrow/core/domain/asset"
	"github.com/zeroy1024/Burrow/core/domain/errcode"
)

const metadataPath = "/core/auth/oauth2-provider/.well-known/oauth-authorization-server"

type tokenReply struct {
	Policy  *loginPolicy `json:"client_login_policy"`
	Session *struct{}    `json:"client_login_session"`
	Access  string       `json:"access_token"`
	Refresh string       `json:"refresh_token"`
	Receipt string       `json:"client_login_session_receipt"`
	Seconds int          `json:"expires_in"`
}

func (t tokenReply) valid() bool {
	return t.Access != "" && !strings.ContainsAny(t.Access+t.Refresh+t.Receipt, "\r\n") && t.Seconds > 0 && t.Seconds <= 31536000
}

// OAuthState is sensitive. Only persist it as an authenticated vault item.
type OAuthState struct {
	Source                                  asset.Source
	IdentityID                              string
	Access, Refresh, Receipt                string
	Desktop                                 bool
	Started, LastAction, Expires, RefreshAt time.Time
}
type OAuthSave func(*OAuthState) error

type oauthRuntime struct {
	started, lastAction, refreshAt time.Time
	save                           OAuthSave
	persistent                     bool
	hasPolicy                      bool
	invalid                        bool
}

func (c *Client) applyToken(t tokenReply) {
	life := time.Duration(t.Seconds) * time.Second
	c.token = t.Access
	if t.Refresh != "" {
		c.revokeToken = t.Refresh
	}
	if t.Receipt != "" {
		c.receipt = t.Receipt
	}
	c.expires = time.Now().Add(life)
	c.oauth.refreshAt = c.expires.Add(-min(time.Minute, life/10))
}

func (c *Client) saveLocked() error {
	if !c.oauth.persistent || c.oauth.save == nil {
		return nil
	}
	return c.oauth.save(&OAuthState{
		Source: c.source, IdentityID: c.identity.ID, Access: c.token, Refresh: c.revokeToken, Receipt: c.receipt,
		Desktop: c.desktopPolicy, Started: c.oauth.started, LastAction: c.oauth.lastAction, Expires: c.expires, RefreshAt: c.oauth.refreshAt,
	})
}

func (c *Client) forgetLocked() error {
	c.oauth.persistent = false
	if c.oauth.save != nil {
		return c.oauth.save(nil)
	}
	return nil
}

func (c *Client) ForgetOAuth() error {
	c.refreshMu.Lock()
	defer c.refreshMu.Unlock()
	return c.forgetLocked()
}

func (c *Client) Persistent() bool {
	c.refreshMu.Lock()
	defer c.refreshMu.Unlock()
	return c.oauth.persistent
}

func (c *Client) RefreshAt() time.Time {
	c.refreshMu.Lock()
	defer c.refreshMu.Unlock()
	if !asset.JumpServerOAuth || c.revokeToken == "" || !c.source.OAuth() {
		return time.Time{}
	}
	return c.oauth.refreshAt
}

// Serialize refresh across the monitor and simultaneous asset requests.
// Use a separate unauthenticated client so the old bearer never accompanies
// the refresh token, including when the access token has already expired.
func (c *Client) credentials(ctx context.Context, renew bool) (string, string, error) {
	c.refreshMu.Lock()
	defer c.refreshMu.Unlock()
	if !asset.JumpServerOAuth && c.source.OAuth() {
		return "", "", ErrLogin
	}
	if c.token == "" {
		return "", "", nil
	}
	if renew && c.oauth.invalid {
		return "", "", ErrLogin
	}
	if asset.JumpServerOAuth && renew && c.source.OAuth() && c.revokeToken != "" && !c.oauth.refreshAt.IsZero() && !time.Now().Before(c.oauth.refreshAt) {
		if err := ctx.Err(); err != nil {
			return "", "", err
		}
		form := url.Values{"grant_type": {"refresh_token"}, "refresh_token": {c.revokeToken}, "client_id": {c.source.ClientID}}
		if c.receipt != "" {
			form.Set("client_login_session_receipt", c.receipt)
		}
		public := Client{source: c.source, http: c.http}
		var reply tokenReply
		if err := public.core(ctx, tokenPath, "", nil, form, &reply); err != nil {
			if LoginRequired(err) {
				c.oauth.invalid = true
				if e := c.forgetLocked(); e != nil {
					return "", "", e
				}
			}
			return "", "", err
		}
		if !reply.valid() || (!c.desktopPolicy && (reply.Session != nil || reply.Receipt != "")) {
			c.oauth.invalid = true
			if err := c.forgetLocked(); err != nil {
				return "", "", err
			}
			return "", "", ErrLogin
		}
		c.applyToken(reply)
		if reply.Policy != nil && (reply.Policy.Reauth == nil || *reply.Policy.Reauth) {
			if err := c.forgetLocked(); err != nil {
				return "", "", err
			}
		}
		if err := c.saveLocked(); err != nil {
			c.oauth.invalid = true
			c.oauth.persistent = false
			return "", "", err
		}
	}
	if !time.Now().Before(c.expires) {
		return "", "", ErrLogin
	}
	return c.token, c.receipt, nil
}

// Fetch policy without presenting a saved credential. Discovery describes
// the official client too. Never adopt its client ID or endpoints.
func (c *Client) sitePolicy(ctx context.Context) (Limits, error) {
	var meta struct {
		Policy *loginPolicy `json:"client_login_policy"`
	}
	public := Client{source: c.source, http: c.http}
	if err := public.core(ctx, metadataPath, "", nil, nil, &meta); err != nil {
		return Limits{}, err
	}
	if meta.Policy == nil {
		return Limits{}, errcode.New("jmsInvalidReply")
	}
	return meta.Policy.limits()
}

func stricter(a, b Limits) Limits {
	if a.Idle == 0 || b.Idle > 0 && b.Idle < a.Idle {
		a.Idle = b.Idle
	}
	if a.Max == 0 || b.Max > 0 && b.Max < a.Max {
		a.Max = b.Max
	}
	a.Reauth = a.Reauth || b.Reauth
	return a
}

func (c *Client) BeginPersistence(ctx context.Context, limits Limits, save OAuthSave) (Limits, error) {
	if !asset.JumpServerOAuth || !c.source.OAuth() || save == nil {
		return limits, nil
	}
	c.oauth.save = save
	c.oauth.lastAction = c.oauth.started
	policy, err := c.sitePolicy(ctx)
	if err != nil {
		// Older sites without discovery can still sign in interactively.
		return limits, c.forgetLocked()
	}
	c.oauth.hasPolicy = true
	limits = stricter(limits, policy)
	if limits.Reauth {
		return limits, c.forgetLocked()
	}
	c.oauth.persistent = true
	if err := c.saveLocked(); err != nil {
		c.oauth.persistent = false
		return limits, err
	}
	return limits, nil
}

// RestoreOAuth only runs before the client is published. A new login is
// required if the issuer, route, account, or authorization policy changed.
func (c *Client) RestoreOAuth(ctx context.Context, state OAuthState, save OAuthSave) (Limits, error) {
	if !asset.JumpServerOAuth || !c.source.OAuth() || state.Source != c.source || c.token != "" || save == nil || !asset.ValidID(state.IdentityID) || state.Started.IsZero() || state.LastAction.Before(state.Started) || state.Expires.IsZero() || state.Access == "" || state.RefreshAt.IsZero() || state.RefreshAt.After(state.Expires) || strings.ContainsAny(state.Access+state.Receipt+state.Refresh, "\r\n") {
		return Limits{}, ErrLogin
	}
	policy, err := c.sitePolicy(ctx)
	if err != nil {
		return Limits{}, err
	}
	if policy.Reauth || state.elapsed(policy) {
		return Limits{}, ErrLogin
	}
	c.token, c.revokeToken, c.receipt = state.Access, state.Refresh, state.Receipt
	c.expires, c.desktopPolicy = state.Expires, state.Desktop
	c.oauth = oauthRuntime{started: state.Started, lastAction: state.LastAction, refreshAt: state.RefreshAt, save: save, persistent: true, hasPolicy: true}
	c.identity.ID = state.IdentityID
	limits, err := c.CheckLogin(ctx)
	if err != nil {
		return Limits{}, err
	}
	limits = stricter(limits, policy)
	if !c.oauth.persistent || limits.Reauth || state.elapsed(limits) {
		return Limits{}, ErrLogin
	}
	if err := c.loadIdentity(ctx); err != nil {
		return Limits{}, err
	}
	if c.identity.ID != state.IdentityID {
		return Limits{}, ErrLogin
	}
	return limits, nil
}
func (s OAuthState) elapsed(l Limits) bool {
	return l.Max > 0 && time.Since(s.Started) >= l.Max || l.Idle > 0 && time.Since(s.LastAction) >= l.Idle
}

func (c *Client) UpdatePersistence(ctx context.Context, limits Limits, last time.Time) (Limits, error) {
	if !asset.JumpServerOAuth || !c.oauth.hasPolicy {
		return limits, nil
	}
	policy, err := c.sitePolicy(ctx)
	if err != nil {
		return limits, err
	}
	limits = stricter(limits, policy)
	c.refreshMu.Lock()
	defer c.refreshMu.Unlock()
	if limits.Reauth && c.oauth.persistent {
		return limits, c.forgetLocked()
	}
	if limits.Idle > 0 && last.After(c.oauth.lastAction) {
		c.oauth.lastAction = last
		return limits, c.saveLocked()
	}
	return limits, nil
}
