package app

import (
	"context"
	"net"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/zeroy1024/Burrow/core/domain/errcode"
	"github.com/zeroy1024/Burrow/core/domain/profile"
	"github.com/zeroy1024/Burrow/core/internal/infra/store"
	"github.com/zeroy1024/Burrow/core/internal/service/catalog"
	"github.com/zeroy1024/Burrow/core/internal/service/conn"
)

type ForwardSnapshot = conn.ForwardSnapshot

const (
	ForwardStopped   = conn.ForwardStopped
	ForwardListening = conn.ForwardListening
)

func forwardingHost(cat *catalog.Service, endpoint profile.Endpoint) (HostRecord, bool) {
	if endpoint.ID == "" {
		return HostRecord{}, false
	}
	rec, ok := cat.HostByID(endpoint.ID)
	if !ok {
		return HostRecord{}, false
	}
	saved := rec.Endpoint
	if saved.Protocol == "" && saved.Host == endpoint.Host && saved.Port == endpoint.Port && saved.User == endpoint.User {
		return rec, true
	}
	return HostRecord{}, false
}

func (a *App) SavedForwardRules(endpoint profile.Endpoint) []profile.ForwardRule {
	rec, ok := forwardingHost(a.catalog, endpoint)
	if !ok || rec.Endpoint.SSH == nil {
		return nil
	}
	return slices.Clone(rec.Endpoint.SSH.Forwards)
}

func (a *App) SavedForwardSnapshots(endpoint profile.Endpoint) []ForwardSnapshot {
	rules := a.SavedForwardRules(endpoint)
	rows := make([]ForwardSnapshot, 0, len(rules))
	for _, rule := range rules {
		rows = append(rows, ForwardSnapshot{
			Rule:   rule,
			Saved:  true,
			Status: ForwardStopped,
		})
	}
	return rows
}

func (a *App) CanSaveForward(endpoint profile.Endpoint) bool {
	_, ok := forwardingHost(a.catalog, endpoint)
	return ok
}

func (a *App) ForwardSnapshots(groupID string) []ForwardSnapshot {
	return a.conn.ForwardSnapshots(conn.ScopeTerminal, groupID)
}

func (a *App) StartForward(groupID string, rule profile.ForwardRule, saved bool) error {
	_, err := a.conn.StartForward(conn.ScopeTerminal, groupID, rule, saved)
	return err
}

func (a *App) StopForward(groupID, ruleID string) error {
	return a.conn.StopForward(conn.ScopeTerminal, groupID, ruleID)
}

func (a *App) TestForward(ctx context.Context, groupID, ruleID, overrideTarget string) error {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	return a.conn.TestForward(ctx, conn.ScopeTerminal, groupID, ruleID, overrideTarget)
}

func (a *App) SaveForward(ctx context.Context, endpoint profile.Endpoint, before, after *profile.ForwardRule) error {
	return a.editCatalog(ctx, func(draft *catalog.Service) (*store.VaultChanges, error) {
		rec, ok := forwardingHost(draft, endpoint)
		if !ok {
			return nil, errcode.New("forwardSavedHostChanged")
		}
		ep := profile.CloneEndpoint(rec.Endpoint)
		profile.InitializeEndpoint(&ep)
		options := *ep.SSH
		options.Forwards = slices.Clone(options.Forwards)
		if before != nil {
			position := slices.IndexFunc(options.Forwards, func(rule profile.ForwardRule) bool { return rule.ID == before.ID })
			if position < 0 || options.Forwards[position] != *before {
				return nil, errcode.New("forwardSavedRuleChanged")
			}
			options.Forwards = slices.Delete(options.Forwards, position, position+1)
			if after != nil {
				options.Forwards = slices.Insert(options.Forwards, position, *after)
			}
		} else if after != nil {
			options.Forwards = append(options.Forwards, *after)
		}
		ep.SSH = &options

		_, err := draft.UpsertHost(HostRecord{ID: ep.ID, Endpoint: ep}, "")
		return nil, err
	})
}

type ForwardInput struct {
	Name, Listen, Port, Target, TargetPort string
	SOCKS                                  bool
}

func (in ForwardInput) TestAddress() (string, error) {
	port, _ := strconv.Atoi(strings.TrimSpace(in.TargetPort))
	address, err := profile.ForwardTarget(in.Target, port)
	if err != nil {
		return "", errcode.New("forwardInvalidTarget")
	}
	return address, nil
}

func (in ForwardInput) Rule() (profile.ForwardRule, error) {
	port, _ := strconv.Atoi(strings.TrimSpace(in.Port))
	rule := profile.ForwardRule{Name: strings.TrimSpace(in.Name), ListenHost: strings.TrimSpace(in.Listen), LocalPort: port, SOCKS: in.SOCKS}
	if rule.ListenHost == "" {
		return rule, errcode.New("forwardInvalidListenHost")
	}
	bind, err := rule.BindAddress()
	if err != nil {
		return rule, err
	}
	rule.ListenHost = bind.Addr().String()
	if !rule.SOCKS {
		address, err := in.TestAddress()
		if err != nil {
			return rule, err
		}
		host, port, err := net.SplitHostPort(address)
		if err != nil {
			return rule, errcode.New("forwardInvalidTarget")
		}
		rule.TargetHost = host
		rule.TargetPort, _ = strconv.Atoi(port)
	}
	_, err = rule.Target()
	return rule, err
}

type ForwardChange struct {
	Endpoint profile.Endpoint
	GroupID  string
	Previous *ForwardSnapshot
	Input    *ForwardInput
	Save     bool
}

func (a *App) ForwardGroupLive(groupID string) bool {
	services, ok := a.conn.ShellServices(conn.ScopeTerminal, groupID)
	return ok && services.Context().Err() == nil
}

// ApplyForward writes any saved-rule change before updating the running group.
// Applied stays true if persistence or row creation succeeded but starting
// the listener failed. Retry that row instead of adding another rule.
func (a *App) ApplyForward(ctx context.Context, change ForwardChange) (applied bool, err error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	if change.Input == nil && change.Previous == nil {
		return false, errcode.New("forwardSavedRuleChanged")
	}
	var before, after *profile.ForwardRule
	if change.Previous != nil && change.Previous.Saved {
		before = &change.Previous.Rule
	}
	var rule profile.ForwardRule
	if change.Input != nil {
		if !a.ForwardGroupLive(change.GroupID) {
			return false, errcode.New("forwardNeedsSSH")
		}
		rule, err = change.Input.Rule()
		if err != nil {
			return false, err
		}
		if change.Previous != nil {
			rule.ID = change.Previous.Rule.ID
		} else {
			rule.ID = profile.NewID()
		}
		if change.Save {
			after = &rule
		}
	}
	if before != nil || after != nil {
		if err := a.SaveForward(ctx, change.Endpoint, before, after); err != nil {
			return false, err
		}
		applied = true
	}
	if !a.ForwardGroupLive(change.GroupID) {
		if change.Input == nil && applied {
			return true, nil
		}
		return applied, errcode.New("forwardNeedsSSH")
	}
	if change.Previous == nil {
		row, err := a.conn.StartForward(conn.ScopeTerminal, change.GroupID, rule, after != nil)
		return applied || row.Rule.ID != "", err
	}
	if change.Input == nil {
		err = a.conn.RemoveForward(conn.ScopeTerminal, change.GroupID, change.Previous.Rule.ID)
	} else {
		err = a.conn.SetForwardRule(conn.ScopeTerminal, change.GroupID, rule, after != nil)
	}
	return applied || err == nil, err
}
