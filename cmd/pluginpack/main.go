// Command pluginpack is the offline signer used after platform code signing.
// Only this tool receives the update signing key, never the built workers.
package main

import (
	"archive/zip"
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/zeroy1024/Burrow/internal/domain/plugin"
	"github.com/zeroy1024/Burrow/internal/infra/localfs"
	"github.com/zeroy1024/Burrow/sdk/contract"
	"golang.org/x/mod/semver"
)

func main() {
	if err := build(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

// A workspace signing seed lives outside the package directory. Never
// silently replace a damaged key or follow links to other files.
func developmentKey(path string) (ed25519.PrivateKey, error) {
	if path == "" {
		_, key, err := ed25519.GenerateKey(nil)
		return key, err
	}
	if err := localfs.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err == nil {
		seed := make([]byte, ed25519.SeedSize)
		defer clear(seed)
		rand.Read(seed)
		_, err = f.Write(seed)
		if e := f.Close(); err == nil {
			err = e
		}
		if err != nil {
			return nil, err
		}
		return ed25519.NewKeyFromSeed(seed), nil
	}
	if !errors.Is(err, os.ErrExist) {
		return nil, err
	}
	seed, err := localfs.ReadRegularLimited(path, ed25519.SeedSize)
	defer clear(seed)
	if err != nil {
		return nil, err
	}
	if len(seed) != ed25519.SeedSize {
		return nil, errors.New("invalid development signing seed")
	}
	return ed25519.NewKeyFromSeed(seed), nil
}

func signingKey(dev bool, out, seedPath string) (ed25519.PrivateKey, error) {
	if dev {
		key, err := developmentKey(seedPath)
		if err != nil {
			return nil, err
		}
		return key, os.WriteFile(filepath.Join(out, "dev.pub"), key.Public().(ed25519.PublicKey), 0600)
	}
	b, err := base64.StdEncoding.DecodeString(strings.TrimSpace(os.Getenv("MYGO_UPDATER_PRIVATE_KEY")))
	if err != nil || len(b) != ed25519.PrivateKeySize {
		return nil, errors.New("missing or invalid release signing key")
	}
	key := ed25519.NewKeyFromSeed(b[:ed25519.SeedSize])
	if !bytes.Equal(key, b) || base64.StdEncoding.EncodeToString(key.Public().(ed25519.PublicKey)) != plugin.OfficialKey {
		return nil, errors.New("plugin signing identity mismatch")
	}
	return key, nil
}

func fileInfo(path string) (plugin.File, error) {
	f, err := os.Open(path)
	if err != nil {
		return plugin.File{}, err
	}
	defer f.Close()
	h := sha256.New()
	n, err := io.Copy(h, f)
	if n == 0 || n > plugin.MaxPackage {
		return plugin.File{}, plugin.ErrInvalid
	}
	return plugin.File{Name: filepath.Base(path), Size: n, SHA256: hex.EncodeToString(h.Sum(nil))}, err
}

func pack(key ed25519.PrivateKey, rel plugin.Release, src, out string) (plugin.Artifact, error) {
	a := plugin.Artifact{Release: rel}
	m := plugin.Manifest{Release: rel}
	d := contract.OfficialManifest(rel.ID, rel.Version)
	m.SDK = &d
	var sum int64
	for _, name := range rel.FilesRequired() {
		f, err := fileInfo(filepath.Join(src, name))
		if err != nil {
			return a, err
		}
		sum += f.Size
		m.Files = append(m.Files, f)
	}
	if sum > plugin.MaxPackage {
		return a, plugin.ErrInvalid
	}
	data, err := plugin.Sign(key, "manifest", m)
	if err != nil {
		return a, err
	}
	tmp, err := os.CreateTemp(out, ".pack-*")
	if err != nil {
		return a, err
	}
	defer os.Remove(tmp.Name())
	defer tmp.Close()
	z := zip.NewWriter(tmp)
	meta, err := z.Create(plugin.ManifestFile)
	if err != nil {
		return a, err
	}
	if _, err = meta.Write(data); err != nil {
		return a, err
	}
	for _, f := range m.Files {
		entry, err := z.Create(f.Name)
		if err != nil {
			return a, err
		}
		file, err := os.Open(filepath.Join(src, f.Name))
		if err != nil {
			return a, err
		}
		h := sha256.New()
		n, err := io.Copy(io.MultiWriter(entry, h), file)
		_ = file.Close()
		if err != nil || n != f.Size || hex.EncodeToString(h.Sum(nil)) != f.SHA256 {
			return a, plugin.ErrInvalid
		}
	}
	if err = z.Close(); err != nil {
		return a, err
	}
	if err = tmp.Close(); err != nil {
		return a, err
	}
	archive := filepath.Join(out, rel.ArchiveName())
	if err = os.Rename(tmp.Name(), archive); err != nil {
		return a, err
	}
	a.Archive, err = fileInfo(archive)
	return a, err
}

func build() error {
	src := flag.String("src", "", "staging directory")
	out := flag.String("out", "", "package directory")
	target := flag.String("target", plugin.Target(), "os-arch")
	ids := flag.String("ids", strings.Join(plugin.IDs(), ","), "comma-separated plugin IDs")
	version := flag.String("version", "", "semantic version")
	dev := flag.Bool("dev", false, "sign for a development build")
	seed := flag.String("dev-seed", "", "optional workspace development seed outside the output")
	flag.Parse()
	if !*dev && *seed != "" || *version == "" || semver.Canonical("v"+*version) != "v"+*version || *src == "" || *out == "" {
		return plugin.ErrInvalid
	}
	switch *target {
	case "darwin-arm64", "darwin-amd64", "windows-amd64", "windows-arm64", "linux-arm64", "linux-amd64":
	default:
		return plugin.ErrInvalid
	}
	if err := os.MkdirAll(*out, 0700); err != nil {
		return err
	}
	key, err := signingKey(*dev, *out, *seed)
	if err != nil {
		return err
	}
	defer clear(key)
	now := time.Now()
	index := plugin.Index{Target: *target, Issued: now.Unix(), Expires: now.AddDate(0, 6, 0).Unix()}
	seen := make(map[string]bool)
	for _, id := range strings.Split(*ids, ",") {
		if !plugin.Known(id) || seen[id] {
			return plugin.ErrInvalid
		}
		seen[id] = true
		r := plugin.Release{ID: id, Target: *target, API: plugin.Protocol, Version: *version, Capability: plugin.Capability(id)}
		a, err := pack(key, r, filepath.Join(*src, id), *out)
		if err != nil {
			return err
		}
		fmt.Printf("%s (%d bytes)\n", a.Archive.Name, a.Archive.Size)
		index.Artifacts = append(index.Artifacts, a)
	}
	b, err := plugin.Sign(key, "index", index)
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(*out, plugin.IndexName(*target)), b, 0600)
}
