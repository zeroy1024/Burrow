package uikit

import (
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/zeroy1024/Burrow/core/design/theme"
)

func TestModalSubtitleClearsCloseButton(t *testing.T) {
	open := true
	props := ModalProps{
		Title: "Command execution", Subtitle: strings.Repeat("production-mcp-agent-", 7) + " → backup",
		Icon: IconSVG(IconShield), Width: theme.Current().Size.McpKeyModal, CloseLabel: "Close",
	}
	tt := ui.NewTester(func(c *ui.Context) {
		Install(c)
		Modal(c, &open, props, func(ModalParts) { Text(c, "Body", TextProps{}) })
	}, 1000, 640)
	tt.Advance(time.Second)
	label, ok := tt.Find(props.Subtitle)
	closeButton, found := tt.Find(props.CloseLabel)
	if !ok || !found || closeButton.X-label.X-label.W < theme.Current().Space.SM-0.01 {
		t.Fatalf("wrapped subtitle %v runs into close button %v", label, closeButton)
	}
}

func TestIconHeaderLayout(t *testing.T) {
	props := ModalProps{Title: "JumpServer", Icon: IconSVG(IconServer)}
	var header ui.Rect
	tt := ui.NewTester(func(c *ui.Context) {
		Install(c)
		ui.Column(c).Fill().Padding(16).Children(func() {
			header = ModalHeader(c, props).Bounds()
		})
	}, 300, 320)
	measure := func(subtitle string) float32 {
		props.Subtitle = subtitle
		tt.Frame()
		tt.Frame()
		return header.H
	}
	tile := theme.Current().Size.ModalIconTile
	if h := measure(""); h != tile {
		t.Fatalf("single-line height %v, want %v", h, tile)
	}
	if h := measure("Sign in"); h != tile {
		t.Fatalf("two-line height %v, want %v", h, tile)
	}
	if h := measure(strings.Repeat("Long description ", 6)); h <= tile {
		t.Fatalf("wrapped subtitle did not expand header: %v", h)
	}
}
