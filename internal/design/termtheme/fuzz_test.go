package termtheme

import (
	"bytes"
	"io/fs"
	"maps"
	"sort"
	"strings"
	"testing"
)

func FuzzParseAndFormatRoundTrip(f *testing.F) {
	if files, err := fs.Glob(bundled, "schemes/*"); err == nil {
		sort.Strings(files)
		for _, p := range files {
			if data, err := bundled.ReadFile(p); err == nil {
				f.Add(data)
			}
		}
	}

	seeds := []string{
		"",
		"# comment only\n",
		"background = #112233\n",
		"\ufeff# name: BOM Theme\n# leading comment\nbackground = \"#101010\"\nforeground = eeeeee\npalette = 0=#000\npalette = 1=#f00\npalette = 200=#12345680\nbold-color = bright\nlink-color = #00ff00\n",
		"# name = Equals Name\r\nbackground = #11223344\r\nbold-color = #abcdef\r\n",
		"# name: First\n# name: Second\nbackground = #112233\n",
		"# name:\nbackground = #112233\n",
		"palette = 256=#112233\n",
		"palette = -1=#112233\n",
		"palette = broken\n",
		"background = nope\n",
		"unknown-key = 123\nno-equals-here\n",
	}
	for _, s := range seeds {
		f.Add([]byte(s))
	}

	f.Fuzz(func(t *testing.T, input []byte) {
		s1, err := Parse(bytes.NewReader(input))
		if err != nil {
			return
		}
		var buf bytes.Buffer
		if err := Format(&buf, s1); err != nil {
			t.Fatalf("Format failed for parsed scheme: %v", err)
		}
		s2, err := Parse(bytes.NewReader(buf.Bytes()))
		if err != nil {
			t.Fatalf("Format output failed to re-parse: %v\ninput=%q\nformatted=%q", err, input, buf.Bytes())
		}
		if s2.Name != s1.Name ||
			s2.Background != s1.Background ||
			s2.Foreground != s1.Foreground ||
			s2.Cursor != s1.Cursor ||
			s2.CursorText != s1.CursorText ||
			s2.SelectionBg != s1.SelectionBg ||
			s2.SelectionFg != s1.SelectionFg ||
			s2.ANSI != s1.ANSI ||
			!maps.Equal(s2.Extended, s1.Extended) {
			t.Fatalf("round-trip mismatch:\ngot:  %+v\nwant: %+v", s2, s1)
		}
		if (s1.Bold == nil) != (s2.Bold == nil) || (s1.Bold != nil && *s1.Bold != *s2.Bold) {
			t.Fatalf("round-trip Bold mismatch: got %v want %v", s2.Bold, s1.Bold)
		}
		if (s1.Link == nil) != (s2.Link == nil) || (s1.Link != nil && *s1.Link != *s2.Link) {
			t.Fatalf("round-trip Link mismatch: got %v want %v", s2.Link, s1.Link)
		}
		_ = s1.IsDark()
		for _, idx := range []int{-1, 0, 15, 16, 232, 255, 256} {
			_ = s1.Color(idx)
		}
	})
}

func FuzzParseColor(f *testing.F) {
	seeds := []string{
		"",
		"#",
		"#fff",
		"fff",
		"#000",
		"#112233",
		"112233",
		"#11223344",
		"11223344",
		"  #AaBbCc  ",
		"#12",
		"#1234",
		"#12345",
		"#1234567",
		"#123456789",
		"#gggggg",
		"-123456",
		"+123456",
		"12_34_56",
		"##112233",
		"\x00#fff",
	}
	for _, s := range seeds {
		f.Add(s)
	}

	f.Fuzz(func(t *testing.T, input string) {
		c, err := ParseColor(input)
		if err != nil {
			return
		}
		hex := Hex(c)
		if !strings.HasPrefix(hex, "#") || (len(hex) != 7 && len(hex) != 9) {
			t.Fatalf("Hex(%+v) = %q has unexpected shape", c, hex)
		}
		c2, err := ParseColor(hex)
		if err != nil || c2 != c {
			t.Fatalf("ParseColor(Hex(%+v)) = (%+v, %v), want exact round-trip", c, c2, err)
		}
	})
}
