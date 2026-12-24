package termtheme

import (
	"bytes"
	"image/color"
	"io/fs"
	"strings"
	"testing"
)

func TestBundled(t *testing.T) {
	for _, n := range []string{DefaultLight, DefaultDark, "Dracula", "Nord"} {
		if _, ok := Lookup(n); !ok {
			t.Fatalf("missing bundled scheme %q (have %v)", n, Names())
		}
	}
	l, _ := Lookup(DefaultLight)
	if Hex(l.Background) != "#eff1f5" || l.CursorText != l.Background || Hex(l.Foreground) != "#4c4f69" || Hex(l.ANSI[4]) != "#1e66f5" {
		t.Fatalf("latte: %s %s %s", Hex(l.Background), Hex(l.Foreground), Hex(l.ANSI[4]))
	}
	d, _ := Lookup(DefaultDark)
	if Hex(d.Background) != "#1e1e2e" || Hex(d.ANSI[1]) != "#f38ba8" || !d.IsDark() || l.IsDark() {
		t.Fatalf("mocha: %s %s", Hex(d.Background), Hex(d.ANSI[1]))
	}
}

func TestParseFallbacksAndUnknown(t *testing.T) {
	src := "# a comment\nfont-size = 14\nbackground = 101010\nforeground = \"#eeeeee\"\npalette = 1=#f00\npalette = 200=#123456\nnot a pair\n"
	s, err := Parse(strings.NewReader(src))
	if err != nil {
		t.Fatal(err)
	}
	if Hex(s.Background) != "#101010" || Hex(s.ANSI[1]) != "#ff0000" {
		t.Fatal("parse", Hex(s.Background), Hex(s.ANSI[1]))
	}
	if s.Cursor != s.Foreground || s.CursorText != s.Background || s.SelectionBg != s.Foreground || s.SelectionFg != s.Background {
		t.Fatal("fallbacks")
	}
	if s.ANSI[2] != XtermANSI[2] || Hex(s.Color(200)) != "#123456" {
		t.Fatal("ansi fallback / extended")
	}
	if _, err := Parse(strings.NewReader("background = nope\n")); err == nil {
		t.Fatal("want error for bad color")
	}
}

func TestRoundTrip(t *testing.T) {
	a, _ := Lookup(DefaultDark)
	blue := color.NRGBA{0, 0, 255, 255}
	a.Link = &blue
	var buf bytes.Buffer
	if err := Format(&buf, a); err != nil {
		t.Fatal(err)
	}
	b, err := Parse(&buf)
	if err != nil {
		t.Fatal(err)
	}
	if b.Name != a.Name || b.ANSI != a.ANSI || b.Background != a.Background || b.SelectionBg != a.SelectionBg || *b.Link != blue {
		t.Fatal("round trip mismatch")
	}
}

func TestLongCommentAndNameRoundTrip(t *testing.T) {
	cases := []struct {
		name  string
		input string
		want  func(t *testing.T, s *Scheme)
	}{
		{
			name:  "65535-byte comment line",
			input: "#" + strings.Repeat("a", 65534) + "\nbackground = #112233\n",
			want: func(t *testing.T, s *Scheme) {
				if len(s.Comments) != 1 || len(s.Comments[0]) != 65534 {
					t.Fatalf("comments len = %d, item0 len = %d", len(s.Comments), len(s.Comments[0]))
				}
			},
		},
		{
			name:  "65535-byte name line",
			input: "#name:" + strings.Repeat("a", 65529) + "\nbackground = #112233\n",
			want: func(t *testing.T, s *Scheme) {
				if len(s.Name) != 65529 {
					t.Fatalf("name len = %d, want 65529", len(s.Name))
				}
			},
		},
		{
			name:  "maxCommentBodyBytes comment",
			input: "#" + strings.Repeat("c", maxCommentBodyBytes) + "\nbackground = #112233\n",
			want: func(t *testing.T, s *Scheme) {
				if len(s.Comments) != 1 || len(s.Comments[0]) != maxCommentBodyBytes {
					t.Fatalf("comments = %d (len0=%d)", len(s.Comments), len(s.Comments[0]))
				}
			},
		},
		{
			name:  "maxCommentBodyBytes name at EOF without newline",
			input: "background = #112233\n#name:" + strings.Repeat("n", maxCommentBodyBytes),
			want: func(t *testing.T, s *Scheme) {
				if len(s.Name) != maxCommentBodyBytes {
					t.Fatalf("name len = %d, want %d", len(s.Name), maxCommentBodyBytes)
				}
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s1, err := Parse(strings.NewReader(tc.input))
			if err != nil {
				t.Fatalf("Parse failed: %v", err)
			}
			tc.want(t, s1)
			var buf bytes.Buffer
			if err := Format(&buf, s1); err != nil {
				t.Fatalf("Format failed: %v", err)
			}
			s2, err := Parse(&buf)
			if err != nil {
				t.Fatalf("re-Parse after Format failed: %v", err)
			}
			if s2.Name != s1.Name || len(s2.Comments) != len(s1.Comments) || s2.Background != s1.Background {
				t.Fatalf("round-trip mismatch: got name=%d comments=%d, want name=%d comments=%d",
					len(s2.Name), len(s2.Comments), len(s1.Name), len(s1.Comments))
			}
			for i := range s1.Comments {
				if s2.Comments[i] != s1.Comments[i] {
					t.Fatalf("comment[%d] mismatch after round-trip", i)
				}
			}
		})
	}

	// Oversized comments/names and scanner lines are rejected instead of overflowing or OOMing.
	reject := []string{
		"#" + strings.Repeat("a", maxCommentBodyBytes+1) + "\nbackground = #112233\n",
		"#name:" + strings.Repeat("a", maxCommentBodyBytes+1) + "\nbackground = #112233\n",
		"#" + strings.Repeat("a", maxScanLineBytes+1) + "\nbackground = #112233\n",
	}
	for i, input := range reject {
		if _, err := Parse(strings.NewReader(input)); err == nil {
			t.Fatalf("reject case %d unexpectedly succeeded", i)
		}
	}
}

func TestColor256(t *testing.T) {
	s, _ := Lookup(DefaultLight)
	cases := map[int]string{3: Hex(s.ANSI[3]), 16: "#000000", 21: "#0000ff", 196: "#ff0000", 231: "#ffffff", 232: "#080808", 244: "#808080", 255: "#eeeeee"}
	for i, want := range cases {
		if got := Hex(s.Color(i)); got != want {
			t.Errorf("Color(%d)=%s want %s", i, got, want)
		}
	}
}

func TestModeAndSwitch(t *testing.T) {
	if ParseMode(Fixed("Nord").String()) != Fixed("Nord") || ParseMode("x") != FollowAppTheme() {
		t.Fatal("mode encoding")
	}
	if Resolve(FollowAppTheme(), true).Name != DefaultDark || Resolve(FollowAppTheme(), false).Name != DefaultLight {
		t.Fatal("follow")
	}
	if Resolve(Fixed("Nord"), false).Name != "Nord" || Resolve(Fixed("missing"), true).Name != DefaultDark {
		t.Fatal("fixed")
	}
	got := ""
	cancel := OnChange(func(s *Scheme) { got = s.Name })
	Apply(Fixed("Dracula"), false)
	if got != "Dracula" || Current().Name != "Dracula" {
		t.Fatal("listener / current")
	}
	cancel()
	Apply(FollowAppTheme(), false)
	if got != "Dracula" || Current().Name != DefaultLight {
		t.Fatal("cancel")
	}
	// Resolving a scheme preserves its upstream background.
	if Hex(Resolve(FollowAppTheme(), true).Background) != "#1e1e2e" {
		t.Fatal("dark follow should fill with Mocha #1e1e2e")
	}
	if Hex(Resolve(FollowAppTheme(), false).Background) != "#eff1f5" {
		t.Fatal("light follow should fill with Latte #eff1f5")
	}
	if Hex(Resolve(Fixed("Dracula"), false).Background) != "#282a36" {
		t.Fatal("fixed Dracula in a light app should fill with Dracula bg")
	}
	// 终端背景 option.
	card := color.NRGBA{0x20, 0x20, 0x22, 0xff}
	mocha := Resolve(FollowAppTheme(), true)
	if TerminalBackground(mocha, card, DefaultPrefs().Background) != mocha.Background {
		t.Fatal("default should be scheme background")
	}
	if TerminalBackground(mocha, card, BackgroundCard) != card {
		t.Fatal("card option should use card color")
	}
	if ParseBackgroundSource(BackgroundCard.String()) != BackgroundCard || ParseBackgroundSource("x") != BackgroundScheme {
		t.Fatal("background encoding")
	}
}

func TestBundledSchemesHaveLicenses(t *testing.T) {
	entries, err := fs.ReadDir(bundled, "schemes")
	if err != nil {
		t.Fatalf("read bundled schemes: %v", err)
	}
	if len(entries) == 0 {
		t.Fatal("no bundled scheme files found")
	}
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		data, err := bundled.ReadFile("schemes/" + entry.Name())
		if err != nil {
			t.Fatalf("read schemes/%s: %v", entry.Name(), err)
		}
		scheme, err := Parse(bytes.NewReader(data))
		if err != nil {
			t.Fatalf("parse schemes/%s: %v", entry.Name(), err)
		}
		if scheme.Name == "" {
			t.Errorf("schemes/%s is missing a scheme name", entry.Name())
		} else if _, ok := Lookup(scheme.Name); !ok {
			t.Errorf("schemes/%s (%q) is not registered in Lookup", entry.Name(), scheme.Name)
		}
		if !strings.Contains(Licenses, entry.Name()) {
			t.Errorf("LICENSES.md does not list bundled scheme %q", entry.Name())
		}
	}

	// M21: Reject empty/garbage theme files, empty derived names, and bundled overwrites.
	for _, garbage := range []string{"", "   \n# comment only\n", "hello world\nunknown = 123\n"} {
		if _, err := Parse(strings.NewReader(garbage)); err == nil {
			t.Errorf("Parse(%q) succeeded, want error", garbage)
		}
	}
	orig, ok := Lookup(DefaultDark)
	if !ok {
		t.Fatalf("Lookup(%q) missing", DefaultDark)
	}
	spoof := orig.Clone()
	spoof.Background.R ^= 0x55
	Register(spoof)
	after, _ := Lookup(DefaultDark)
	if after.Background != orig.Background {
		t.Fatal("Register overwrote bundled scheme")
	}
}

func TestPaletteKeyEqualAcrossClones(t *testing.T) {
	a, ok := Lookup(DefaultDark)
	if !ok {
		t.Fatalf("Lookup(%q) missing", DefaultDark)
	}
	b, ok := Lookup(DefaultDark)
	if !ok {
		t.Fatalf("Lookup(%q) missing", DefaultDark)
	}
	if a == b {
		t.Fatal("expected distinct cloned pointers from Lookup")
	}
	if a.PaletteKey() != b.PaletteKey() {
		t.Fatal("cloned schemes produced different PaletteKey values")
	}
	b.ANSI[1].R ^= 0x11
	if a.PaletteKey() == b.PaletteKey() {
		t.Fatal("mutated ANSI color produced identical PaletteKey")
	}
}
