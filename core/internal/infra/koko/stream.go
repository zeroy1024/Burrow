// Package koko implements the binary JMS-KOKO terminal transport.
// Each connection creates one primary terminal and owns its WebSocket.
package koko

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/coder/websocket"
	"github.com/zeroy1024/Burrow/core/domain/errcode"
	remote "github.com/zeroy1024/Burrow/core/domain/remote"
)

const (
	Protocol   = "JMS-KOKO"
	input      = 1
	output     = 2
	command    = 3
	failure    = 4
	create     = 6
	closed     = 7
	headerSize = 6
	maxPayload = 10 << 20
)

type control struct {
	Command string `json:"command"`
	ID      uint32 `json:"terminalId"`
	Request string `json:"requestId,omitempty"`
	Params  struct {
		Data       string `json:"data"`
		ID         string `json:"id"`
		TerminalID uint32 `json:"terminalId"`
		Type       string `json:"type"`
	} `json:"params"`
}

type Stream struct {
	ctx        context.Context
	cancel     context.CancelFunc
	socket     *websocket.Conn
	id         uint32
	policy     *remote.Policy
	grants     remote.Grants // receive loop only
	inputMu    sync.Mutex
	sizeMu     sync.Mutex
	cols, rows int
	reader     *io.PipeReader
	done       chan struct{}
	err        error
	once       sync.Once
}

var errFrame = errcode.New("remoteKokoProtocol")
var errLost = errcode.New("remoteDisconnected")

func parseEnvelope(b []byte) (byte, []byte, error) {
	if len(b) < headerSize || b[0] != 1 || len(b) > headerSize+maxPayload || int(binary.BigEndian.Uint32(b[2:])) != len(b)-headerSize {
		return 0, nil, errFrame
	}
	return b[1], b[headerSize:], nil
}

func (s *Stream) read(ctx context.Context) (byte, []byte, error) {
	typ, b, err := s.socket.Read(ctx)
	if err != nil {
		if ctx.Err() != nil {
			return 0, nil, ctx.Err()
		}
		if websocket.CloseStatus(err) == websocket.StatusNormalClosure {
			return 0, nil, io.EOF
		}
		return 0, nil, errLost
	}
	if typ != websocket.MessageBinary {
		return 0, nil, errFrame
	}
	return parseEnvelope(b)
}

func (s *Stream) send(ctx context.Context, kind byte, payload []byte) error {
	if len(payload) > maxPayload {
		return errFrame
	}
	frame := make([]byte, headerSize+len(payload))
	frame[0], frame[1] = 1, kind
	binary.BigEndian.PutUint32(frame[2:], uint32(len(payload)))
	copy(frame[headerSize:], payload)
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if err := s.socket.Write(ctx, websocket.MessageBinary, frame); err != nil {
		return errLost
	}
	return nil
}

func (s *Stream) sendCommand(ctx context.Context, op, data string) error {
	msg := control{Command: op, ID: s.id}
	msg.Params.Data, msg.Params.TerminalID, msg.Params.Type = data, s.id, op
	if s.id != 0 {
		msg.Params.ID = strconv.FormatUint(uint64(s.id), 10)
	}
	raw, err := json.Marshal(msg)
	if err != nil {
		return err
	}
	return s.send(ctx, command, raw)
}

func (s *Stream) control(ctx context.Context, msg control) error {
	if msg.ID != 0 && msg.ID != s.id {
		return errFrame
	}
	switch msg.Command {
	case "PING":
		return s.sendCommand(ctx, "PONG", "")
	case "TERMINAL_SESSION_PAUSE":
		s.policy.Pause(true)
	case "TERMINAL_SESSION_RESUME":
		s.policy.Pause(false)
	case "TERMINAL_PERM_EXPIRED":
		s.policy.Expire(true)
	case "TERMINAL_PERM_VALID":
		s.policy.Expire(false)
	case "CONNECT", "TERMINAL_SESSION":
		var data struct {
			Permission *struct {
				Actions []string `json:"actions"`
			} `json:"permission"`
			Policy *remote.ClipboardPolicy `json:"clipboard_policy"`
		}
		if msg.Params.Data != "" && json.Unmarshal([]byte(msg.Params.Data), &data) != nil {
			return errFrame
		}
		// CONNECT grants are an action list. A later TERMINAL_SESSION can
		// carry just the session ID and recording metadata.
		if data.Permission != nil {
			s.grants.Copy = slices.Contains(data.Permission.Actions, "copy")
			s.grants.Paste = slices.Contains(data.Permission.Actions, "paste")
		}
		if data.Policy != nil {
			s.grants.Clipboard = *data.Policy
		}
		if msg.Command == "CONNECT" || data.Permission != nil || data.Policy != nil {
			s.policy.SetGrants(s.grants)
		}
	case "ERROR", "TERMINAL_ERROR":
		return errLost
	case "CLOSE":
		return io.EOF
	case "":
		return errFrame
	}
	return nil
}

// Open owns socket on both success and failure. No credential or query string
// is included in transport errors returned to the user.
func Open(parent context.Context, socket *websocket.Conn, cols, rows int, changed func()) (*Stream, error) {
	if socket.Subprotocol() != Protocol || cols <= 0 || rows <= 0 {
		socket.CloseNow()
		return nil, errFrame
	}
	socket.SetReadLimit(maxPayload + headerSize)
	ctx, cancel := context.WithCancel(parent)
	s := &Stream{ctx: ctx, cancel: cancel, socket: socket, policy: remote.NewPolicy(changed), cols: cols, rows: rows, done: make(chan struct{})}
	setup, finish := context.WithTimeout(ctx, 30*time.Second)
	defer finish()
	if err := s.init(setup); err != nil {
		cancel()
		socket.CloseNow()
		return nil, err
	}
	reader, writer := io.Pipe()
	s.reader = reader
	stop := context.AfterFunc(ctx, func() { reader.Close(); socket.CloseNow() })
	go func() {
		err := s.loop(writer)
		if errors.Is(err, io.EOF) || ctx.Err() != nil {
			err = nil
		}
		s.err = err
		s.policy.Close()
		writer.CloseWithError(err)
		stop()
		cancel()
		socket.CloseNow()
		close(s.done)
	}()
	return s, nil
}

func (s *Stream) init(ctx context.Context) error {
	request := rand.Text()
	sent := false
	for {
		typ, b, err := s.read(ctx)
		if err != nil {
			return err
		}
		if typ == failure || typ == closed {
			return errLost
		}
		var msg control
		if typ != command || json.Unmarshal(b, &msg) != nil {
			return errFrame
		}
		if msg.Command == "created" {
			if !sent || msg.ID == 0 || msg.Request != request {
				return errFrame
			}
			s.id = msg.ID
			return nil
		}
		if err := s.control(ctx, msg); err != nil {
			return err
		}
		if msg.Command == "CONNECT" {
			if sent {
				return errFrame
			}
			sent = true
			payload, err := json.Marshal(map[string]any{"requestId": request, "params": map[string]any{"type": "primary", "rows": s.rows, "cols": s.cols}})
			if err != nil {
				return err
			}
			if err = s.send(ctx, create, payload); err != nil {
				return err
			}
		}
	}
}

func (s *Stream) loop(w io.Writer) error {
	for {
		typ, b, err := s.read(s.ctx)
		if err != nil {
			return err
		}
		switch typ {
		case output:
			if len(b) < 4 || binary.BigEndian.Uint32(b) != s.id {
				return errFrame
			}
			if _, err = w.Write(b[4:]); err != nil {
				return err
			}
		case command:
			var msg control
			if json.Unmarshal(b, &msg) != nil || msg.Command == "created" || msg.Command == "CONNECT" {
				return errFrame
			}
			if err = s.control(s.ctx, msg); err != nil {
				return err
			}
		case failure:
			return errLost
		case closed:
			var msg struct {
				ID     uint32 `json:"terminalId"`
				Reason string `json:"reason"`
			}
			if json.Unmarshal(b, &msg) != nil || msg.ID != 0 && msg.ID != s.id {
				return errFrame
			}
			if msg.Reason != "" {
				return errLost
			}
			return io.EOF
		default:
			return errFrame
		}
	}
}

func (s *Stream) Read(b []byte) (int, error) { return s.reader.Read(b) }
func (s *Stream) Write(b []byte) (int, error) {
	before := s.policy.State()
	if !before.Active() {
		return len(b), nil
	}
	if len(b) > maxPayload-4 {
		return 0, errFrame
	}
	s.inputMu.Lock()
	defer s.inputMu.Unlock()
	if s.policy.State() != before {
		return len(b), nil
	}
	payload := binary.BigEndian.AppendUint32(nil, s.id)
	if err := s.send(s.ctx, input, append(payload, b...)); err != nil {
		return 0, err
	}
	return len(b), nil
}
func (s *Stream) Size() (int, int) {
	s.sizeMu.Lock()
	defer s.sizeMu.Unlock()
	return s.cols, s.rows
}
func (s *Stream) Resize(cols, rows int) error {
	if cols <= 0 || rows <= 0 || cols > 65535 || rows > 65535 {
		return errFrame
	}
	s.inputMu.Lock()
	defer s.inputMu.Unlock()
	b, err := json.Marshal(map[string]int{"cols": cols, "rows": rows})
	if err != nil {
		return err
	}
	if err = s.sendCommand(s.ctx, "TERMINAL_RESIZE", string(b)); err != nil {
		return err
	}
	s.sizeMu.Lock()
	s.cols, s.rows = cols, rows
	s.sizeMu.Unlock()
	return nil
}
func (s *Stream) Policy() *remote.Policy { return s.policy }
func (s *Stream) Wait() error            { <-s.done; return s.err }
func (s *Stream) Close() error {
	s.once.Do(func() { s.cancel(); s.reader.Close() })
	return nil
}
