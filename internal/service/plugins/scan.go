package plugins

import (
	"debug/elf"
	"debug/macho"
	"debug/pe"
	"os"
	"slices"
	"strings"
)

// Only inspect imports of authenticated binaries. Imported functions include
// runtime and dead code. A static binary may use direct syscalls instead.
func scanNative(path string) (out []string) {
	defer func() {
		if recover() != nil {
			out = []string{"unknown"}
		}
	}()
	f, err := os.Open(path)
	if err != nil {
		return []string{"unknown"}
	}
	defer f.Close()
	var names []string
	if m, e := macho.NewFile(f); e == nil {
		names, err = m.ImportedSymbols()
	} else if l, e := elf.NewFile(f); e == nil {
		symbols, e := l.ImportedSymbols()
		err = e
		for _, s := range symbols {
			names = append(names, s.Name)
		}
	} else if p, e := pe.NewFile(f); e == nil {
		names, err = p.ImportedSymbols()
	} else {
		return []string{"unknown"}
	}
	if err != nil || len(names) == 0 {
		return []string{"unknown"}
	}
	return classifyImports(names)
}
func classifyImports(names []string) []string {
	var out []string
	for _, n := range names {
		n, _, _ = strings.Cut(strings.ToLower(strings.TrimLeft(n, "_")), ":")
		n, _, _ = strings.Cut(n, "$")
		var k string
		switch n {
		case "socket", "connect", "getaddrinfo", "sendto", "wsasocketw", "wsaconnect":
			k = "network"
		case "open", "openat", "fopen", "unlink", "createfilew", "deletefilew":
			k = "files"
		case "execve", "posix_spawn", "posix_spawnp", "fork", "system", "createprocessw", "shellexecutew":
			k = "process"
		case "openclipboard", "getclipboarddata", "setclipboarddata":
			k = "clipboard"
		default:
			continue
		}
		if !slices.Contains(out, k) {
			out = append(out, k)
		}
	}
	slices.Sort(out)
	return out
}
