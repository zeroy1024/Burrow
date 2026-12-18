//go:build darwin || linux

package rdp

import (
	"syscall"

	"github.com/ebitengine/purego"
)

const connectionReset = syscall.ECONNRESET

func load(path string) (uintptr, error) {
	return purego.Dlopen(path, purego.RTLD_NOW|purego.RTLD_LOCAL)
}
func unload(handle uintptr)                               { _ = purego.Dlclose(handle) }
func lookup(handle uintptr, name string) (uintptr, error) { return purego.Dlsym(handle, name) }
