// Package jumpserver implements the user-facing Core and connector APIs.
// A Client belongs to exactly one login, HTTPS origin and frozen route.
package jumpserver

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/zeroy1024/Burrow/core/domain/asset"
	"github.com/zeroy1024/Burrow/core/domain/errcode"
)

const (
	authorizePath = "/core/auth/oauth2-provider/authorize/"
	tokenPath     = "/core/auth/oauth2-provider/token/"
	sessionPath   = "/api/v1/authentication/client-login-session/status/"
	sessionRevoke = "/api/v1/authentication/client-login-session/revoke/"
	oauthRevoke   = "/core/auth/oauth2-provider/revoke/"
	assetsPath    = "/api/v1/perms/users/self/assets/"
	grantsPath    = "/api/v1/authentication/connection-token/"
	maxReply      = 4 << 20
)

type Dial func(context.Context, string, string) (net.Conn, error)

type Client struct {
	source        asset.Source
	http          *http.Client
	refreshMu     sync.Mutex
	oauth         oauthRuntime
	token         string
	revokeToken   string
	receipt       string
	desktopPolicy bool
	identity      asset.Identity
	expires       time.Time
}

func New(source asset.Source, dial Dial) (*Client, error) {
	if source.Validate() != nil || (!asset.JumpServerOAuth && source.OAuth()) {
		return nil, errcode.New("jmsInvalidSource")
	}
	source.Site = strings.TrimSuffix(source.Site, "/")
	source.Connector = strings.TrimSuffix(source.Connector, "/")
	if dial == nil {
		return nil, errcode.New("jmsNetwork")
	}
	transport := &http.Transport{
		DialContext: dial, TLSHandshakeTimeout: 15 * time.Second,
		ResponseHeaderTimeout: 30 * time.Second, IdleConnTimeout: 60 * time.Second,
		MaxIdleConnsPerHost: 4, MaxResponseHeaderBytes: 1 << 20,
	}
	return &Client{source: source, http: &http.Client{Transport: transport, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}, nil
}
func (c *Client) Close() { c.http.CloseIdleConnections() }

// Transport errors and response bodies can contain tickets, private server
// details or query strings. Keep only a safe status and cancellation cause.
func (c *Client) request(ctx context.Context, base, path, org string, query url.Values, body any, out any) error {
	ctx, cancel := context.WithTimeout(ctx, 35*time.Second)
	defer cancel()
	method := http.MethodGet
	if body != nil {
		method = http.MethodPost
	}
	return c.do(ctx, method, base, path, org, query, body, out)
}
func (c *Client) do(ctx context.Context, method, base, path, org string, query url.Values, body, out any) error {
	mime := ""
	var data io.Reader
	if body != nil {
		if form, ok := body.(url.Values); ok {
			data = strings.NewReader(form.Encode())
			mime = "application/x-www-form-urlencoded"
		} else {
			buf, err := json.Marshal(body)
			if err != nil {
				return err
			}
			data = bytes.NewReader(buf)
			mime = "application/json"
		}
	}
	req, err := http.NewRequestWithContext(ctx, method, base+path, data)
	if err != nil {
		return errcode.New("jmsInvalidSource")
	}
	req.URL.RawQuery = query.Encode()
	req.Header.Set("Accept", "application/json")
	if mime != "" {
		req.Header.Set("Content-Type", mime)
	}
	if org != "" {
		req.Header.Set("X-JMS-ORG", org)
	}
	token, receipt, err := c.credentials(ctx, !asset.JumpServerOAuth || path != sessionRevoke)
	if err != nil {
		return err
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
		if asset.JumpServerOAuth && receipt != "" && base == c.source.Site {
			req.Header.Set("X-JMS-Client-Login-Session", receipt)
		}
	}
	resp, err := c.http.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return errcode.New("jmsNetwork")
	}
	defer resp.Body.Close()
	if (resp.StatusCode == 400 || resp.StatusCode == 401) && (path == loginPath || path == verifyPath) {
		return errcode.New("jmsLoginFailed")
	}
	if asset.JumpServerOAuth && path == tokenPath && resp.StatusCode == http.StatusBadRequest {
		var failure struct{ Error string }
		if json.NewDecoder(io.LimitReader(resp.Body, 8192)).Decode(&failure) == nil && (failure.Error == "invalid_grant" || failure.Error == "invalid_client") {
			return ErrLogin
		}
	}
	if resp.StatusCode == 401 {
		return ErrLogin
	}
	if (resp.StatusCode == http.StatusForbidden || resp.StatusCode == http.StatusNotFound) && strings.HasPrefix(path, assetsPath) && path != assetsPath {
		return ErrAssetUnavailable
	}
	if resp.StatusCode == 403 {
		return errcode.New("jmsDenied")
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return errcode.Errorf("jmsHTTP", resp.StatusCode)
	}
	if out == nil {
		return nil
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxReply+1))
	if err != nil || len(raw) > maxReply || json.Unmarshal(raw, out) != nil {
		return errcode.New("jmsInvalidReply")
	}
	return nil
}

func (c *Client) core(ctx context.Context, path, org string, query url.Values, body, out any) error {
	return c.request(ctx, c.source.Site, path, org, query, body, out)
}

var ErrAssetUnavailable = asset.ErrAssetUnavailable
var ErrLogin = asset.ErrLogin

func (c *Client) Identity() asset.Identity {
	i := c.identity
	i.Organizations = slices.Clone(i.Organizations)
	return i
}
func (c *Client) Expires() time.Time {
	c.refreshMu.Lock()
	defer c.refreshMu.Unlock()
	return c.expires
}
func (c *Client) allowsOrg(org string) bool {
	return asset.ValidID(org) && slices.ContainsFunc(c.identity.Organizations, func(o asset.Organization) bool { return o.ID == org })
}
func (c *Client) checkRef(ref asset.Ref) error {
	if ref.Validate() != nil || c.source.ID != ref.SourceID || c.identity.ID != ref.IdentityID || !c.allowsOrg(ref.OrgID) {
		return errcode.New("jmsDenied")
	}
	return nil
}

// Load identity and organization membership before publishing the client.
func (c *Client) loadIdentity(ctx context.Context) error {
	var user struct{ ID, Name, Username string }
	if err := c.core(ctx, "/api/v1/users/profile/", "", nil, nil, &user); err != nil {
		return err
	}
	if !asset.ValidID(user.ID) {
		return ErrLogin
	}
	if user.Name == "" {
		user.Name = user.Username
	}
	var memberships struct {
		Orgs json.RawMessage `json:"workbench_orgs"`
	}
	if err := c.core(ctx, "/api/v1/users/profile/permissions/", "", nil, nil, &memberships); err != nil {
		return err
	}
	var orgs []asset.Organization
	if json.Unmarshal(memberships.Orgs, &orgs) != nil {
		var page struct{ Results, Data []asset.Organization }
		if json.Unmarshal(memberships.Orgs, &page) != nil {
			return errcode.New("jmsInvalidReply")
		}
		orgs = page.Results
		if len(orgs) == 0 {
			orgs = page.Data
		}
	}
	seen := map[string]bool{}
	for _, org := range orgs {
		if !asset.ValidID(org.ID) || seen[org.ID] {
			return errcode.New("jmsInvalidReply")
		}
		seen[org.ID] = true
	}
	if len(orgs) == 0 {
		return errcode.New("jmsNoOrganizations")
	}
	c.identity = asset.Identity{ID: user.ID, Name: user.Name, Organizations: orgs}
	return nil
}

func LoginRequired(err error) bool { return errors.Is(err, ErrLogin) }
