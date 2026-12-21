package vnc

import (
	"bytes"
	"compress/zlib"
	"image"
	"image/color"
	"image/draw"
	"image/jpeg"
	"io"
)

// Tight has four independently resettable streams. ZRLE uses a fifth.
// Servers sync-flush at rectangle boundaries. Always consume exactly the
// expected uncompressed bytes, never read to EOF between rectangles.
type compressedStream struct {
	data   bytes.Buffer
	reader io.ReadCloser
}

const maxIdleCompressedCap = 256 << 10

func (z *compressedStream) reset() {
	if z.reader != nil {
		z.reader.Close()
	}
	*z = compressedStream{}
}

// compact drops oversized backing slices once the current rectangle has been
// decoded, preserving any unread sync-flush trailer bytes so the live zlib
// dictionary stays intact.
func (z *compressedStream) compact() {
	if z.data.Cap() <= maxIdleCompressedCap {
		return
	}
	if z.data.Len() == 0 {
		z.data = bytes.Buffer{}
		return
	}
	if z.data.Len() <= 64<<10 {
		rem := append([]byte(nil), z.data.Bytes()...)
		z.data = *bytes.NewBuffer(rem)
	}
}

func (z *compressedStream) append(r io.Reader, n int) (io.Reader, error) {
	if n <= 0 || n > 32<<20 || z.data.Len() > 1<<16 {
		return nil, errProtocol
	}
	z.compact()
	if _, err := io.CopyN(&z.data, r, int64(n)); err != nil {
		return nil, err
	}
	if z.reader == nil {
		var err error
		z.reader, err = zlib.NewReader(&z.data)
		if err != nil {
			return nil, err
		}
	}
	return z.reader, nil
}

func (c *Client) zrle(rect image.Rectangle) error {
	raw, err := read(c.reader, 4)
	if err != nil {
		return err
	}
	r, err := c.zlib[4].append(c.reader, int(be.Uint32(raw)))
	if err != nil {
		return err
	}
	defer c.zlib[4].compact()
	return tiles(rect, 64, func(tile image.Rectangle) error { return c.zrleTile(r, tile) })
}
func (c *Client) zrleTile(r io.Reader, tile image.Rectangle) error {
	var b [1]byte
	if _, err := io.ReadFull(r, b[:]); err != nil {
		return err
	}
	rle, n := b[0]&128 != 0, int(b[0]&127)
	if !rle && n > 16 || rle && n == 1 {
		return errProtocol
	}
	var palette [127]color.RGBA
	for i := 0; i < n; i++ {
		p, err := pixel(r, 3)
		if err != nil {
			return err
		}
		palette[i] = p
	}
	if n == 1 {
		c.fill(tile, palette[0])
		return nil
	}
	if !rle {
		width := 1
		if n > 2 {
			width = 2
		}
		if n > 4 {
			width = 4
		}
		var row [192]byte
		size := (tile.Dx()*width + 7) / 8
		if n == 0 {
			size = tile.Dx() * 3
		}
		for y := tile.Min.Y; y < tile.Max.Y; y++ {
			if _, err := io.ReadFull(r, row[:size]); err != nil {
				return err
			}
			for i := 0; i < tile.Dx(); i++ {
				var col color.RGBA
				if n == 0 {
					col = color.RGBA{row[3*i+2], row[3*i+1], row[3*i], 255}
				} else {
					bit := width * i
					index := int(row[bit/8]>>uint(8-width-bit%8)) & ((1 << width) - 1)
					if index >= n {
						return errProtocol
					}
					col = palette[index]
				}
				c.canvas.SetRGBA(tile.Min.X+i, y, col)
			}
		}
		return nil
	}
	count := tile.Dx() * tile.Dy()
	for pos := 0; pos < count; {
		var col color.RGBA
		run := n == 0
		if n == 0 {
			p, err := pixel(r, 3)
			if err != nil {
				return err
			}
			col = p
		} else {
			if _, err := io.ReadFull(r, b[:]); err != nil {
				return err
			}
			idx := int(b[0] & 127)
			if idx >= n {
				return errProtocol
			}
			col = palette[idx]
			run = b[0]&128 != 0
		}
		length := 1
		for run {
			if _, err := io.ReadFull(r, b[:]); err != nil {
				return err
			}
			length += int(b[0])
			if length > count-pos {
				return errBounds
			}
			run = b[0] == 255
		}
		for end := pos + length; pos < end; pos++ {
			c.canvas.SetRGBA(tile.Min.X+pos%tile.Dx(), tile.Min.Y+pos/tile.Dx(), col)
		}
	}
	return nil
}

func (c *Client) compactLength() (int, error) {
	a, err := c.reader.ReadByte()
	if err != nil || a < 128 {
		return int(a), err
	}
	b, err := c.reader.ReadByte()
	n := int(a&127) | int(b&127)<<7
	if err != nil || b < 128 {
		return n, err
	}
	d, err := c.reader.ReadByte()
	return n | int(d)<<14, err
}
func (c *Client) tight(rect image.Rectangle) error {
	control, err := c.reader.ReadByte()
	if err != nil {
		return err
	}
	for i := 0; i < 4; i++ {
		if control&(1<<i) != 0 {
			c.zlib[i].reset()
		}
	}
	op := control >> 4
	switch op {
	case 8:
		col, err := read(c.reader, 3)
		if err != nil {
			return err
		}
		c.fill(rect, color.RGBA{col[0], col[1], col[2], 255})
		return nil
	case 9:
		n, err := c.compactLength()
		if err != nil {
			return err
		}
		b, err := read(c.reader, n)
		if err != nil {
			return err
		}
		cfg, err := jpeg.DecodeConfig(bytes.NewReader(b))
		if err != nil || cfg.Width != rect.Dx() || cfg.Height != rect.Dy() {
			return errProtocol
		}
		img, err := jpeg.Decode(bytes.NewReader(b))
		if err != nil {
			return err
		}
		draw.Draw(c.canvas, rect, img, img.Bounds().Min, draw.Src)
		return nil
	}
	if op > 7 {
		return errProtocol
	}
	filter := byte(0)
	if op&4 != 0 {
		filter, err = c.reader.ReadByte()
		if err != nil {
			return err
		}
	}
	var palette []byte
	stride := rect.Dx() * 3
	switch filter {
	case 0, 2:
	case 1:
		n, err := c.reader.ReadByte()
		if err != nil {
			return err
		}
		if n == 0 {
			return errProtocol
		}
		palette, err = read(c.reader, 3*(int(n)+1))
		if err != nil {
			return err
		}
		stride = rect.Dx()
		if n == 1 {
			stride = (stride + 7) / 8
		}
	default:
		return errProtocol
	}
	var src io.Reader = c.reader
	var stream *compressedStream
	if stride*rect.Dy() >= 12 {
		n, err := c.compactLength()
		if err != nil {
			return err
		}
		stream = &c.zlib[op&3]
		src, err = stream.append(c.reader, n)
		if err != nil {
			return err
		}
		defer stream.compact()
	}
	row := make([]byte, stride)
	for y := rect.Min.Y; y < rect.Max.Y; y++ {
		if _, err = io.ReadFull(src, row); err != nil {
			return err
		}
		base := c.canvas.PixOffset(rect.Min.X, y)
		dst := c.canvas.Pix[base : base+4*rect.Dx()]
		for x := 0; x < rect.Dx(); x++ {
			switch filter {
			case 0:
				copy(dst[4*x:], row[3*x:3*x+3])
			case 1:
				idx := 0
				if len(palette) == 6 {
					idx = int(row[x/8] >> uint(7-x%8) & 1)
				} else {
					idx = int(row[x])
				}
				if idx >= len(palette)/3 {
					return errProtocol
				}
				copy(dst[4*x:], palette[3*idx:3*idx+3])
			case 2:
				for k := 0; k < 3; k++ {
					pos := 4*x + k
					estimate := 0
					if x > 0 {
						estimate += int(dst[pos-4])
					}
					if y > rect.Min.Y {
						above := base + pos - c.canvas.Stride
						estimate += int(c.canvas.Pix[above])
						if x > 0 {
							estimate -= int(c.canvas.Pix[above-4])
						}
					}
					dst[pos] = byte(min(255, max(0, estimate))) + row[3*x+k]
				}
			}
			dst[4*x+3] = 255
		}
	}
	return nil
}
