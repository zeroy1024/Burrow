package plugins

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

func TestNativeScanSubprocess(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	f, err := os.Open(exe)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	want := nativeImports(f)
	if got := scanNative(t.Context(), exe); !slices.Equal(got, want) {
		t.Fatalf("child scan %v, want %v", got, want)
	}
	invalid := filepath.Join(t.TempDir(), "invalid")
	if err := os.WriteFile(invalid, []byte("bad format"), 0600); err != nil {
		t.Fatal(err)
	}
	if got := scanNative(t.Context(), invalid); !slices.Equal(got, []string{"unknown"}) {
		t.Fatal(got)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if got := scanNative(ctx, exe); !slices.Equal(got, []string{"unknown"}) {
		t.Fatal(got)
	}
}

func TestScanChildFailure(t *testing.T) {
	switch os.Getenv("BURROW_SCAN_TEST_CHILD") {
	case "exit":
		os.Exit(2)
	case "hang":
		time.Sleep(30 * time.Second)
		return
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for _, mode := range []string{"exit", "hang"} {
		t.Run(mode, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, exe, "-test.run=^TestScanChildFailure$")
			cmd.Env = []string{"BURROW_SCAN_TEST_CHILD=" + mode}
			if got := scanOutput(cmd); !slices.Equal(got, []string{"unknown"}) || cmd.ProcessState == nil {
				t.Fatal("child not reaped", got)
			}
			if (ctx.Err() == context.DeadlineExceeded) != (mode == "hang") {
				t.Fatal("unexpected timeout state", ctx.Err())
			}
		})
	}
}
