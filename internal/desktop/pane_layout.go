package desktop

import (
	"math"

	"github.com/zeroy1024/Burrow/internal/theme"
	"github.com/zeroy1024/Burrow/internal/workspace"

	"github.com/egoist/mygo/ui"
)

const maxTerminalPanes = workspace.MaxPanes

type terminalLayout = workspace.Layout[remoteSession]
type paneTab = workspace.Tab[remoteSession]

type panePlacement struct {
	session  *remoteSession
	rect     ui.Rect
	resizing bool
}

type splitPlacement struct {
	node         *terminalLayout
	rect, parent ui.Rect
}

func minimumLayoutSize(n *terminalLayout) ui.Point {
	if n == nil {
		return ui.Point{}
	}
	t := theme.Current()
	if n.Session != nil {
		return ui.Point{X: t.C.Desktop.PaneMinWidth, Y: t.C.Desktop.PaneMinHeight}
	}
	a, b := minimumLayoutSize(n.First), minimumLayoutSize(n.Second)
	if n.Stacked {
		return ui.Point{X: max(a.X, b.X), Y: a.Y + b.Y + t.C.Pane.Gap}
	}
	return ui.Point{X: a.X + b.X + t.C.Pane.Gap, Y: max(a.Y, b.Y)}
}

func placeLayout(n *terminalLayout, r ui.Rect, panes *[]panePlacement, splits *[]splitPlacement) {
	if n == nil {
		return
	}
	if n.Session != nil {
		*panes = append(*panes, panePlacement{session: n.Session, rect: r})
		return
	}
	first, second, gap := divideLayout(n, r)
	*splits = append(*splits, splitPlacement{node: n, rect: gap, parent: r})
	placeLayout(n.First, first, panes, splits)
	placeLayout(n.Second, second, panes, splits)
}

func clampSplitRatio(ratio, axis, firstMin, secondMin float32) float32 {
	const minRatio, maxRatio = float32(0.05), float32(0.95)
	if math.IsNaN(float64(ratio)) || math.IsInf(float64(ratio), 0) {
		ratio = 0.5
	}
	if axis <= 0 {
		return min(max(ratio, minRatio), maxRatio)
	}
	lo := firstMin / axis
	hi := 1 - secondMin/axis
	if lo >= hi {
		if sum := firstMin + secondMin; sum > 0 {
			ratio = firstMin / sum
		} else {
			ratio = 0.5
		}
	} else {
		ratio = min(max(ratio, lo), hi)
	}
	return min(max(ratio, minRatio), maxRatio)
}

func divideLayout(n *terminalLayout, r ui.Rect) (first, second, gap ui.Rect) {
	t := theme.Current()
	first, second, gap = r, r, r
	if n == nil || n.First == nil || n.Second == nil {
		return first, second, gap
	}
	a, b := minimumLayoutSize(n.First), minimumLayoutSize(n.Second)
	if n.Stacked {
		axis := r.H - t.C.Pane.Gap
		if axis <= 0 {
			gapH := min(max(0, r.H), t.C.Pane.Gap)
			first.H = 0
			gap.Y, gap.H = r.Y, gapH
			second.Y, second.H = r.Y+gapH, 0
			return first, second, gap
		}
		ratio := clampSplitRatio(n.Ratio, axis, a.Y, b.Y)
		first.H = axis * ratio
		second.Y, second.H = r.Y+first.H+t.C.Pane.Gap, max(0, axis-first.H)
		gap.Y, gap.H = r.Y+first.H, t.C.Pane.Gap
	} else {
		axis := r.W - t.C.Pane.Gap
		if axis <= 0 {
			gapW := min(max(0, r.W), t.C.Pane.Gap)
			first.W = 0
			gap.X, gap.W = r.X, gapW
			second.X, second.W = r.X+gapW, 0
			return first, second, gap
		}
		ratio := clampSplitRatio(n.Ratio, axis, a.X, b.X)
		first.W = axis * ratio
		second.X, second.W = r.X+first.W+t.C.Pane.Gap, max(0, axis-first.W)
		gap.X, gap.W = r.X+first.W, t.C.Pane.Gap
	}
	return first, second, gap
}

// Preserve displayed proportions when removing a pane releases a size constraint.
func copyLayoutAt(n *terminalLayout, r ui.Rect) *terminalLayout {
	if n == nil {
		return nil
	}
	t := theme.Current()
	copied := *n
	if n.Session == nil {
		first, second, _ := divideLayout(n, r)
		axis := r.W - t.C.Pane.Gap
		firstSize := first.W
		if n.Stacked {
			axis = r.H - t.C.Pane.Gap
			firstSize = first.H
		}
		if axis <= 0 {
			if math.IsNaN(float64(n.Ratio)) || n.Ratio <= 0 || n.Ratio >= 1 {
				copied.Ratio = 0.5
			} else {
				copied.Ratio = clampSplitRatio(n.Ratio, 0, 0, 0)
			}
		} else {
			copied.Ratio = clampSplitRatio(firstSize/axis, axis, 0, 0)
		}
		copied.First, copied.Second = copyLayoutAt(n.First, first), copyLayoutAt(n.Second, second)
	}
	return &copied
}

type dropZone = workspace.Side

const (
	dropCenter = workspace.Center
	dropLeft   = workspace.Left
	dropRight  = workspace.Right
	dropTop    = workspace.Top
	dropBottom = workspace.Bottom
)

func zoneAt(x, y, w, h float32, edgeOnly bool) dropZone {
	if w <= 0 || h <= 0 {
		if edgeOnly {
			return dropLeft
		}
		return dropCenter
	}
	t := theme.Current()
	x, y = x/w, y/h
	edge := t.C.Desktop.DropEdgeRatio
	if !edgeOnly && x >= edge && x <= 1-edge && y >= edge && y <= 1-edge {
		return dropCenter
	}
	zone, nearest := dropLeft, x
	for _, edge := range []struct {
		zone     dropZone
		distance float32
	}{
		{zone: dropRight, distance: 1 - x},
		{zone: dropTop, distance: y},
		{zone: dropBottom, distance: 1 - y},
	} {
		if edge.distance < nearest {
			zone, nearest = edge.zone, edge.distance
		}
	}
	return zone
}
