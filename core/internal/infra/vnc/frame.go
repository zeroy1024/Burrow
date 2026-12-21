package vnc

import (
	"image"
	"image/color"
	"image/draw"
	"io"

	remote "github.com/zeroy1024/Burrow/core/domain/remote"
)

func (c *Client) update(d *remote.Display) error {
	header, err := read(c.reader, 3)
	if err != nil {
		return err
	}
	var damage image.Rectangle
	changedSize := false
	budget := 64 << 20 // maximum decoded pixels in one server update
	for n := int(be.Uint16(header[1:])); n > 0; n-- {
		b, err := read(c.reader, 12)
		if err != nil {
			return err
		}
		x, y, w, h := int(be.Uint16(b)), int(be.Uint16(b[2:])), int(be.Uint16(b[4:])), int(be.Uint16(b[6:]))
		enc := int32(be.Uint32(b[8:]))
		if enc == -224 {
			break
		}
		if enc == -239 {
			if err = c.cursor(d, x, y, w, h); err != nil {
				return err
			}
			continue
		}
		if !remote.ValidSize(w, h) || w*h > budget {
			return errBounds
		}
		budget -= w * h
		if enc == -223 || enc == -308 {
			if enc == -308 {
				count, err := read(c.reader, 4)
				if err != nil {
					return err
				}
				screens, err := read(c.reader, int(count[0])*16)
				if err != nil {
					return err
				}
				if x == 1 && y != 0 {
					continue
				} // Server declined our resize.
				c.screenMu.Lock()
				c.resizable = count[0] == 1
				if c.resizable {
					c.screenID, c.screenFlags = be.Uint32(screens), be.Uint32(screens[12:])
				}
				c.screenMu.Unlock()
			}
			if w != c.canvas.Rect.Dx() || h != c.canvas.Rect.Dy() {
				c.canvas = image.NewRGBA(image.Rect(0, 0, w, h))
				for i := range c.zlib {
					c.zlib[i].compact()
				}
				damage = c.canvas.Rect
				changedSize = true
			}
			continue
		}
		rect := image.Rect(x, y, x+w, y+h)
		if !rect.In(c.canvas.Rect) {
			return errBounds
		}
		switch enc {
		case 0:
			err = c.raw(rect)
		case 1:
			var from []byte
			from, err = read(c.reader, 4)
			if err == nil {
				src := image.Pt(int(be.Uint16(from)), int(be.Uint16(from[2:])))
				if !rect.Sub(rect.Min).Add(src).In(c.canvas.Rect) {
					return errBounds
				}
				draw.Draw(c.canvas, rect, c.canvas, src, draw.Src)
			}
		case 5:
			err = c.hextile(rect)
		case 7:
			err = c.tight(rect)
		case 16:
			err = c.zrle(rect)
		default:
			return errProtocol
		}
		if err != nil {
			return err
		}
		damage = damage.Union(rect)
	}
	if !damage.Empty() {
		d.Publish(c.canvas, damage)
	}
	return c.request(!changedSize)
}

func (c *Client) raw(rect image.Rectangle) error {
	for y := rect.Min.Y; y < rect.Max.Y; y++ {
		i := c.canvas.PixOffset(rect.Min.X, y)
		row := c.canvas.Pix[i : i+rect.Dx()*4]
		if _, err := io.ReadFull(c.reader, row); err != nil {
			return err
		}
		for i := 0; i < len(row); i += 4 {
			row[i], row[i+2], row[i+3] = row[i+2], row[i], 255
		}
	}
	return nil
}
func (c *Client) cursor(d *remote.Display, x, y, w, h int) error {
	if w == 0 || h == 0 {
		d.SetCursor(&remote.Cursor{Hidden: true})
		return nil
	}
	if w > 512 || h > 512 || x >= w || y >= h {
		return errBounds
	}
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	if _, err := io.ReadFull(c.reader, img.Pix); err != nil {
		return err
	}
	stride := (w + 7) / 8
	mask, err := read(c.reader, h*stride)
	if err != nil {
		return err
	}
	for j := 0; j < h; j++ {
		for i := 0; i < w; i++ {
			p := img.Pix[img.PixOffset(i, j):]
			if mask[j*stride+i/8]&(128>>uint(i%8)) == 0 {
				clear(p[:4])
			} else {
				p[0], p[2], p[3] = p[2], p[0], 255
			}
		}
	}
	d.SetCursor(&remote.Cursor{Pixels: img, Hotspot: image.Pt(x, y)})
	return nil
}
func tiles(rect image.Rectangle, side int, decode func(image.Rectangle) error) error {
	for y := rect.Min.Y; y < rect.Max.Y; y += side {
		for x := rect.Min.X; x < rect.Max.X; x += side {
			if err := decode(image.Rect(x, y, min(x+side, rect.Max.X), min(y+side, rect.Max.Y))); err != nil {
				return err
			}
		}
	}
	return nil
}
func pixel(r io.Reader, n int) (color.RGBA, error) {
	var b [4]byte
	_, err := io.ReadFull(r, b[:n])
	return color.RGBA{b[2], b[1], b[0], 255}, err
}
func (c *Client) fill(rect image.Rectangle, ink color.RGBA) {
	draw.Draw(c.canvas, rect, &image.Uniform{C: ink}, image.Point{}, draw.Src)
}
func (c *Client) hextile(rect image.Rectangle) error {
	var bg, fg color.RGBA
	return tiles(rect, 16, func(tile image.Rectangle) error {
		flags, err := c.reader.ReadByte()
		if err != nil {
			return err
		}
		if flags&1 != 0 {
			return c.raw(tile)
		}
		if flags&2 != 0 {
			bg, err = pixel(c.reader, 4)
			if err != nil {
				return err
			}
		}
		if flags&4 != 0 {
			fg, err = pixel(c.reader, 4)
			if err != nil {
				return err
			}
		}
		if bg.A == 0 {
			return errProtocol
		}
		c.fill(tile, bg)
		if flags&8 == 0 {
			return nil
		}
		count, err := c.reader.ReadByte()
		if err != nil {
			return err
		}
		for i := 0; i < int(count); i++ {
			col := fg
			if flags&16 != 0 {
				col, err = pixel(c.reader, 4)
				if err != nil {
					return err
				}
			}
			if col.A == 0 {
				return errProtocol
			}
			var b [2]byte
			if _, err = io.ReadFull(c.reader, b[:]); err != nil {
				return err
			}
			start := tile.Min.Add(image.Pt(int(b[0]>>4), int(b[0]&15)))
			end := start.Add(image.Pt(int(b[1]>>4)+1, int(b[1]&15)+1))
			sub := image.Rectangle{Min: start, Max: end}
			if !sub.In(tile) {
				return errBounds
			}
			c.fill(sub, col)
		}
		return nil
	})
}
