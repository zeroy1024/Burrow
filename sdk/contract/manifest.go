// Package contract contains the official Burrow plugin wire types.
package contract

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	API        = 1
	Protocol   = 1
	MaxMessage = 1 << 20
)

type Permissions struct {
	Native string `json:"native,omitempty"`
}
type Provider struct {
	ID    string `json:"id"`
	Type  string `json:"type"`
	Title string `json:"title"`
}
type Manifest struct {
	ManifestVersion int         `json:"manifestVersion"`
	API             int         `json:"api"`
	ID              string      `json:"id"`
	Name            string      `json:"name"`
	Version         string      `json:"version"`
	Runtime         string      `json:"runtime"`
	Providers       []Provider  `json:"providers"`
	Permissions     Permissions `json:"permissions"`
}

var ErrInvalid = errors.New("invalid Burrow plugin")

func Label(s string, limit int) bool {
	return s != "" && len(s) <= limit && strings.TrimSpace(s) == s && utf8.ValidString(s) && strings.IndexFunc(s, func(r rune) bool { return !unicode.IsPrint(r) }) < 0
}

func Decode(data []byte, dst any) error {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if !utf8.Valid(data) || dec.Decode(dst) != nil || dec.Decode(new(any)) != io.EOF {
		return ErrInvalid
	}
	return nil
}
