package jumpserver

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"sync"
	"time"

	"github.com/zeroy1024/Burrow/core/domain/asset"
	"github.com/zeroy1024/Burrow/core/domain/errcode"
)

type loginPolicy struct {
	Idle   *int  `json:"idle_lock_time"`
	Max    *int  `json:"max_session_time"`
	Reauth *bool `json:"reauth_on_exit"`
}
type Limits struct {
	Idle, Max time.Duration
	Deadline  time.Time
	Reauth    bool
}

func (p loginPolicy) limits() (Limits, error) {
	if p.Idle == nil || p.Max == nil || p.Reauth == nil || *p.Idle < 0 || *p.Max < 0 || *p.Idle > 525600 || *p.Max > 525600 {
		return Limits{}, errcode.New("jmsInvalidReply")
	}
	return Limits{Reauth: *p.Reauth, Idle: time.Duration(*p.Idle) * time.Minute, Max: time.Duration(*p.Max) * time.Minute}, nil
}

func (c *Client) CheckLogin(ctx context.Context) (Limits, error) {
	// Password and independent public clients may lack desktop session metadata.
	// Never fall back to the profile API on a rejected desktop check.
	if !asset.JumpServerOAuth || !c.desktopPolicy {
		var profile struct{ ID string }
		if err := c.core(ctx, "/api/v1/users/profile/", "", nil, nil, &profile); err != nil {
			return Limits{}, err
		}
		if profile.ID != c.identity.ID {
			return Limits{}, ErrLogin
		}
		return Limits{}, nil
	}
	var result struct {
		Policy  loginPolicy `json:"client_login_policy"`
		Session struct {
			Locked     *bool      `json:"locked"`
			Deadline   *time.Time `json:"effective_expires_at"`
			ServerTime time.Time  `json:"server_time"`
			Status     string     `json:"status"`
		} `json:"client_login_session"`
	}
	if err := c.core(ctx, sessionPath, "", nil, nil, &result); err != nil {
		return Limits{}, err
	}
	if result.Session.Locked == nil || *result.Session.Locked || result.Session.Status != "" && result.Session.Status != "active" {
		return Limits{}, ErrLogin
	}
	limits, err := result.Policy.limits()
	if result.Session.Deadline != nil {
		if result.Session.ServerTime.IsZero() {
			return Limits{}, ErrLogin
		}
		remaining := result.Session.Deadline.Sub(result.Session.ServerTime)
		if remaining <= 0 {
			return Limits{}, ErrLogin
		}
		limits.Deadline = time.Now().Add(remaining)
	}
	return limits, err
}

// LoginOAuth uses Burrow's registered public client. The browser handles SSO and
// MFA. The callback server binds IPv4 loopback only and lives for one attempt.
func (c *Client) LoginOAuth(ctx context.Context, launch func(string)) (Limits, error) {
	if !asset.JumpServerOAuth || !c.source.OAuth() || c.token != "" || launch == nil {
		return Limits{}, ErrLogin
	}
	ctx, cancel := context.WithTimeout(ctx, 4*time.Minute)
	defer cancel()
	l, err := net.Listen("tcp4", net.JoinHostPort("127.0.0.1", strconv.Itoa(c.source.CallbackPort)))
	if err != nil {
		return Limits{}, errcode.New("jmsCallbackUnavailable")
	}
	verifier := rand.Text() + rand.Text()
	state := rand.Text()
	digest := sha256.Sum256([]byte(verifier))
	redirect := c.source.RedirectURI()
	query := url.Values{"response_type": {"code"}, "client_id": {c.source.ClientID}, "state": {state}, "redirect_uri": {redirect}, "scope": {"write read"}, "client_login_policy_version": {"1"}, "code_challenge_method": {"S256"}, "code_challenge": {base64.RawURLEncoding.EncodeToString(digest[:])}}
	result := make(chan string, 1)
	var accept sync.Once
	srv := http.Server{ReadHeaderTimeout: 5 * time.Second, WriteTimeout: 5 * time.Second, MaxHeaderBytes: 16 << 10, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		q := r.URL.Query()
		if r.Method != "GET" || r.Host != l.Addr().String() || r.URL.EscapedPath() != "/auth/callback" || len(q["state"]) != 1 || q.Get("state") != state {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		code := q.Get("code")
		if len(q["code"]) != 1 || q.Has("error") || len(code) > 4096 {
			code = ""
		}
		accepted := false
		accept.Do(func() {
			accepted = true
			_, _ = io.WriteString(w, "Burrow · Return to the application.")
			result <- code
		})
		if !accepted {
			w.WriteHeader(http.StatusGone)
		}
	})}
	done := make(chan struct{})
	go func() { defer close(done); _ = srv.Serve(l) }()
	defer func() {
		shutdown, finish := context.WithTimeout(context.Background(), time.Second)
		defer finish()
		if srv.Shutdown(shutdown) != nil {
			_ = srv.Close()
		}
		<-done
	}()
	launch(c.source.Site + authorizePath + "?" + query.Encode())
	var code string
	select {
	case <-ctx.Done():
		return Limits{}, ctx.Err()
	case <-done:
		return Limits{}, errcode.New("jmsCallbackUnavailable")
	case code = <-result:
		if code == "" {
			return Limits{}, ErrLogin
		}
	}
	var token tokenReply
	form := url.Values{"grant_type": {"authorization_code"}, "code": {code}, "client_id": {c.source.ClientID}, "redirect_uri": {redirect}, "code_verifier": {verifier}}
	if err := c.core(ctx, tokenPath, "", nil, form, &token); err != nil {
		return Limits{}, err
	}
	if !token.valid() {
		return Limits{}, ErrLogin
	}
	c.applyToken(token)
	c.desktopPolicy = token.Policy != nil || token.Session != nil || token.Receipt != ""
	c.oauth.started = time.Now()
	var limits Limits
	if c.desktopPolicy {
		limits, err = c.CheckLogin(ctx)
		if err != nil {
			return Limits{}, err
		}
	}
	if token.Policy != nil && (token.Policy.Reauth == nil || *token.Policy.Reauth) {
		limits.Reauth = true
	}
	if err = c.loadIdentity(ctx); err != nil {
		return Limits{}, err
	}
	return limits, nil
}

// Revoke addresses only the issuing Core. The desktop policy endpoint
// revokes the session family. Public clients use RFC 7009 form credentials.
func (c *Client) Revoke(ctx context.Context, appExit bool) error {
	if !asset.JumpServerOAuth {
		return nil
	}
	c.refreshMu.Lock()
	access, refresh := c.token, c.revokeToken
	c.refreshMu.Unlock()
	if !c.source.OAuth() || access == "" {
		return nil
	}
	if c.desktopPolicy {
		reason := "logout"
		if appExit {
			reason = "app_exit"
		}
		if err := c.core(ctx, sessionRevoke, "", nil, map[string]string{"reason": reason}, nil); err == nil {
			return nil
		}
	}
	token, hint := refresh, "refresh_token"
	if token == "" {
		token, hint = access, "access_token"
	}
	// Do not put an expired bearer or session receipt on the public request.
	public := Client{source: c.source, http: c.http}
	return public.core(ctx, oauthRevoke, "", nil, url.Values{
		"client_id": {c.source.ClientID}, "token_type_hint": {hint}, "token": {token},
	}, nil)
}
