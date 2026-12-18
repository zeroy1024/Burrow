package plugin

import (
	"bytes"
	"crypto/ed25519"
	"encoding/json"
	"io"
	"strings"

	"github.com/zeroy1024/Burrow/sdk/contract"
)

const (
	MaxPackage   = 128 << 20
	MaxMetadata  = 128 << 10
	ManifestFile = "plugin.json"
)

type File struct {
	Name   string `json:"name"`
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256"`
}
type Release struct {
	ID         string `json:"id"`
	Version    string `json:"version"`
	Target     string `json:"target"`
	API        int    `json:"api"`
	Capability string `json:"capability"`
}
type Manifest struct {
	SDK *contract.Manifest `json:"sdk,omitempty"`
	Release
	Files []File `json:"files"`
}
type Artifact struct {
	Release
	Archive File `json:"archive"`
}
type Index struct {
	Target    string     `json:"target"`
	Issued    int64      `json:"issued"`
	Expires   int64      `json:"expires"`
	Artifacts []Artifact `json:"artifacts"`
}
type envelope struct {
	Payload   []byte `json:"payload"`
	Signature []byte `json:"signature"`
}

func decode(b []byte, v any) error {
	d := json.NewDecoder(bytes.NewReader(b))
	d.DisallowUnknownFields()
	if d.Decode(v) != nil || d.Decode(&struct{}{}) != io.EOF {
		return ErrInvalid
	}
	return nil
}

func signedBytes(kind string, payload []byte) []byte {
	return append([]byte("Burrow official plugin v1\x00"+kind+"\x00"), payload...)
}

func Sign(key ed25519.PrivateKey, kind string, value any) ([]byte, error) {
	payload, err := json.Marshal(value)
	if err != nil || len(key) != ed25519.PrivateKeySize {
		return nil, ErrInvalid
	}
	data, err := json.Marshal(envelope{payload, ed25519.Sign(key, signedBytes(kind, payload))})
	if len(data) > MaxMetadata {
		return nil, ErrInvalid
	}
	return data, err
}

// DecodeMetadata accepts plain JSON and the historical base64 envelope.
// A signature in an old envelope is ignored, never used as a trust signal.
func DecodeMetadata(data []byte, value any) error {
	if len(data) > MaxMetadata {
		return ErrInvalid
	}
	var e struct {
		Payload   []byte          `json:"payload"`
		Signature json.RawMessage `json:"signature"`
	}
	if decode(data, &e) == nil && len(e.Payload) > 0 {
		return decode(e.Payload, value)
	}
	return decode(data, value)
}

func IndexName(target string) string { return "plugins-" + target + ".json" }
func (r Release) ArchiveName() string {
	return "burrow-plugin-" + r.ID + "-" + r.Version + "-" + r.Target + ".zip"
}
func (r Release) Executable() string {
	name := "burrow-" + r.ID
	if strings.HasPrefix(r.Target, "windows-") {
		name += ".exe"
	}
	return name
}

// Exact flat file set. The loader never accepts paths or entry points from a manifest.
func (r Release) FilesRequired() []string {
	system, _, _ := strings.Cut(r.Target, "-")
	suffix := map[string]string{"darwin": ".dylib", "linux": ".so", "windows": ".dll"}[system]
	names := []string{r.Executable(), "LICENSE", "THIRD_PARTY_NOTICES.md"}
	switch r.ID {
	case ZeroTier:
		names = append(names, "libzt"+suffix)
	case EasyTier:
		names = append(names, "libeasytier_core"+suffix)
	case RDP:
		names = append(names, "burrow_rdp"+suffix, "rdp-dependencies.json", "rdp-licenses.txt")
	}
	return names
}
