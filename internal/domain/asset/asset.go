package asset

import api "github.com/zeroy1024/Burrow/sdk/asset"

type Source = api.Source
type Ref = api.Ref
type Organization = api.Organization
type Identity = api.Identity
type Device = api.Device
type Item = api.Item
type Directory = api.Directory
type Node = api.Node
type Query = api.Query
type Page = api.Page
type Choice = api.Choice
type Challenge = api.Challenge
type MFAMethod = api.MFAMethod

const PageSize = api.PageSize
const AllOrganizations = api.AllOrganizations
const All = api.All
const Nodes = api.Nodes
const Favorites = api.Favorites
const Recent = api.Recent

var ErrLogin = api.ErrLogin
var ErrAssetUnavailable = api.ErrAssetUnavailable

func ValidID(id string) bool { return api.ValidID(id) }
