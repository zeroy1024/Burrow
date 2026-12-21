package guacamole

import (
	"image"
	"image/color"
	"image/draw"
	"sort"

	remote "github.com/zeroy1024/Burrow/core/domain/remote"
)

// Guacamole uses positive IDs for visible layers and negative IDs for
// off-screen buffers. The root desktop is layer zero.
type layer struct {
	id, parent, z, order int
	offset               image.Point
	opacity              byte
	image                *image.RGBA
	path                 []image.Rectangle
	clip                 image.Rectangle
	stack                []image.Rectangle
}
type screen struct {
	layers        map[int]*layer
	pixels, order int
	damage        image.Rectangle
	composite     *image.RGBA
}

func (s *screen) get(id int) (*layer, error) {
	if l := s.layers[id]; l != nil {
		return l, nil
	}
	if len(s.layers) >= 1024 {
		return nil, ErrLimit
	}
	if s.layers == nil {
		s.layers = map[int]*layer{}
	}
	s.order++
	l := &layer{id: id, opacity: 255, order: s.order, image: image.NewRGBA(image.Rectangle{})}
	s.layers[id] = l
	return l, nil
}
func (s *screen) size(l *layer, w, h int) error {
	if l.image.Rect.Size() == image.Pt(w, h) {
		return nil
	}
	if !remote.ValidSize(w, h) {
		return ErrLimit
	}
	prev := l.image.Rect
	next := s.pixels - prev.Dx()*prev.Dy() + w*h
	if next > 32<<20 {
		return ErrLimit
	}
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	draw.Draw(img, prev, l.image, image.Point{}, draw.Src)
	s.pixels = next
	l.image = img
	l.path, l.stack, l.clip = nil, nil, img.Rect
	if l.id == 0 {
		s.damage = img.Rect
		s.composite = nil
	} else {
		s.change(l, img.Rect)
	}
	return nil
}
func (s *screen) ensure(l *layer, rect image.Rectangle) error {
	if l.id >= 0 || rect.In(l.image.Rect) {
		return nil
	}
	return s.size(l, max(l.image.Rect.Dx(), rect.Max.X), max(l.image.Rect.Dy(), rect.Max.Y))
}
func (s *screen) change(l *layer, r image.Rectangle) {
	switch {
	case l.id == 0:
		s.damage = s.damage.Union(r.Intersect(l.image.Rect))
	case l.id > 0:
		if root := s.layers[0]; root != nil {
			s.damage = root.image.Rect
		}
	}
}
func (s *screen) dispose(id int) {
	l := s.layers[id]
	if l == nil || id == 0 {
		return
	}
	s.change(l, l.image.Rect)
	s.pixels -= l.image.Rect.Dx() * l.image.Rect.Dy()
	delete(s.layers, id)
}
func (s *screen) move(l *layer, parent int, offset image.Point, z int) error {
	if l.id <= 0 || parent < 0 {
		return ErrProtocol
	}
	for cur, n := parent, 0; cur != 0; n++ {
		if cur == l.id || n > 32 {
			return ErrProtocol
		}
		p := s.layers[cur]
		if p == nil {
			break
		}
		cur = p.parent
	}
	s.order++
	l.parent, l.z, l.offset, l.order = parent, z, offset, s.order
	s.change(l, l.image.Rect)
	return nil
}

func (s *screen) publish(display *remote.Display) error {
	root := s.layers[0]
	if root == nil || s.damage.Empty() {
		return nil
	}
	visible := map[int][]*layer{}
	for id, l := range s.layers {
		if id > 0 && l.opacity > 0 && !l.image.Rect.Empty() {
			visible[l.parent] = append(visible[l.parent], l)
		}
	}
	frame := root.image
	if len(visible[0]) != 0 {
		if s.composite == nil || s.composite.Rect != frame.Rect {
			s.composite = image.NewRGBA(frame.Rect)
			s.damage = frame.Rect
		}
		draw.Draw(s.composite, s.damage, frame, s.damage.Min, draw.Src)
		var visit func(int, image.Point, image.Rectangle, int, int) error
		visit = func(id int, p image.Point, clip image.Rectangle, alpha, depth int) error {
			if depth > 32 {
				return ErrLimit
			}
			children := visible[id]
			sort.Slice(children, func(i, j int) bool {
				a, b := children[i], children[j]
				if a.z == b.z {
					return a.order < b.order
				}
				return a.z < b.z
			})
			for _, l := range children {
				at := p.Add(l.offset)
				r := l.image.Rect.Add(at).Intersect(clip)
				if r.Empty() {
					continue
				}
				opacity := int(l.opacity) * alpha / 255
				draw.DrawMask(s.composite, r, l.image, r.Min.Sub(at), image.NewUniform(color.Alpha{A: byte(opacity)}), image.Point{}, draw.Over)
				if err := visit(l.id, at, r, opacity, depth+1); err != nil {
					return err
				}
			}
			return nil
		}
		if err := visit(0, image.Point{}, s.damage, 255, 0); err != nil {
			return err
		}
		frame = s.composite
	} else {
		s.composite = nil
	}
	display.Publish(frame, s.damage)
	s.damage = image.Rectangle{}
	return nil
}

func (s *screen) paint(l *layer, rect image.Rectangle, src image.Image, at image.Point, mode int, transfer bool) error {
	if mode < 0 || mode > 15 || rect.Empty() {
		return ErrProtocol
	}
	if err := s.ensure(l, rect); err != nil {
		return err
	}
	r := rect.Intersect(l.clip).Intersect(l.image.Rect)
	if r.Empty() {
		return nil
	}
	at = at.Add(r.Min.Sub(rect.Min))
	if !r.Sub(r.Min).Add(at).In(src.Bounds()) {
		return ErrProtocol
	}
	s.change(l, r)
	switch {
	case transfer && mode == 3 || !transfer && mode == 12:
		draw.Draw(l.image, r, src, at, draw.Src)
	case !transfer && mode == 14:
		draw.Draw(l.image, r, src, at, draw.Over)
	default:
		// Snapshot overlapping copies before applying a non-trivial ROP.
		if l.image == src {
			tmp := image.NewRGBA(r.Sub(r.Min))
			draw.Draw(tmp, tmp.Rect, src, at, draw.Src)
			src, at = tmp, image.Point{}
		}
		for y := r.Min.Y; y < r.Max.Y; y++ {
			for x := r.Min.X; x < r.Max.X; x++ {
				from := src.At(at.X+x-r.Min.X, at.Y+y-r.Min.Y)
				a := color.RGBAModel.Convert(from).(color.RGBA)
				b := l.image.RGBAAt(x, y)
				l.image.SetRGBA(x, y, combine(a, b, mode, transfer))
			}
		}
	}
	return nil
}

func combine(a, b color.RGBA, mask int, transfer bool) color.RGBA {
	if transfer {
		rop := func(s, d byte) byte {
			var v byte
			if mask&1 != 0 {
				v |= s & d
			}
			if mask&2 != 0 {
				v |= s &^ d
			}
			if mask&4 != 0 {
				v |= d &^ s
			}
			if mask&8 != 0 {
				v |= ^(s | d)
			}
			return v
		}
		return color.RGBA{R: rop(a.R, b.R), G: rop(a.G, b.G), B: rop(a.B, b.B), A: 255}
	}
	// Porter-Duff channel mask: destination in/out, then source in/out.
	var src, dst int
	if mask&1 != 0 {
		dst += int(a.A)
	}
	if mask&2 != 0 {
		dst += 255 - int(a.A)
	}
	if mask&4 != 0 {
		src += int(b.A)
	}
	if mask&8 != 0 {
		src += 255 - int(b.A)
	}
	mix := func(x, y byte) byte { return byte(min(255, (src*int(x)+dst*int(y)+127)/255)) }
	return color.RGBA{R: mix(a.R, b.R), G: mix(a.G, b.G), B: mix(a.B, b.B), A: mix(a.A, b.A)}
}

func (s *screen) apply(op string, f []string) error {
	var count int
	switch op {
	case "dispose", "reset", "identity", "push", "pop", "clip", "close":
		count = 1
	case "shade":
		count = 2
	case "size":
		count = 3
	case "rect", "move":
		count = 5
	default:
		return ErrProtocol
	}
	v, err := numbers(f, count)
	if err != nil {
		return err
	}
	if op == "dispose" {
		s.dispose(v[0])
		return nil
	}
	l, err := s.get(v[0])
	if err != nil {
		return err
	}
	switch op {
	case "size":
		if v[0] != 0 && (v[1] == 0 || v[2] == 0) {
			s.dispose(l.id)
			return nil
		}
		return s.size(l, v[1], v[2])
	case "move":
		return s.move(l, v[1], image.Pt(v[2], v[3]), v[4])
	case "shade":
		if v[1] < 0 || v[1] > 255 {
			return ErrProtocol
		}
		l.opacity = byte(v[1])
		s.change(l, l.image.Rect)
	case "rect":
		if !remote.ValidSize(v[3], v[4]) || len(l.path) >= 256 {
			return ErrLimit
		}
		rect := image.Rect(v[1], v[2], v[1]+v[3], v[2]+v[4])
		if err := s.ensure(l, rect); err != nil {
			return err
		}
		l.path = append(l.path, rect)
	case "push":
		if len(l.stack) >= 64 {
			return ErrLimit
		}
		l.stack = append(l.stack, l.clip)
	case "pop":
		if n := len(l.stack); n > 0 {
			l.clip = l.stack[n-1]
			l.stack = l.stack[:n-1]
		}
		l.path = nil
	case "clip":
		if len(l.path) != 1 {
			return ErrProtocol
		}
		l.clip = l.clip.Intersect(l.path[0])
		l.path = nil
	case "reset":
		l.stack, l.path, l.clip = nil, nil, l.image.Rect
	case "identity", "close": // Only axis-aligned raster paths.
	}
	return nil
}
