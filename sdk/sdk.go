// Package sdk supports official desktop plugin sessions.
// stdout is reserved for framed JSON. Use stderr for local diagnostics.
package sdk

import (
	"encoding/binary"
	"encoding/json"
	"io"
	"os"

	"github.com/zeroy1024/Burrow/sdk/contract"
)

type message struct {
	Stream  *contract.StreamOffer `json:",omitempty"`
	ID      uint64
	Method  string          `json:",omitempty"`
	Body    json.RawMessage `json:",omitempty"`
	Reply   bool            `json:",omitempty"`
	Failure json.RawMessage `json:",omitempty"`
	Cancel  bool            `json:",omitempty"`
}

func read() (message, error) {
	var m message
	var n uint32
	if binary.Read(os.Stdin, binary.BigEndian, &n) != nil || n == 0 || n > contract.MaxMessage {
		return m, contract.ErrInvalid
	}
	b := make([]byte, n)
	if _, err := io.ReadFull(os.Stdin, b); err != nil {
		return m, err
	}
	err := contract.Decode(b, &m)
	return m, err
}
func write(m message, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	m.Body = b
	raw, err := json.Marshal(m)
	if err != nil || len(raw) > contract.MaxMessage {
		return contract.ErrInvalid
	}
	if err = binary.Write(os.Stdout, binary.BigEndian, uint32(len(raw))); err != nil {
		return err
	}
	_, err = os.Stdout.Write(raw)
	return err
}
func greet(id string, descriptor *contract.DesktopProvider) error {
	hello, err := read()
	if err != nil || hello.Method != "hello" || hello.Stream != nil || hello.ID == 0 || hello.Cancel || hello.Reply || hello.Failure != nil {
		return contract.ErrInvalid
	}
	return write(message{ID: hello.ID, Reply: true}, struct {
		ID       string
		Protocol int
		Desktop  *contract.DesktopProvider `json:",omitempty"`
	}{id, contract.Protocol, descriptor})
}
