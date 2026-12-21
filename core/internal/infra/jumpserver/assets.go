package jumpserver

import (
	"context"
	"encoding/json"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/zeroy1024/Burrow/core/domain/asset"
	"github.com/zeroy1024/Burrow/core/domain/errcode"
)

const PageSize = asset.PageSize

// Core exposes labeled choices as {value,label}, related platforms as
// {id,name}, and some versions return plain strings instead.
type displayField string

func (f *displayField) UnmarshalJSON(raw []byte) error {
	var text string
	if json.Unmarshal(raw, &text) != nil {
		var obj struct{ Value, Name string }
		if json.Unmarshal(raw, &obj) != nil {
			return nil
		}
		text = obj.Value
		if text == "" {
			text = obj.Name
		}
	}
	*f = displayField(strings.TrimSpace(text))
	return nil
}

type listedAsset struct {
	asset.Item
	Category, Type, Platform, IconSkin displayField
}

func (a listedAsset) device() asset.Device {
	return asset.Device{Category: string(a.Category), Type: string(a.Type), Platform: string(a.Platform), IconSkin: string(a.IconSkin)}
}

const assetFields = "id,name,address,org_id,is_active,category,type,platform"

func (c *Client) List(ctx context.Context, org, search string, offset int) (asset.Page, error) {
	return c.Browse(ctx, org, asset.Query{Search: search, Offset: offset})
}

const nodesPath = "/api/v1/perms/users/self/nodes/"

func (c *Client) Browse(ctx context.Context, org string, q asset.Query) (asset.Page, error) {
	search, offset := q.Search, q.Offset
	if !c.allowsOrg(org) || offset < 0 || len(search) > 1024 || q.NodeID != "" && q.Directory != asset.Nodes {
		return asset.Page{}, errcode.New("jmsDenied")
	}
	query := url.Values{"fields": {assetFields}, "order": {"name"}, "offset": {strconv.Itoa(offset)}, "limit": {strconv.Itoa(PageSize)}, "search": {search}}
	if q.NodeKey != "" {
		if q.Directory != asset.Nodes || q.NodeID == "" || !asset.ValidID(q.NodeID) || org == asset.AllOrganizations || search != "" {
			return asset.Page{}, errcode.New("jmsDenied")
		}
		return c.directAssets(ctx, org, q.NodeKey, offset)
	}
	path := assetsPath
	switch q.Directory {
	case asset.All:
	case asset.Favorites:
		path = nodesPath + "favorite/assets/"
	case asset.Nodes:
		if q.NodeID == "" {
			query.Del("fields")
			query.Del("order")
			var group struct {
				Count   int
				Results []asset.Node
			}
			if err := c.core(ctx, nodesPath, org, query, nil, &group); err != nil {
				return asset.Page{}, err
			}
			if len(group.Results) > PageSize || group.Count < 0 {
				return asset.Page{}, errcode.New("jmsInvalidReply")
			}
			for i := range group.Results {
				n := &group.Results[i]
				if n.ID == "favorite" || n.ID == "ungrouped" {
					n.OrgID = org
				}
				if !asset.ValidID(n.ID) || !c.allowsOrg(n.OrgID) || n.Count < 0 || (n.Path == "" && n.Name == "") || (org != asset.AllOrganizations && org != n.OrgID) {
					return asset.Page{}, errcode.New("jmsInvalidReply")
				}
			}
			return asset.Page{Nodes: group.Results, Total: group.Count}, nil
		}
		if !asset.ValidID(q.NodeID) {
			return asset.Page{}, errcode.New("jmsDenied")
		}
		switch q.NodeID {
		case "favorite", "ungrouped":
			path = nodesPath + q.NodeID + "/assets/"
		default:
			query.Set("node_id", q.NodeID)
		}
	default:
		return asset.Page{}, errcode.New("jmsDenied")
	}
	var result struct {
		Count   int
		Results []listedAsset
	}
	if err := c.core(ctx, path, org, query, nil, &result); err != nil {
		return asset.Page{}, err
	}
	if len(result.Results) > PageSize || result.Count < 0 {
		return asset.Page{}, errcode.New("jmsInvalidReply")
	}
	page := asset.Page{Total: result.Count}
	for _, a := range result.Results {
		if !asset.ValidID(a.ID) || !c.allowsOrg(a.OrgID) || a.Name == "" || org != asset.AllOrganizations && a.OrgID != org {
			return asset.Page{}, errcode.New("jmsInvalidReply")
		}
		a.Item.Device = a.device()
		page.Items = append(page.Items, a.Item)
	}
	return page, nil
}

// The ordinary node_id filter is recursive. Use the authorized child
// tree for direct membership so a child asset is not repeated at each ancestor.
func (c *Client) directAssets(ctx context.Context, org, key string, offset int) (asset.Page, error) {
	if len(key) > 1024 || strings.Trim(key, "0123456789:") != "" || strings.HasPrefix(key, ":") || strings.HasSuffix(key, ":") || strings.Contains(key, "::") {
		return asset.Page{}, errcode.New("jmsInvalidReply")
	}
	query := url.Values{"key": {key}, "include_assets": {"1"}, "include_nodes": {"0"}, "asset_page_size": {strconv.Itoa(PageSize)}, "asset_offset": {strconv.Itoa(offset)}}
	var result struct {
		Results []struct {
			ID, Name, PID string
			IconSkin      displayField `json:"iconSkin"`
			Disabled      bool         `json:"chkDisabled"`
			Meta          struct {
				Type string
				Data struct {
					Address      string
					PlatformType displayField `json:"platform_type"`
				}
			}
		}
		More bool `json:"assets_truncated"`
	}
	if err := c.core(ctx, nodesPath+"children-with-assets/tree/", org, query, nil, &result); err != nil {
		return asset.Page{}, err
	}
	if result.Results == nil || len(result.Results) > PageSize || result.More && len(result.Results) != PageSize {
		return asset.Page{}, errcode.New("jmsInvalidReply")
	}
	page := asset.Page{More: result.More, Total: offset + len(result.Results)}
	seen := map[string]bool{}
	for _, row := range result.Results {
		if row.Meta.Type != "asset" || row.PID != key || row.Name == "" || !asset.ValidID(row.ID) || seen[row.ID] {
			return asset.Page{}, errcode.New("jmsInvalidReply")
		}
		seen[row.ID] = true
		page.Items = append(page.Items, asset.Item{
			ID: row.ID, OrgID: org, Name: row.Name, Address: row.Meta.Data.Address, Active: !row.Disabled,
			Device: asset.Device{Type: string(row.Meta.Data.PlatformType), IconSkin: string(row.IconSkin)},
		})
	}
	if err := c.enrichTreeDevices(ctx, org, page.Items); err != nil {
		return asset.Page{}, err
	}
	return page, nil
}

// The tree omits category and platform name. Fetch one page of display
// hints, never one request per asset. Keep tree membership and order authoritative.
func (c *Client) enrichTreeDevices(ctx context.Context, org string, items []asset.Item) error {
	if len(items) == 0 {
		return nil
	}
	ids := make([]string, len(items))
	byID := make(map[string]*asset.Device, len(items))
	for i := range items {
		ids[i] = items[i].ID
		byID[ids[i]] = &items[i].Device
	}
	query := url.Values{"id__in": {strings.Join(ids, ",")}, "fields": {"id,org_id,category,type,platform"}, "limit": {strconv.Itoa(len(ids))}}
	var result struct{ Results []listedAsset }
	lookup, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	if err := c.core(lookup, assetsPath, org, query, nil, &result); err != nil {
		if LoginRequired(err) || errcode.IsCode(err, "jmsDenied") {
			return err
		}
		// An unavailable optional lookup leaves iconSkin and platform_type intact.
		return ctx.Err()
	}
	for _, row := range result.Results {
		dst := byID[row.ID]
		if dst == nil || row.OrgID != org {
			continue
		}
		d := row.device()
		dst.Category, dst.Platform = d.Category, d.Platform
		if d.Type != "" {
			dst.Type = d.Type
		}
	}
	return nil
}

type method struct {
	Type, Component, Value string
	Disabled               bool
}

func selectMethod(protocol string, methods []method) string {
	component := "lion"
	if protocol == "ssh" {
		component = "koko"
	}
	for _, m := range methods {
		if m.Type == "web" && !m.Disabled && m.Value != "" && (m.Component == component || component == "koko" && m.Component == "default") {
			return m.Value
		}
	}
	return ""
}

type candidate struct {
	asset.Choice
	method string
}

// Only hosted accounts explicitly granted by Core are offered. Never collect
// target passwords locally for @INPUT, @USER or other special account modes.
func (c *Client) candidates(ctx context.Context, org, id string) ([]candidate, error) {
	if !c.allowsOrg(org) || !asset.ValidID(id) {
		return nil, errcode.New("jmsDenied")
	}
	var detail struct {
		listedAsset
		Protocols []struct{ Name string } `json:"permed_protocols"`
		Accounts  []struct {
			ID, Alias, Name, Username string
			HasSecret                 bool `json:"has_secret"`
			Actions                   []struct{ Value string }
		} `json:"permed_accounts"`
	}
	if err := c.core(ctx, assetsPath+id+"/", org, nil, nil, &detail); err != nil {
		return nil, err
	}
	if !detail.Active {
		return nil, ErrAssetUnavailable
	}
	if detail.ID != id || detail.OrgID != org {
		return nil, errcode.New("jmsDenied")
	}
	methods := map[string][]method{}
	if err := c.core(ctx, "/api/v1/terminal/components/connect-methods/", org, url.Values{"asset_id": {id}}, nil, &methods); err != nil {
		return nil, err
	}
	var candidates []candidate
	for _, proto := range detail.Protocols {
		name := strings.ToLower(proto.Name)
		if name != "ssh" && name != "rdp" && name != "vnc" {
			continue
		}
		m := selectMethod(name, methods[name])
		if m == "" {
			continue
		}
		for _, acc := range detail.Accounts {
			if !acc.HasSecret || !asset.ValidID(acc.ID) || strings.HasPrefix(acc.Alias, "@") || !slices.ContainsFunc(acc.Actions, func(a struct{ Value string }) bool { return a.Value == "connect" }) {
				continue
			}
			account := acc.Name
			if account == "" {
				account = acc.Username
			}
			ref := asset.Ref{SourceID: c.source.ID, IdentityID: c.identity.ID, OrgID: org, AssetID: id, AccountID: acc.ID, Protocol: name}
			candidates = append(candidates, candidate{Choice: asset.Choice{Ref: ref, Device: detail.device(), Name: detail.Name, Address: detail.Address, Account: account}, method: m})
		}
	}
	if len(candidates) == 0 {
		return nil, errcode.New("jmsNoMethods")
	}
	return candidates, nil
}

func (c *Client) Choices(ctx context.Context, org, id string) ([]asset.Choice, error) {
	items, err := c.candidates(ctx, org, id)
	if err != nil {
		return nil, err
	}
	out := make([]asset.Choice, len(items))
	for i, item := range items {
		out[i] = item.Choice
	}
	return out, nil
}
