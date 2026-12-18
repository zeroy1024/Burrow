package remote

import "github.com/zeroy1024/Burrow/sdk/desktop"

type Direction = desktop.Direction
type ClipboardPolicy = desktop.ClipboardPolicy
type Grants = desktop.Grants
type State = desktop.State
type Policy = desktop.Policy
type Authorization = desktop.Authorization

func NewPolicy(changed func()) *Policy { return desktop.NewPolicy(changed) }
func NewMirror(changed, clipboardChanged func(), initial Authorization) *Policy {
	return desktop.NewMirror(changed, clipboardChanged, initial)
}
