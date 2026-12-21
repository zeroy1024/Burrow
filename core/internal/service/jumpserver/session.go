// Package jumpserver owns a signed-in site's lifetime. The app supplies the
// frozen transport and releases it when the login ends.
package jumpserver

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/zeroy1024/Burrow/core/domain/asset"
	"github.com/zeroy1024/Burrow/core/domain/errcode"
	remote "github.com/zeroy1024/Burrow/core/domain/remote"
	api "github.com/zeroy1024/Burrow/core/internal/infra/jumpserver"
	"github.com/zeroy1024/Burrow/core/internal/infra/koko"
	"github.com/zeroy1024/Burrow/core/internal/infra/lion"
)

type Session struct {
	client     *api.Client
	ctx        context.Context
	cancel     context.CancelFunc
	started    time.Time
	lastAction atomic.Int64
	ready      atomic.Bool
	// Concurrent opens may need the login to cancel their pending approval.
	// Let them finish that cancellation before revoking the OAuth grant.
	grantMu  sync.RWMutex
	explicit atomic.Bool
	released chan error
	recentMu sync.Mutex
	recent   []asset.Item
}

// Parent outlives interactive authentication. Canceling an in-flight login must
// not leave a live, unpublished client in the registry.
func New(parent context.Context, client *api.Client, release func()) *Session {
	ctx, cancel := context.WithCancel(parent)
	s := &Session{ctx: ctx, cancel: cancel, client: client, released: make(chan error, 1)}
	context.AfterFunc(ctx, func() {
		// Cancel the panes immediately. Keep the original route just long
		// enough to revoke the last grant, including an interrupted login.
		s.grantMu.Lock()
		var err error
		if asset.JumpServerOAuth && (s.explicit.Load() || !client.Persistent()) {
			revoke, finish := context.WithTimeout(context.Background(), 3*time.Second)
			err = client.Revoke(revoke, !s.explicit.Load())
			finish()
		}
		client.Close()
		s.grantMu.Unlock()
		release()
		s.released <- err
		close(s.released)
	})
	return s
}
func (s *Session) WhenClosed(fn func())  { context.AfterFunc(s.ctx, fn) }
func (s *Session) Done() <-chan struct{} { return s.ctx.Done() }
func (s *Session) Close()                { s.cancel() }
func (s *Session) SignOut(explicit bool) <-chan error {
	s.explicit.Store(explicit)
	s.Close()
	return s.released
}
func (s *Session) Active() bool { return s != nil && s.ready.Load() && s.ctx.Err() == nil }
func (s *Session) Identity() asset.Identity {
	if !s.Active() {
		return asset.Identity{}
	}
	return s.client.Identity()
}
func (s *Session) Touch() {
	if s.Active() {
		s.lastAction.Store(int64(time.Since(s.started)))
	}
}

// Each request is canceled by either the caller or the site login.
func (s *Session) link(parent context.Context) (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithCancel(parent)
	stop := context.AfterFunc(s.ctx, cancel)
	return ctx, func() { stop(); cancel() }
}

type Authentication struct {
	Password string
	Prompt   Challenge
	Launch   func(string)
	Saved    *api.OAuthState
	Save     api.OAuthSave
}

func (s *Session) Login(ctx context.Context, auth Authentication) error {
	s.grantMu.Lock()
	defer s.grantMu.Unlock()
	if s.ctx.Err() != nil {
		return context.Canceled
	}
	linked, finish := s.link(ctx)
	defer finish()
	var limits api.Limits
	var err error
	if !asset.JumpServerOAuth && (auth.Launch != nil || auth.Save != nil || auth.Saved != nil) {
		s.Close()
		return api.ErrLogin
	}
	if asset.JumpServerOAuth && auth.Saved != nil {
		limits, err = s.client.RestoreOAuth(linked, *auth.Saved, auth.Save)
		if api.LoginRequired(err) && auth.Save != nil {
			if e := auth.Save(nil); e != nil {
				err = e
			}
		}
	} else if asset.JumpServerOAuth && auth.Launch != nil {
		limits, err = s.client.LoginOAuth(linked, auth.Launch)
		if err == nil {
			limits, err = s.client.BeginPersistence(linked, limits, auth.Save)
		}
	} else {
		err = s.client.Login(linked, auth.Password, auth.Prompt)
	}
	if err != nil {
		s.Close()
		return err
	}
	if linked.Err() != nil || s.ctx.Err() != nil {
		s.Close()
		return context.Canceled
	}
	s.started = time.Now()
	if asset.JumpServerOAuth && auth.Saved != nil {
		s.started = auth.Saved.Started
		s.lastAction.Store(int64(auth.Saved.LastAction.Sub(auth.Saved.Started)))
	}
	s.ready.Store(true)
	go s.monitor(limits)
	return nil
}

func (s *Session) deadline(limits api.Limits) time.Time {
	// Access expiry is a hard deadline only without refresh credentials.
	var end time.Time
	earlier := func(t time.Time) {
		if !t.IsZero() && (end.IsZero() || t.Before(end)) {
			end = t
		}
	}
	if s.client.RefreshAt().IsZero() {
		earlier(s.client.Expires())
	}
	if limits.Max > 0 {
		earlier(s.started.Add(limits.Max))
	}
	earlier(limits.Deadline)
	if limits.Idle > 0 {
		earlier(s.started.Add(time.Duration(s.lastAction.Load()) + limits.Idle))
	}
	return end
}

func (s *Session) monitor(limits api.Limits) {
	defer s.Close()
	for {
		now := time.Now()
		deadline := s.deadline(limits)
		next := now.Add(time.Minute)
		if renew := s.client.RefreshAt(); !renew.IsZero() && renew.Before(next) {
			next = renew
		}
		if !deadline.IsZero() && deadline.Before(next) {
			next = deadline
		}
		select {
		case <-s.ctx.Done():
			return
		case <-time.After(time.Until(next)):
		}
		deadline = s.deadline(limits)
		if !deadline.IsZero() && !deadline.After(time.Now()) {
			_ = s.client.ForgetOAuth()
			return
		}
		if deadline.IsZero() {
			deadline = time.Now().Add(time.Minute)
		}
		ctx, cancel := context.WithDeadline(s.ctx, deadline)
		updated, err := s.client.CheckLogin(ctx)
		if err == nil {
			updated, err = s.client.UpdatePersistence(ctx, updated, s.started.Add(time.Duration(s.lastAction.Load())))
		}
		cancel()
		if err != nil {
			if api.LoginRequired(err) {
				_ = s.client.ForgetOAuth()
			} else if errcode.IsCode(err, "jmsNetwork") && s.client.Persistent() && time.Until(s.client.Expires()) > time.Second {
				// Do not discard a working login on a short network interruption.
				wait := min(5*time.Second, time.Until(s.client.Expires())/2)
				select {
				case <-s.ctx.Done():
					return
				case <-time.After(wait):
					continue
				}
			}
			return
		}
		limits = updated
	}
}

func (s *Session) check(err error) error {
	if api.LoginRequired(err) {
		_ = s.client.ForgetOAuth()
		s.Close()
	}
	if s.ctx.Err() != nil {
		return api.ErrLogin
	}
	return err
}

func (s *Session) remember(choice asset.Choice) {
	ref := choice.Ref
	s.recentMu.Lock()
	defer s.recentMu.Unlock()
	s.recent = slices.DeleteFunc(s.recent, func(item asset.Item) bool { return item.ID == ref.AssetID && item.OrgID == ref.OrgID })
	s.recent = slices.Insert(s.recent, 0, asset.Item{ID: ref.AssetID, OrgID: ref.OrgID, Name: choice.Name, Address: choice.Address, Device: choice.Device, Active: true})
	if len(s.recent) > api.PageSize {
		clear(s.recent[api.PageSize:])
		s.recent = s.recent[:api.PageSize]
	}
}
func (s *Session) forget(org, id string, err error) error {
	if errors.Is(err, api.ErrAssetUnavailable) {
		s.recentMu.Lock()
		s.recent = slices.DeleteFunc(s.recent, func(item asset.Item) bool { return item.ID == id && item.OrgID == org })
		s.recentMu.Unlock()
	}
	return s.check(err)
}

func (s *Session) Browse(ctx context.Context, org string, q asset.Query) (asset.Page, error) {
	if !s.Active() {
		return asset.Page{}, api.ErrLogin
	}
	linked, finish := s.link(ctx)
	defer finish()
	s.Touch()
	if q.Directory == asset.Recent {
		if q.Offset != 0 || q.NodeID != "" || !slices.ContainsFunc(s.Identity().Organizations, func(o asset.Organization) bool { return org == o.ID }) {
			return asset.Page{}, errcode.New("jmsDenied")
		}
		s.recentMu.Lock()
		defer s.recentMu.Unlock()
		var out []asset.Item
		needle := strings.ToLower(q.Search)
		for _, item := range s.recent {
			if (org == item.OrgID || org == asset.AllOrganizations) && strings.Contains(strings.ToLower(item.Name+" "+item.Address), needle) {
				out = append(out, item)
			}
		}
		return asset.Page{Items: out, Total: len(out)}, s.check(linked.Err())
	}
	page, err := s.client.Browse(linked, org, q)
	return page, s.check(err)
}
func (s *Session) Choices(ctx context.Context, org, id string) ([]asset.Choice, error) {
	if !s.Active() {
		return nil, api.ErrLogin
	}
	linked, finish := s.link(ctx)
	defer finish()
	s.Touch()
	choices, err := s.client.Choices(linked, org, id)
	return choices, s.forget(org, id, err)
}

type Terminal struct {
	*koko.Stream
	Choice asset.Choice
	owner  *Session
}

func (t *Terminal) Write(p []byte) (int, error) {
	if t.Policy().State().Active() {
		t.owner.Touch()
	}
	return t.Stream.Write(p)
}

type Challenge = api.Challenge

func (s *Session) Terminal(ctx context.Context, ref asset.Ref, cols, rows int, prompt Challenge, changed func()) (*Terminal, error) {
	if !s.Active() {
		return nil, api.ErrLogin
	}
	s.grantMu.RLock()
	defer s.grantMu.RUnlock()
	if !s.Active() {
		return nil, api.ErrLogin
	}
	if ref.Protocol != "ssh" {
		return nil, errcode.New("remoteUnsupported")
	}
	s.Touch()
	linked, finish := s.link(ctx)
	ws, choice, err := s.client.Connect(linked, ref, cols, rows, prompt)
	if err != nil {
		finish()
		return nil, s.forget(ref.OrgID, ref.AssetID, err)
	}
	stream, err := koko.Open(linked, ws, cols, rows, changed)
	if err != nil {
		finish()
		return nil, s.check(err)
	}
	t := &Terminal{Stream: stream, Choice: choice, owner: s}
	go func() { _ = t.Wait(); finish() }()
	if linked.Err() != nil {
		_ = t.Close()
		return nil, errors.Join(s.check(linked.Err()), stream.Wait())
	}
	s.remember(choice)
	return t, nil
}

// Desktop holds the site-linked cancellation until the owning pane closes.
// The caller never receives an asset address for dialing or a connection token.
type Desktop struct {
	*lion.Client
	Context context.Context
	Choice  asset.Choice
	Policy  *remote.Policy
	finish  context.CancelFunc
}

func (d *Desktop) Close() error { d.finish(); return d.Client.Close() }

func (s *Session) Desktop(ctx context.Context, ref asset.Ref, w, h int, prompt Challenge, changed func()) (*Desktop, error) {
	if !s.Active() {
		return nil, api.ErrLogin
	}
	s.grantMu.RLock()
	defer s.grantMu.RUnlock()
	if !s.Active() {
		return nil, api.ErrLogin
	}
	if (ref.Protocol != "rdp" && ref.Protocol != "vnc") || !remote.ValidSize(w, h) {
		return nil, errcode.New("remoteInvalidOptions")
	}
	s.Touch()
	linked, finish := s.link(ctx)
	ws, choice, err := s.client.Connect(linked, ref, w, h, prompt)
	if err != nil {
		finish()
		return nil, s.forget(ref.OrgID, ref.AssetID, err)
	}
	policy := remote.NewPolicy(changed)
	client, err := lion.Open(linked, ws, ref.Protocol, policy, s.Touch)
	if err != nil {
		finish()
		return nil, s.check(err)
	}
	s.remember(choice)
	return &Desktop{Client: client, Context: linked, Choice: choice, Policy: policy, finish: finish}, nil
}
