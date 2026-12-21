package guacamole

import (
	"bytes"
	"encoding/base64"
	"image"
	"image/color"
	"image/draw"
	"image/jpeg"
	"image/png"
	"io"
	"strconv"
	"strings"

	remote "github.com/zeroy1024/Burrow/core/domain/remote"
)

type stream struct {
	mime            string
	clipboard, done bool
	epoch           uint64
	data            []byte
}
type command struct {
	fields []string
	stream *stream
}

type Engine struct {
	screen   screen
	display  *remote.Display
	policy   *remote.Policy
	emit     func(...string) error
	streams  map[int]*stream
	queued   []command
	retained int
}

func New(display *remote.Display, policy *remote.Policy, emit func(...string) error) *Engine {
	return &Engine{display: display, policy: policy, emit: emit, streams: make(map[int]*stream)}
}

func (e *Engine) begin(f []string) (*stream, error) {
	isText := f[0] == "clipboard"
	if isText && len(f) != 3 || !isText && len(f) != 7 {
		return nil, ErrProtocol
	}
	id, err := number(f[1])
	if err != nil || id < 0 || e.streams[id] != nil {
		return nil, ErrProtocol
	}
	if len(e.streams) >= 32 {
		return nil, ErrLimit
	}
	s := &stream{clipboard: isText}
	if isText {
		s.epoch = e.policy.State().Epoch
		mime, _, _ := strings.Cut(f[2], ";")
		if !strings.EqualFold(strings.TrimSpace(mime), "text/plain") || !e.policy.AllowsClipboard(false, "") {
			return nil, e.emit("ack", f[1], "Clipboard unavailable", "256")
		}
	} else {
		s.mime = f[4]
		if s.mime != "image/jpeg" && s.mime != "image/png" {
			return nil, ErrProtocol
		}
	}
	e.streams[id] = s
	return s, nil
}

func (e *Engine) receive(f []string) error {
	if f[0] == "blob" && len(f) != 3 || f[0] == "end" && len(f) != 2 {
		return ErrProtocol
	}
	id, err := number(f[1])
	if err != nil || id < 0 {
		return ErrProtocol
	}
	s := e.streams[id]
	if s == nil {
		return nil
	} // A rejected stream can still have in-flight data.
	if f[0] == "blob" {
		if s.clipboard && (s.epoch != e.policy.State().Epoch || !e.policy.AllowsClipboard(false, "")) {
			e.retained -= len(s.data)
			delete(e.streams, id)
			return e.emit("ack", f[1], "Clipboard unavailable", "256")
		}
		part, err := base64.StdEncoding.DecodeString(f[2])
		if err != nil {
			return ErrProtocol
		}
		if len(s.data)+len(part) > 16<<20 || e.retained+len(part) > 32<<20 {
			return ErrLimit
		}
		if s.clipboard && len(s.data)+len(part) > 1<<20 {
			e.retained -= len(s.data)
			delete(e.streams, id)
			return e.emit("ack", f[1], "Clipboard limit", "781")
		}
		s.data = append(s.data, part...)
		e.retained += len(part)
		return nil
	}
	delete(e.streams, id)
	if s.clipboard {
		e.retained -= len(s.data)
		e.display.SetClipboardForEpoch(e.policy, s.epoch, string(s.data))
		return nil
	}
	s.done = true
	return e.flush()
}

func bytesOf(f []string) int {
	n := 0
	for _, v := range f {
		n += len(v)
	}
	return n
}

// The draw order is that of img, not end. Defer subsequent drawing and
// sync acknowledgements while an earlier image is still being streamed.
func (e *Engine) flush() error {
	for len(e.queued) > 0 {
		cmd := e.queued[0]
		if cmd.stream != nil {
			if !cmd.stream.done {
				return nil
			}
			e.retained -= len(cmd.stream.data)
		}
		e.retained -= bytesOf(cmd.fields)
		if err := e.apply(cmd); err != nil {
			return err
		}
		e.queued[0] = command{}
		e.queued = e.queued[1:]
	}
	return nil
}

func (e *Engine) Handle(f []string) error {
	if len(f) == 0 {
		return ErrProtocol
	}
	var current *stream
	switch f[0] {
	case "clipboard", "img":
		s, err := e.begin(f)
		if err != nil || f[0] == "clipboard" {
			return err
		}
		current = s
	case "blob", "end":
		return e.receive(f)
	case "file", "audio", "video", "pipe", "argv", "body":
		if len(f) < 2 {
			return ErrProtocol
		}
		index := 1
		if f[0] == "body" {
			index = 2
		}
		if len(f) <= index {
			return ErrProtocol
		}
		if _, err := number(f[index]); err != nil {
			return err
		}
		return e.emit("ack", f[index], "Unsupported", "256")
	case "disconnect":
		return io.EOF
	case "error", "required":
		return errcodeSession
	case "", "ack", "nop", "name", "msg", "mouse", "filesystem", "undefine":
		return nil
	}
	cmd := command{fields: f, stream: current}
	if len(e.queued) == 0 && current == nil {
		return e.apply(cmd)
	}
	e.retained += bytesOf(f)
	if len(e.queued) >= 4096 || e.retained > 32<<20 {
		return ErrLimit
	}
	e.queued = append(e.queued, cmd)
	return nil
}

func (e *Engine) apply(cmd command) error {
	op, f := cmd.fields[0], cmd.fields[1:]
	s := &e.screen
	switch op {
	case "sync":
		if len(f) < 1 || len(f) > 2 {
			return ErrProtocol
		}
		if _, err := strconv.ParseUint(f[0], 10, 64); err != nil {
			return ErrProtocol
		}
		if err := s.publish(e.display); err != nil {
			return err
		}
		return e.emit("sync", f[0])
	case "img", "png", "jpeg":
		var data []byte
		mime := "image/" + op
		if cmd.stream != nil {
			data, mime = cmd.stream.data, cmd.stream.mime
			f = []string{f[1], f[2], f[4], f[5]}
		} else {
			if len(f) != 5 {
				return ErrProtocol
			}
			b, err := base64.StdEncoding.DecodeString(f[4])
			if err != nil {
				return ErrProtocol
			}
			data, f = b, f[:4]
		}
		v, err := numbers(f, 4)
		if err != nil {
			return err
		}
		return s.picture(v, mime, data)
	case "copy", "transfer":
		v, err := numbers(f, 9)
		if err != nil {
			return err
		}
		src, dst := s.layers[v[0]], v[6]
		if src == nil || !remote.ValidSize(v[3], v[4]) {
			return ErrProtocol
		}
		target, err := s.get(dst)
		if err != nil {
			return err
		}
		r := image.Rect(v[7], v[8], v[7]+v[3], v[8]+v[4])
		return s.paint(target, r, src.image, image.Pt(v[1], v[2]), v[5], op == "transfer")
	case "cursor":
		v, err := numbers(f, 7)
		if err != nil {
			return err
		}
		if v[5] == 0 || v[6] == 0 {
			e.display.SetCursor(&remote.Cursor{Hidden: true})
			return nil
		}
		src := s.layers[v[2]]
		if v[5] < 0 || v[6] < 0 || v[5] > 512 || v[6] > 512 {
			return ErrProtocol
		}
		// guacd can refer to a not-yet-painted buffer to establish a
		// transparent cursor before the first desktop update.
		if v[2] < 0 && (src == nil || src.image.Rect.Empty()) {
			e.display.SetCursor(&remote.Cursor{Hidden: true})
			return nil
		}
		if src == nil {
			return ErrProtocol
		}
		cur := image.NewRGBA(image.Rect(0, 0, v[5], v[6]))
		at := image.Pt(v[3], v[4])
		hotspot := image.Pt(v[0], v[1])
		if !hotspot.In(cur.Rect) || !cur.Rect.Add(at).In(src.image.Rect) {
			return ErrProtocol
		}
		draw.Draw(cur, cur.Rect, src.image, at, draw.Src)
		e.display.SetCursor(&remote.Cursor{Pixels: cur, Hotspot: hotspot})
		return nil
	case "cfill":
		v, err := numbers(f, 6)
		if err != nil {
			return err
		}
		for _, c := range v[2:] {
			if c < 0 || c > 255 {
				return ErrProtocol
			}
		}
		l, err := s.get(v[1])
		if err != nil {
			return err
		}
		ink := image.NewUniform(color.NRGBA{R: byte(v[2]), G: byte(v[3]), B: byte(v[4]), A: byte(v[5])})
		for _, r := range l.path {
			if err := s.paint(l, r, ink, image.Point{}, v[0], false); err != nil {
				return err
			}
		}
		l.path = nil
		return nil
	case "set":
		if len(f) != 3 {
			return ErrProtocol
		}
		// Multi-touch is a server capability. Burrow sends mouse events only.
		// Miter limits have no effect on our rectangular drawing operations.
		if f[1] == "miter-limit" || f[1] == "multi-touch" {
			return nil
		}
		return ErrProtocol
	}
	return s.apply(op, f)
}

func (s *screen) picture(v []int, mime string, data []byte) error {
	config, decode := png.DecodeConfig, png.Decode
	if mime == "image/jpeg" {
		config, decode = jpeg.DecodeConfig, jpeg.Decode
	}
	size, err := config(bytes.NewReader(data))
	if err != nil {
		return ErrProtocol
	}
	if !remote.ValidSize(size.Width, size.Height) {
		return ErrLimit
	}
	img, err := decode(bytes.NewReader(data))
	if err != nil || img.Bounds().Size() != image.Pt(size.Width, size.Height) {
		return ErrProtocol
	}
	l, err := s.get(v[1])
	if err != nil {
		return err
	}
	return s.paint(l, img.Bounds().Add(image.Pt(v[2], v[3])), img, img.Bounds().Min, v[0], false)
}
