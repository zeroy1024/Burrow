package main

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

func TestDevelopmentKeyScope(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "private", "workspace.seed")
	a, err := developmentKey(path)
	if err != nil {
		t.Fatal(err)
	}
	b, err := developmentKey(path)
	if err != nil || !bytes.Equal(a, b) {
		t.Fatal("development identity rotated", err)
	}
	c, err := developmentKey("")
	if err != nil || bytes.Equal(a, c) {
		t.Fatal("ephemeral build reused workspace key", err)
	}
	if err = os.WriteFile(path, []byte("invalid"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err = developmentKey(path); err == nil {
		t.Fatal("corrupt signing identity silently replaced")
	}
}
