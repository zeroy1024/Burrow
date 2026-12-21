//go:build ignore

package main

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

func verifyArtifact(pub ed25519.PublicKey, dir, rawURL string, size int64, sigB64 string) error {
	parts := strings.Split(rawURL, "/")
	name := parts[len(parts)-1]
	data, err := os.ReadFile(filepath.Join(dir, name))
	if err != nil {
		return err
	}
	if int64(len(data)) != size {
		return fmt.Errorf("%s size %d != manifest %d", name, len(data), size)
	}
	sig, err := base64.StdEncoding.DecodeString(strings.TrimSpace(sigB64))
	if err != nil {
		return err
	}
	sum := sha256.Sum256(data)
	if !ed25519.Verify(pub, sum[:], sig) {
		return fmt.Errorf("ed25519 signature verification failed for %s", name)
	}
	return nil
}

func main() {
	if len(os.Args) < 3 {
		panic("usage: go run tools/check/verify_update_sig.go <mygo.json> <update-*.json>...")
	}
	cfgBytes, err := os.ReadFile(os.Args[1])
	if err != nil {
		panic(err)
	}
	var cfg struct {
		Updates struct {
			PublicKey string `json:"publicKey"`
		} `json:"updates"`
	}
	if err := json.Unmarshal(cfgBytes, &cfg); err != nil {
		panic(err)
	}
	pubBytes, err := base64.StdEncoding.DecodeString(strings.TrimSpace(cfg.Updates.PublicKey))
	if err != nil || len(pubBytes) != ed25519.PublicKeySize {
		panic("invalid updates.publicKey")
	}
	pub := ed25519.PublicKey(pubBytes)
	for _, manifestPath := range os.Args[2:] {
		raw, err := os.ReadFile(manifestPath)
		if err != nil {
			panic(err)
		}
		var m struct {
			URL       string `json:"url"`
			Size      int64  `json:"size"`
			Signature string `json:"signature"`
			Deltas    []struct {
				URL       string `json:"url"`
				Size      int64  `json:"size"`
				Signature string `json:"signature"`
			} `json:"deltas"`
		}
		if err := json.Unmarshal(raw, &m); err != nil {
			panic(err)
		}
		dir := filepath.Dir(manifestPath)
		if err := verifyArtifact(pub, dir, m.URL, m.Size, m.Signature); err != nil {
			panic(err)
		}
		for _, d := range m.Deltas {
			if err := verifyArtifact(pub, dir, d.URL, d.Size, d.Signature); err != nil {
				panic(err)
			}
		}
	}
}
