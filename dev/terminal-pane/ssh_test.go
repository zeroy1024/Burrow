//go:build integration

package main

import (
	"os"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/zeroy1024/Burrow/internal/desktop/vt"
)

// Confirm composition and command submission separately at the remote PTY.
func TestSSHPaneComposition(t *testing.T) {
	dir := os.Getenv("BURROW_TEST_DIR")
	if dir == "" {
		t.Skip("requires the Docker SSH fixture")
	}
	layout := vt.Measure(700, 424, header, footer, side, labFont, 2)
	term, err := connectFixture(t.Context(), dir, layout.Columns, layout.Rows, func() {})
	if err != nil {
		t.Fatal(err)
	}
	defer term.Close()
	test := ui.NewTester(func(c *ui.Context) { pane(c, term) }, 700, 424)
	test.SetScale(2)
	test.Frame()
	wait := func(text string) {
		t.Helper()
		until := time.Now().Add(6 * time.Second)
		for time.Now().Before(until) {
			if strings.Contains(term.Text(), text) {
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatalf("remote PTY did not report %q", text)
	}
	test.Type("stty -echo; printf '\\nCOMPOSE_%s\\n' READY; IFS= read -r value; printf '\\nRESULT=<%s>\\n' \"$value\"; stty echo")
	test.Key(0, ui.KeyEnter)
	wait("COMPOSE_READY")
	test.Compose("zhong", 5)
	test.Compose("zhongwen", 8)
	test.Key(0, ui.KeyEnter)
	test.Type("中文")
	if strings.Contains(term.Text(), "RESULT=<>") {
		t.Fatal("selecting the candidate submitted the command")
	}
	test.Key(0, ui.KeyEnter)
	wait("RESULT=<中文>")
}
