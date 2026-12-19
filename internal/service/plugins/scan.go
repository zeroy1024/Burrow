package plugins

import (
	"context"
	"debug/elf"
	"debug/macho"
	"debug/pe"
	"encoding/json"
	"os"
	"os/exec"
	"runtime"
	"runtime/debug"
	"slices"
	"strings"
	"time"

	"github.com/zeroy1024/Burrow/internal/domain/plugin"
	"github.com/zeroy1024/Burrow/internal/infra/localfs"
)

const scanArg = "--burrow-internal-scan-imports"

// Re-exec the host (including test hosts) before starting the UI or opening
// the store. Never execute the candidate or give the parser a path to reopen.
func init() {
	if len(os.Args) != 2 || os.Args[1] != scanArg {
		return
	}
	st, err := os.Stdin.Stat()
	if err != nil || !st.Mode().IsRegular() || st.Size() > plugin.MaxPackage {
		os.Exit(1)
	}
	debug.SetMemoryLimit(128 << 20)
	// The GC limit is soft. Abort if live allocations keep growing despite GC.
	go func() {
		var stats runtime.MemStats
		for range time.Tick(20 * time.Millisecond) {
			runtime.ReadMemStats(&stats)
			if stats.Alloc > 256<<20 {
				os.Exit(1)
			}
		}
	}()
	if json.NewEncoder(os.Stdout).Encode(nativeImports(os.Stdin)) != nil {
		os.Exit(1)
	}
	os.Exit(0)
}

func scanNative(parent context.Context, path string) []string {
	unknown := []string{"unknown"}
	f, err := localfs.OpenFile(path, os.O_RDONLY, 0)
	if err != nil {
		return unknown
	}
	defer f.Close()
	exe, err := os.Executable()
	if err != nil {
		return unknown
	}
	ctx, cancel := context.WithTimeout(parent, 3*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, exe, scanArg)
	cmd.Stdin = f
	cmd.Env = []string{"GOMAXPROCS=1", "GORACE=atexit_sleep_ms=0"}
	return scanOutput(cmd)
}

func scanOutput(cmd *exec.Cmd) []string {
	var result []string
	b, err := cmd.Output()
	if err != nil || json.Unmarshal(b, &result) != nil {
		return []string{"unknown"}
	}
	return result
}

func nativeImports(f *os.File) []string {
	var names []string
	var err error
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
