// Package plugins manages installed, per-platform versions outside the
// application bundle. It never discovers executable code by scanning PATH.
package plugins

import (
	"archive/zip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/zeroy1024/Burrow/internal/domain/plugin"
	"github.com/zeroy1024/Burrow/internal/infra/localfs"
	"golang.org/x/mod/semver"
)

func validVersion(v string) bool {
	return len(v) > 0 && len(v) <= 64 && semver.Canonical("v"+v) == "v"+v
}

func validRelease(r plugin.Release) bool {
	return plugin.Known(r.ID) && r.Capability == plugin.Capability(r.ID) && r.API == plugin.Protocol &&
		r.Target == plugin.Target() && validVersion(r.Version)
}

func validFile(f plugin.File) bool {
	if f.Size <= 0 || f.Size > plugin.MaxPackage || len(f.SHA256) != 64 {
		return false
	}
	_, err := hex.DecodeString(f.SHA256)
	return err == nil
}

func readManifest(raw []byte) (plugin.Manifest, error) {
	var m plugin.Manifest
	if plugin.DecodeMetadata(raw, &m) != nil || !validRelease(m.Release) {
		return m, plugin.ErrInvalid
	}
	if m.SDK != nil && !m.SDK.ValidOfficial(m.ID, m.Version) {
		return m, plugin.ErrInvalid
	}
	expected := m.FilesRequired()
	if len(m.Files) != len(expected) {
		return m, plugin.ErrInvalid
	}
	var sum int64
	seen := map[string]bool{}
	for _, f := range m.Files {
		if !slices.Contains(expected, f.Name) || seen[f.Name] || !validFile(f) {
			return m, plugin.ErrInvalid
		}
		seen[f.Name] = true
		sum += f.Size
	}
	if sum > plugin.MaxPackage {
		return m, plugin.ErrInvalid
	}
	return m, nil
}

func copyVerified(ctx context.Context, r io.Reader, dst io.Writer, f plugin.File) error {
	h := sha256.New()
	if err := ctx.Err(); err != nil {
		return err
	}
	n, err := io.Copy(io.MultiWriter(dst, h), io.LimitReader(r, f.Size+1))
	if err != nil || n != f.Size || hex.EncodeToString(h.Sum(nil)) != f.SHA256 {
		return plugin.ErrInvalid
	}
	return ctx.Err()
}

func readSmall(r io.Reader) ([]byte, error) {
	b, err := io.ReadAll(io.LimitReader(r, plugin.MaxMetadata+1))
	if err != nil || len(b) > plugin.MaxMetadata {
		return nil, plugin.ErrInvalid
	}
	return b, nil
}

func regularDir(dir string) bool {
	info, err := os.Lstat(dir)
	return err == nil && info.IsDir() && info.Mode()&os.ModeSymlink == 0
}

// Extract into a private, fresh directory. Use the closed set of local names
// as paths. Nothing in the archive can choose a destination or an executable.
func extract(ctx context.Context, input *os.File, dir string) (plugin.Manifest, error) {
	var m plugin.Manifest
	info, err := input.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() > plugin.MaxPackage {
		return m, plugin.ErrInvalid
	}
	z, err := zip.NewReader(input, info.Size())
	if err != nil || len(z.File) > 12 {
		return m, plugin.ErrInvalid
	}
	files := make(map[string]*zip.File)
	for _, f := range z.File {
		if !f.Mode().IsRegular() || files[f.Name] != nil || !localfs.ValidName(f.Name) || f.UncompressedSize64 > plugin.MaxPackage {
			return m, plugin.ErrInvalid
		}
		files[f.Name] = f
	}
	meta := files[plugin.ManifestFile]
	if meta == nil || meta.UncompressedSize64 > plugin.MaxMetadata {
		return m, plugin.ErrInvalid
	}
	r, err := meta.Open()
	if err != nil {
		return m, plugin.ErrInvalid
	}
	raw, err := readSmall(r)
	_ = r.Close()
	if err != nil {
		return m, err
	}
	m, err = readManifest(raw)
	if err != nil || len(files) != len(m.Files)+1 {
		return m, plugin.ErrInvalid
	}
	for _, f := range m.Files {
		src := files[f.Name]
		if src == nil || src.UncompressedSize64 != uint64(f.Size) {
			return m, plugin.ErrInvalid
		}
		r, err := src.Open()
		if err != nil {
			return m, plugin.ErrInvalid
		}
		mode := os.FileMode(0600)
		if f.Name == m.Executable() {
			mode = 0700
		}
		dst, err := os.OpenFile(filepath.Join(dir, f.Name), os.O_CREATE|os.O_EXCL|os.O_WRONLY, mode)
		if err == nil {
			err = copyVerified(ctx, r, dst, f)
			if err == nil {
				err = dst.Sync()
			}
			if e := dst.Close(); err == nil {
				err = e
			}
		}
		_ = r.Close()
		if err != nil {
			return m, err
		}
	}
	return m, os.WriteFile(filepath.Join(dir, plugin.ManifestFile), raw, 0600)
}

// Only opaque, host-created directory names may be used for active slots.
// Untrusted local state must not turn a cleanup into an arbitrary deletion.
func validSlot(id, slot string) bool {
	tail, ok := strings.CutPrefix(slot, id+"-")
	if !ok || len(tail) != 32 {
		return false
	}
	_, err := hex.DecodeString(tail)
	return err == nil
}

func (m *Manager) inspect(ctx context.Context, id, slot string, full bool) (plugin.Manifest, error) {
	var meta plugin.Manifest
	if !validSlot(id, slot) {
		return meta, plugin.ErrInvalid
	}
	return m.inspectDir(ctx, id, filepath.Join(m.root, slot), full)
}

func (m *Manager) inspectDir(ctx context.Context, id, dir string, full bool) (plugin.Manifest, error) {
	var meta plugin.Manifest
	if !regularDir(m.root) || !regularDir(dir) {
		return meta, plugin.ErrInvalid
	}
	raw, err := localfs.ReadRegularLimited(filepath.Join(dir, plugin.ManifestFile), plugin.MaxMetadata)
	if err != nil {
		return meta, plugin.ErrInvalid
	}
	meta, err = readManifest(raw)
	if err != nil || meta.ID != id {
		return meta, plugin.ErrInvalid
	}
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != len(meta.Files)+1 {
		return meta, plugin.ErrInvalid
	}
	for _, f := range meta.Files {
		path := filepath.Join(dir, f.Name)
		st, err := os.Lstat(path)
		if err != nil || !st.Mode().IsRegular() || st.Size() != f.Size {
			return meta, plugin.ErrInvalid
		}
		if !full {
			continue
		}
		src, err := localfs.OpenFile(path, os.O_RDONLY, 0)
		if err != nil {
			return meta, plugin.ErrInvalid
		}
		err = copyVerified(ctx, src, io.Discard, f)
		_ = src.Close()
		if err != nil {
			return meta, err
		}
	}
	return meta, nil
}

func validateIndex(b []byte, now int64) (plugin.Index, error) {
	var index plugin.Index
	if plugin.DecodeMetadata(b, &index) != nil || index.Target != plugin.Target() || index.Issued <= 0 ||
		index.Issued > now+300 || index.Expires <= now || index.Expires <= index.Issued || len(index.Artifacts) == 0 {
		return index, plugin.ErrInvalid
	}
	seen := map[string]bool{}
	for _, a := range index.Artifacts {
		if !validRelease(a.Release) || seen[a.ID] || !validFile(a.Archive) || a.Archive.Name != a.ArchiveName() {
			return index, plugin.ErrInvalid
		}
		seen[a.ID] = true
	}
	return index, nil
}
