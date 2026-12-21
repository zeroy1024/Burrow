package jumpserver

import (
	"context"
	"net"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/coder/websocket"
	"github.com/zeroy1024/Burrow/core/domain/asset"
	"github.com/zeroy1024/Burrow/core/domain/errcode"
)

type grant struct {
	ID, Protocol, Account string
	Asset, User           struct{ ID string }
	Org                   string `json:"org_id"`
	Method                string `json:"connect_method"`
	Active                bool   `json:"is_active"`
	Expired               bool   `json:"is_expired"`
	NeedsSetup            bool   `json:"account_preparation_required"`
	FaceToken             string `json:"face_monitor_token"`
	ACL                   struct {
		Requirements map[string]string
		Steps        []string
		Cancelled    bool
		Error        string
		FaceOnline   bool              `json:"face_online"`
		MFA          []asset.MFAMethod `json:"mfa_methods"`
		Reviewers    []struct{ Name, Username string }
	}
}

func (g *grant) next() (string, error) {
	if !asset.ValidID(g.ID) || g.Expired || g.ACL.Cancelled || g.ACL.Error != "" {
		return "", errcode.New("jmsDenied")
	}
	if g.ACL.FaceOnline || g.FaceToken != "" || g.NeedsSetup {
		return "", errcode.New("jmsUnsupportedCheck")
	}
	for _, state := range g.ACL.Requirements {
		if state != "passed" && state != "pending" && state != "running" {
			return "", errcode.New("jmsDenied")
		}
	}
	for _, step := range append(g.ACL.Steps, "reason", "mfa", "review") {
		switch g.ACL.Requirements[step] {
		case "pending", "running":
			if step == "reason" || step == "mfa" || step == "review" {
				return step, nil
			}
			return "", errcode.New("jmsUnsupportedCheck")
		}
	}
	for _, state := range g.ACL.Requirements {
		if state != "passed" {
			return "", errcode.New("jmsUnsupportedCheck")
		}
	}
	if !g.Active {
		return "", errcode.New("jmsDenied")
	}
	return "", nil
}

// Challenge handlers are scoped to one pane and canceled with it.
type Challenge func(context.Context, asset.Challenge) (string, error)

func (g *grant) matches(id string, target candidate) bool {
	ref := target.Ref
	return g.ID == id && g.Org == ref.OrgID && g.Protocol == ref.Protocol && g.Method == target.method &&
		g.Asset.ID == ref.AssetID && g.Account == ref.AccountID && g.User.ID == ref.IdentityID
}

func chooseMFA(ctx context.Context, methods []asset.MFAMethod, prompt Challenge) (asset.MFAMethod, error) {
	var empty asset.MFAMethod
	if len(methods) == 0 || len(methods) > 32 {
		return empty, errcode.New("jmsUnsupportedCheck")
	}
	seen := make(map[string]bool)
	for i, m := range methods {
		if !asset.ValidID(m.Value) || seen[m.Value] || len(m.Label) > 256 {
			return empty, errcode.New("jmsInvalidReply")
		}
		seen[m.Value] = true
		if m.Label == "" {
			methods[i].Label = m.Value
		}
	}
	if len(methods) == 1 && !methods[0].Send {
		return methods[0], nil
	}
	// Sending an email/SMS is a separate, explicit action. Never select a
	// challenge backend merely because it was first in the response.
	value, err := prompt(ctx, asset.Challenge{Step: "method", Methods: slices.Clone(methods)})
	if err != nil {
		return empty, err
	}
	for _, m := range methods {
		if m.Value == value {
			return m, nil
		}
	}
	return empty, errcode.New("jmsDenied")
}

func (c *Client) mfa(ctx context.Context, g grant, target candidate, path string, prompt Challenge) (string, string, error) {
	method, err := chooseMFA(ctx, g.ACL.MFA, prompt)
	if err != nil {
		return "", "", err
	}
	if method.Send {
		var next grant
		payload := map[string]any{"step": "mfa", "mfa_type": method.Value, "mfa_send": true}
		if err = c.core(ctx, path, target.Ref.OrgID, nil, payload, &next); err != nil {
			return "", "", err
		}
		step, err := next.next()
		if err != nil {
			return "", "", err
		}
		if !next.matches(g.ID, target) || step != "mfa" || !slices.ContainsFunc(next.ACL.MFA, func(m asset.MFAMethod) bool { return m.Value == method.Value && m.Send }) {
			return "", "", errcode.New("jmsDenied")
		}
	}
	code, err := prompt(ctx, asset.Challenge{Step: "mfa", Method: method.Value})
	if err != nil {
		return "", "", err
	}
	code = strings.TrimSpace(code)
	if code == "" || len(code) > 1024 {
		return "", "", errcode.New("jmsDenied")
	}
	return method.Value, code, nil
}

func (c *Client) authorize(ctx context.Context, selected candidate, prompt Challenge) (string, error) {
	ref := selected.Ref
	body := map[string]any{"asset": ref.AssetID, "account": ref.AccountID, "protocol": ref.Protocol, "connect_method": selected.method, "connect_options": map[string]any{}}
	var g grant
	if err := c.core(ctx, grantsPath, ref.OrgID, url.Values{"acl_stepwise": {"true"}}, body, &g); err != nil {
		return "", err
	}
	if !asset.ValidID(g.ID) {
		return "", errcode.New("jmsInvalidReply")
	}
	id := g.ID
	path := grantsPath + id + "/acl/"
	pending := false
	defer func() {
		if pending {
			cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
			defer cancel()
			_ = c.core(cleanup, path, ref.OrgID, nil, map[string]bool{"cancel": true}, nil)
		}
	}()
	submitted := map[string]bool{}
	for {
		if !g.matches(id, selected) {
			return "", errcode.New("jmsDenied")
		}
		step, err := g.next()
		if err != nil {
			return "", err
		}
		if step == "" {
			pending = false
			return id, nil
		}
		pending = true
		if prompt == nil {
			return "", errcode.New("jmsUnsupportedCheck")
		}
		input := map[string]string{"step": step}
		if submitted[step] && step != "review" {
			return "", errcode.New("jmsDenied")
		}
		switch step {
		case "review":
			if !submitted[step] {
				request := asset.Challenge{Step: step}
				for _, person := range g.ACL.Reviewers {
					name := person.Name
					if name == "" {
						name = person.Username
					}
					if name != "" && len(name) <= 256 && len(request.Reviewers) < 12 {
						request.Reviewers = append(request.Reviewers, name)
					}
				}
				if _, err = prompt(ctx, request); err != nil {
					return "", err
				}
			} else {
				select {
				case <-time.After(2 * time.Second):
				case <-ctx.Done():
					return "", ctx.Err()
				}
			}
		case "reason":
			value, err := prompt(ctx, asset.Challenge{Step: step})
			if err != nil {
				return "", err
			}
			input["reason"] = strings.TrimSpace(value)
			if input["reason"] == "" || utf8.RuneCountInString(input["reason"]) > 4096 {
				return "", errcode.New("jmsDenied")
			}
		case "mfa":
			input["mfa_type"], input["mfa_code"], err = c.mfa(ctx, g, selected, path, prompt)
			if err != nil {
				return "", err
			}
		}
		submitted[step] = true
		g = grant{}
		if err = c.core(ctx, path, ref.OrgID, nil, input, &g); err != nil {
			return "", err
		}
	}
}

type endpoint struct {
	Value, Host string
	Port        int
	HTTPSPort   *int `json:"https_port"`
}

func (c *Client) trustedBase(ep endpoint) (string, error) {
	// A smart endpoint can name another server. A separately trusted origin
	// must be configured locally before sending even a short-lived ticket.
	site, _ := url.Parse(c.source.Site)
	target := site.Host
	if ep.Value != "" {
		parsed, err := url.Parse(ep.Value)
		if err != nil || parsed.Scheme != "https" || parsed.Hostname() == "" || parsed.User != nil {
			return "", errcode.New("jmsUntrustedEndpoint")
		}
		target = parsed.Host
	} else {
		host, port := site.Hostname(), ep.Port
		if ep.Host != "" {
			host = strings.Trim(ep.Host, "[]")
		}
		if ep.HTTPSPort != nil {
			port = *ep.HTTPSPort
		}
		if port < 0 || port > 65535 {
			return "", errcode.New("jmsUntrustedEndpoint")
		}
		if port == 0 && host == site.Hostname() {
			target = site.Host
		} else {
			if port == 0 {
				port = 443
			}
			target = net.JoinHostPort(host, strconv.Itoa(port))
		}
	}
	for _, base := range []string{c.source.Site, c.source.Connector} {
		if base == "" {
			continue
		}
		u, _ := url.Parse(base)
		if strings.EqualFold(strings.TrimSuffix(u.Host, ":443"), strings.TrimSuffix(target, ":443")) {
			return base, nil
		}
	}
	return "", errcode.New("jmsUntrustedEndpoint")
}

// Connect re-resolves grants on each split/reconnect. Never forward a bearer
// token to a WebSocket URL or follow redirects between connector origins.
func (c *Client) Connect(ctx context.Context, ref asset.Ref, width, height int, prompt Challenge) (*websocket.Conn, asset.Choice, error) {
	var empty asset.Choice
	if err := c.checkRef(ref); err != nil {
		return nil, empty, err
	}
	choices, err := c.candidates(ctx, ref.OrgID, ref.AssetID)
	if err != nil {
		return nil, empty, err
	}
	var selected candidate
	for _, choice := range choices {
		if choice.Ref == ref {
			selected = choice
			break
		}
	}
	if selected.method == "" {
		return nil, empty, errcode.New("jmsDenied")
	}
	id, err := c.authorize(ctx, selected, prompt)
	if err != nil {
		return nil, empty, err
	}
	var ep endpoint
	q := url.Values{"asset_id": {ref.AssetID}, "protocol": {"https"}, "token": {id}}
	if err = c.core(ctx, "/api/v1/terminal/endpoints/smart/", ref.OrgID, q, nil, &ep); err != nil {
		return nil, empty, err
	}
	base, err := c.trustedBase(ep)
	if err != nil {
		return nil, empty, err
	}
	var response struct{ Ticket string }
	if err = c.request(ctx, base, "/koko/api/connect-ticket/", ref.OrgID, nil, map[string]string{"org_id": ref.OrgID, "token_id": id}, &response); err != nil {
		return nil, empty, err
	}
	if response.Ticket == "" || len(response.Ticket) > 4096 {
		return nil, empty, errcode.New("jmsInvalidReply")
	}
	wsPath, protocol := "/koko/ws/terminal/", "JMS-KOKO"
	query := url.Values{"ticket": {response.Ticket}, "token": {id}}
	if ref.Protocol != "ssh" {
		wsPath, protocol = "/koko/lion/ws/connect/", "guacamole"
		query.Set("TOKEN_ID", id)
		query.Set("GUAC_WIDTH", strconv.Itoa(width))
		query.Set("GUAC_HEIGHT", strconv.Itoa(height))
		query.Set("GUAC_DPI", "96")
		query["GUAC_IMAGE"] = []string{"image/png", "image/jpeg"}
	}
	addr := "wss" + strings.TrimPrefix(base, "https") + wsPath + "?" + query.Encode()
	setup, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	ws, _, err := websocket.Dial(setup, addr, &websocket.DialOptions{HTTPClient: c.http, Subprotocols: []string{protocol}})
	if err != nil {
		if ctx.Err() != nil {
			return nil, empty, ctx.Err()
		}
		return nil, empty, errcode.New("jmsWebSocket")
	}
	if ws.Subprotocol() != protocol {
		ws.CloseNow()
		return nil, empty, errcode.New("jmsWebSocket")
	}
	return ws, selected.Choice, nil
}
