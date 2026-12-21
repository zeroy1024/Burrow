//go:build darwin || linux || windows

package rdp

import (
	"os"
	"path/filepath"
	"runtime"
	"sync"

	"github.com/ebitengine/purego"
	"github.com/zeroy1024/Burrow/core/domain/errcode"
)

var (
	libraryMu     sync.Mutex
	libraryDir    string
	loadedLib     *library
	loadedLibDir  string
	loadedLibErr  error
	loadedLibDone bool
)

// SetLibraryDir overrides the directory searched for burrow_rdp. Passing an
// empty string restores the default executable-relative lookup.
func SetLibraryDir(dir string) {
	if dir != "" {
		dir = filepath.Clean(dir)
	}
	libraryMu.Lock()
	libraryDir = dir
	if loadedLib == nil {
		loadedLibDone = false
		loadedLibErr = nil
	}
	libraryMu.Unlock()
}

func defaultLibraryDir() (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	dir := filepath.Dir(exe)
	if runtime.GOOS == "darwin" && filepath.Base(dir) == "MacOS" {
		dir = filepath.Join(filepath.Dir(dir), "Resources")
	}
	return dir, nil
}

func resolveLibraryDirLocked() (string, error) {
	if libraryDir != "" {
		return libraryDir, nil
	}
	return defaultLibraryDir()
}

// Keep paths independent of the current directory and of untrusted profiles.
func installed() (*library, error) {
	libraryMu.Lock()
	defer libraryMu.Unlock()
	if loadedLib != nil {
		return loadedLib, nil
	}
	dir, err := resolveLibraryDirLocked()
	if err != nil {
		return nil, err
	}
	if loadedLibDone && loadedLibDir == dir {
		return nil, loadedLibErr
	}
	ext := map[string]string{"windows": ".dll", "darwin": ".dylib", "linux": ".so"}[runtime.GOOS]
	api, err := loadLibrary(filepath.Join(dir, "burrow_rdp"+ext))
	loadedLibDir = dir
	loadedLibDone = true
	loadedLib = api
	loadedLibErr = err
	return api, err
}

func loadLibrary(path string) (*library, error) {
	bad := errcode.New("rdpLibrary")
	if !filepath.IsAbs(path) {
		return nil, bad
	}
	h, err := load(path)
	if err != nil {
		return nil, bad
	}
	valid := false
	defer func() {
		if !valid {
			unload(h)
		}
	}()
	api := &library{}
	for name, fn := range map[string]any{"tls": &api.tls, "abi": &api.abi, "create": &api.create, "call": &api.call, "free": &api.free} {
		p, err := lookup(h, "burrow_rdp_"+name)
		if err != nil || p == 0 {
			return nil, bad
		}
		purego.RegisterFunc(fn, p)
	}
	if api.abi() != 3 {
		return nil, bad
	}
	valid = true
	return api, nil
}
