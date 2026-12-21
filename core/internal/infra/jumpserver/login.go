package jumpserver

import (
	"context"
	"net/http"
	"net/http/cookiejar"
	"strings"
	"time"

	"github.com/zeroy1024/Burrow/core/domain/asset"
	"github.com/zeroy1024/Burrow/core/domain/errcode"
)

const (
	loginPath  = "/api/v1/authentication/auth/"
	verifyPath = "/api/v1/authentication/mfa/verify/"
	reviewPath = "/api/v1/authentication/login-confirm-ticket/status/"
)

type loginReply struct {
	Token, Keyword, Error, Msg string
	Expiry                     string `json:"date_expired"`
	Data                       struct{ Choices []string }
	User                       struct{ ID string }
}

// Login keeps the Core session cookie only for this challenge sequence.
// Neither that cookie nor the password is sent to a connector.
func (c *Client) Login(ctx context.Context, password string, prompt Challenge) error {
	if c.source.OAuth() || c.token != "" || c.source.Username == "" || password == "" {
		return errcode.New("jmsCredentialsRequired")
	}
	ctx, cancel := context.WithTimeout(ctx, 4*time.Minute)
	defer cancel()
	jar, err := cookiejar.New(nil)
	if err != nil {
		return err
	}
	auth := Client{source: c.source, http: &http.Client{Transport: c.http.Transport, CheckRedirect: c.http.CheckRedirect, Jar: jar}}
	body := map[string]string{"username": c.source.Username, "password": password}
	var verified, approved bool
	for {
		var r loginReply
		if err := auth.core(ctx, loginPath, "", nil, body, &r); err != nil {
			return err
		}
		// Core retains the verified identity for MFA and login approval.
		body = map[string]string{}
		switch r.Error {
		case "mfa_required":
			if verified || prompt == nil {
				return errcode.New("jmsUnsupportedCheck")
			}
			if err := auth.loginMFA(ctx, r.Data.Choices, prompt); err != nil {
				return err
			}
			verified = true
		case "login_confirm_wait":
			if approved {
				return errcode.New("jmsInvalidReply")
			}
			if err := auth.loginReview(ctx, prompt); err != nil {
				return err
			}
			approved = true
		case "":
			expiry, err := time.Parse("2006/01/02 15:04:05 -0700", r.Expiry)
			if err != nil {
				expiry, err = time.Parse(time.RFC3339, r.Expiry)
			}
			if err != nil || !expiry.After(time.Now()) || r.Keyword != "Bearer" || !asset.ValidID(r.Token) || !asset.ValidID(r.User.ID) {
				return errcode.New("jmsInvalidReply")
			}
			signed := Client{source: c.source, http: c.http, token: r.Token, expires: expiry}
			if err := signed.loadIdentity(ctx); err != nil {
				return err
			}
			if signed.identity.ID != r.User.ID {
				return ErrLogin
			}
			c.token, c.expires, c.identity = signed.token, signed.expires, signed.identity
			return nil
		default:
			return errcode.New("jmsLoginFailed")
		}
	}
}

func (c *Client) loginMFA(ctx context.Context, choices []string, prompt Challenge) error {
	var methods []asset.MFAMethod
	for _, id := range choices {
		switch id {
		case "otp", "sms", "email":
			methods = append(methods, asset.MFAMethod{Value: id, Label: strings.ToUpper(id), Send: id != "otp"})
		}
	}
	method, err := chooseMFA(ctx, methods, prompt)
	if err != nil {
		return err
	}
	if method.Send {
		if err := c.core(ctx, "/api/v1/authentication/mfa/send-code/", "", nil, map[string]string{"type": method.Value}, nil); err != nil {
			return err
		}
	}
	code, err := prompt(ctx, asset.Challenge{Step: "mfa", Method: method.Value})
	if err != nil {
		return err
	}
	if code == "" || len(code) > 256 {
		return errcode.New("jmsLoginFailed")
	}
	var reply loginReply
	if err := c.core(ctx, verifyPath, "", nil, map[string]string{"type": method.Value, "code": code}, &reply); err != nil {
		return err
	}
	if reply.Msg != "ok" || reply.Error != "" {
		return errcode.New("jmsLoginFailed")
	}
	return nil
}

func (c *Client) loginReview(ctx context.Context, prompt Challenge) error {
	pending := true
	defer func() {
		if pending {
			cleanup, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			_ = c.do(cleanup, http.MethodDelete, c.source.Site, reviewPath, "", nil, nil, nil)
		}
	}()
	if prompt != nil {
		if _, err := prompt(ctx, asset.Challenge{Step: "review"}); err != nil {
			return err
		}
	}
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
		var r loginReply
		if err := c.core(ctx, reviewPath, "", nil, nil, &r); err != nil {
			return err
		}
		if r.Error == "login_confirm_wait" {
			continue
		}
		if r.Error != "" || r.Msg != "ok" {
			return errcode.New("jmsDenied")
		}
		pending = false
		return nil
	}
}
