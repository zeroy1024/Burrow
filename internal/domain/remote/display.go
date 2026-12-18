package remote

import "github.com/zeroy1024/Burrow/sdk/desktop"

type Cursor = desktop.Cursor
type Display = desktop.Display
type InputKind = desktop.InputKind
type Input = desktop.Input

func ValidSize(w, h int) bool                 { return desktop.ValidSize(w, h) }
func NewDisplay(notify func()) *Display       { return desktop.NewDisplay(notify) }
func NewStreamDisplay(notify func()) *Display { return desktop.NewStreamDisplay(notify) }

const Pointer = desktop.Pointer
const Key = desktop.Key
const Clipboard = desktop.Clipboard
const Resize = desktop.Resize
const Release = desktop.Release
const Text = desktop.Text
const Refresh = desktop.Refresh
