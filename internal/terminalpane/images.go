package terminalpane

import (
	"cmp"
	"image"
	"slices"
	"unsafe"

	"github.com/egoist/mygo/ui"
)

type imageABI struct {
	graphicsGet, imageGet, placementGet func(uintptr, int32, unsafe.Pointer) int32
	imageByID                           func(uintptr, uint32) uintptr
	newPlacements                       func(uintptr, *uintptr) int32
	freePlacements                      func(uintptr)
	nextPlacement                       func(uintptr) bool
	placementInfo                       func(uintptr, uintptr, uintptr, *placementInfo) int32
}
type placementInfo struct {
	Size                         uintptr
	Width, Height, Columns, Rows uint32
	Col, Row                     int32
	Visible                      bool
	X, Y, W, H                   uint32
}
type picture struct {
	bitmap     *ui.Bitmap
	generation uint64
}
type placement struct {
	*picture
	src    ui.Rect
	info   placementInfo
	dx, dy uint32
	z      int32
}

func (g *grid) placements(cache map[uint32]*picture, rows []screenRow, l Layout, scale float32) ([]placement, map[uint32]*picture) {
	var store uintptr
	if g.getTerm(g.term, 30, unsafe.Pointer(&store)) != 0 || store == 0 {
		return nil, nil
	}
	if g.graphicsGet(store, 1, unsafe.Pointer(&g.placementsIt)) != 0 {
		return nil, nil
	}
	var placements []placement
	type imageKey struct{ id, placement uint32 }
	var virtuals map[imageKey]placement
	var current map[uint32]*picture
	for g.nextPlacement(g.placementsIt) {
		var id uint32
		g.placementGet(g.placementsIt, 1, unsafe.Pointer(&id))
		img := g.imageByID(store, id)
		p := placement{info: placementInfo{Size: unsafe.Sizeof(placementInfo{})}}
		if img == 0 {
			continue
		}
		var virtual bool
		g.placementGet(g.placementsIt, 3, unsafe.Pointer(&virtual))
		if !virtual {
			if g.placementInfo(g.placementsIt, img, g.term, &p.info) != 0 || !p.info.Visible ||
				p.info.Width == 0 || p.info.Height == 0 || p.info.W == 0 || p.info.H == 0 {
				continue
			}
			p.src = ui.Rect{X: float32(p.info.X), Y: float32(p.info.Y), W: float32(p.info.W), H: float32(p.info.H)}
		}
		var gen uint64
		g.imageGet(img, 9, unsafe.Pointer(&gen))
		pic := cache[id]
		if other := current[id]; other != nil {
			pic = other
		}
		if pic == nil || pic.generation != gen {
			bitmap := g.bitmap(img)
			if bitmap == nil {
				continue
			}
			pic = &picture{bitmap, gen}
		}
		if current == nil {
			current = make(map[uint32]*picture)
		}
		current[id] = pic
		p.picture = pic
		g.placementGet(g.placementsIt, 4, unsafe.Pointer(&p.dx))
		g.placementGet(g.placementsIt, 5, unsafe.Pointer(&p.dy))
		g.placementGet(g.placementsIt, 12, unsafe.Pointer(&p.z))
		if virtual {
			var placementID uint32
			g.placementGet(g.placementsIt, 2, unsafe.Pointer(&placementID))
			g.placementGet(g.placementsIt, 10, unsafe.Pointer(&p.info.Columns))
			g.placementGet(g.placementsIt, 11, unsafe.Pointer(&p.info.Rows))
			if virtuals == nil {
				virtuals = make(map[imageKey]placement)
			}
			virtuals[imageKey{id, placementID}] = p
		} else {
			placements = append(placements, p)
		}
	}
	if len(virtuals) > 0 {
		for _, row := range rows {
			var prev virtualCell
			last := -2
			for _, cell := range row.cells {
				v, ok := placeholderCell(cell, prev, cell.column == last+1)
				if !ok {
					continue
				}
				prev, last = v, cell.column
				pl, ok := virtuals[imageKey{v.image, v.placement}]
				if !ok && v.placement == 0 {
					best := uint32(0xffffffff)
					for k, p := range virtuals {
						if k.id == v.image && k.placement <= best {
							pl, best, ok = p, k.placement, true
						}
					}
				}
				if ok {
					if tile, ok := pl.placeholderTile(v, cell.column, row.y, l, scale); ok {
						placements = append(placements, tile)
					}
				}
			}
		}
	}
	slices.SortStableFunc(placements, func(a, b placement) int { return cmp.Compare(a.z, b.z) })
	return placements, current
}
func (g *grid) bitmap(img uintptr) *ui.Bitmap {
	var w, h uint32
	var format int32
	var ptr *byte
	var length uintptr
	for _, v := range []struct {
		key int32
		out unsafe.Pointer
	}{{3, unsafe.Pointer(&w)}, {4, unsafe.Pointer(&h)}, {5, unsafe.Pointer(&format)}, {7, unsafe.Pointer(&ptr)}, {8, unsafe.Pointer(&length)}} {
		if g.imageGet(img, v.key, v.out) != 0 {
			return nil
		}
	}
	channels := map[int32]uint64{0: 3, 1: 4, 3: 2, 4: 1}[format]
	pixels := uint64(w) * uint64(h)
	// Never size a Go allocation from an incomplete or inconsistent native image.
	if channels == 0 || ptr == nil || pixels == 0 || pixels > uint64(length)/channels || pixels > 320<<20/4 {
		return nil
	}
	raw := unsafe.Slice(ptr, int(pixels*channels))
	dst := image.NewNRGBA(image.Rect(0, 0, int(w), int(h)))
	if channels == 4 {
		copy(dst.Pix, raw)
	} else {
		for i := 0; i < int(pixels); i++ {
			off := i * int(channels)
			v := raw[off]
			r, g, b, a := v, v, v, byte(255)
			if channels == 3 {
				g, b = raw[off+1], raw[off+2]
			} else if channels == 2 {
				a = raw[off+1]
			}
			j := 4 * i
			dst.Pix[j], dst.Pix[j+1], dst.Pix[j+2], dst.Pix[j+3] = r, g, b, a
		}
	}
	return ui.NewBitmap(dst)
}
func (t *Terminal) paintPictures(p *ui.Painter, r ui.Rect, lineY func(int) float32, layer int) {
	if t.scale <= 0 {
		return
	}
	for _, pl := range t.visible.pictures {
		z := 1
		if pl.z < 0 {
			z = 0
		}
		if pl.z < -(1 << 30) {
			z = -1
		}
		if z != layer {
			continue
		}
		info := pl.info
		dst := ui.Rect{X: r.X + t.layout.Side + float32(info.Col)*t.layout.CellWidth + float32(pl.dx)/t.scale, Y: lineY(int(info.Row)) + float32(pl.dy)/t.scale, W: float32(info.Width) / t.scale, H: float32(info.Height) / t.scale}
		if dst.Y+dst.H <= r.Y || dst.Y >= r.Y+r.H {
			continue
		}
		p.ImageRegion(pl.bitmap, pl.src, dst, ui.ImageOptions{})
	}
}
