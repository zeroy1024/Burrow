//go:build windows

package rdp

import "golang.org/x/sys/windows"

const connectionReset = windows.WSAECONNRESET

func load(path string) (uintptr, error) {
	h, err := windows.LoadLibraryEx(path, 0, windows.LOAD_LIBRARY_SEARCH_DLL_LOAD_DIR|windows.LOAD_LIBRARY_SEARCH_SYSTEM32)
	return uintptr(h), err
}
func unload(handle uintptr) { _ = windows.FreeLibrary(windows.Handle(handle)) }
func lookup(handle uintptr, name string) (uintptr, error) {
	return windows.GetProcAddress(windows.Handle(handle), name)
}
