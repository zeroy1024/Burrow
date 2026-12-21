//go:build darwin || linux || windows

package mesh

import (
	"os"
	"path/filepath"
	"runtime"
	"sync"

	"github.com/ebitengine/purego"
	"github.com/zeroy1024/Burrow/core/domain/errcode"
)

var (
	libraryMu  sync.Mutex
	libraryDir string
)

// SetLibraryDir overrides the directory searched for native mesh shared
// libraries (libeasytier_core, libzt). Passing an empty string restores the
// default executable-relative lookup.
func SetLibraryDir(dir string) {
	if dir != "" {
		dir = filepath.Clean(dir)
	}
	libraryMu.Lock()
	libraryDir = dir
	libraryMu.Unlock()
}

func resolveLibraryDir() (string, error) {
	libraryMu.Lock()
	dir := libraryDir
	libraryMu.Unlock()
	if dir != "" {
		return dir, nil
	}
	bin, err := os.Executable()
	if err != nil {
		return "", err
	}
	base := filepath.Dir(bin)
	if runtime.GOOS == "darwin" && filepath.Base(base) == "MacOS" {
		base = filepath.Join(filepath.Dir(base), "Resources")
	}
	return base, nil
}

func bindLibrary(name string, symbols map[string]any) error {
	base, err := resolveLibraryDir()
	if err != nil {
		return err
	}
	if !filepath.IsAbs(base) {
		return errcode.New("meshLibraryUnavailable")
	}
	ext := map[string]string{"windows": ".dll", "darwin": ".dylib", "linux": ".so"}[runtime.GOOS]
	lib, err := openLibrary(filepath.Join(base, name+ext))
	if err != nil {
		return errcode.New("meshLibraryUnavailable")
	}
	for key, dst := range symbols {
		ptr, e := symbol(lib, key)
		if e != nil {
			return errcode.New("meshLibraryUnavailable")
		}
		purego.RegisterFunc(dst, ptr)
	}
	return nil
}
