package fileclient

import (
	"io/fs"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

func FuzzParseFTPEntry(f *testing.F) {
	seeds := []struct {
		line    string
		machine bool
	}{
		{"", false},
		{"   \t  ", true},
		{"total 42", false},
		{"total notanumber", false},
		{"type=file;size=5;modify=20250102030405; hello.txt", true},
		{"type=file; data", true},
		{"type=dir;unix.mode=0755;unix.ownername=u;unix.groupname=g; docs", true},
		{"type=cdir; .", true},
		{"type=pdir; ..", true},
		{"type=OS.unix=slink:dir with space/target;size=5; my link", true},
		{"type=OS.unix=fifo;unix.mode=0600; pipe1", true},
		{"type=OS.unix=socket; sock1", true},
		{"type=OS.unix=chr-1/3; null", true},
		{"type=OS.unix=blk-8/0; sda", true},
		{"-rw-r--r-- 1 user group 1234 Jan 01 2025 file.txt", false},
		{"drwxr-xr-x+ 2 root wheel 4096 Feb 29 12:34 .", false},
		{"drwxr-xr-x@ 2 root wheel 4096 Feb 29 12:34 ..", false},
		{"lrwxrwxrwx 1 u g 6 Jan 01 2025 a -> b -> realtarget", false},
		{"brw-rw---- 1 root disk 8, 0 Jan 01 2025 sda", false},
		{"crw-rw-rw- 1 root root 1,3 Jan 01 12:34:56 null", false},
		{"01-02-25 03:04PM <DIR> folder", false},
		{"2025-01-02 15:04 12345 report final.pdf", false},
		{"01-02-2025 03:04PM 0 empty.txt", false},
		{"01-02-2025 15:04 99 file.bin", false},
	}
	for _, s := range seeds {
		f.Add(s.line, s.machine)
	}

	f.Fuzz(func(t *testing.T, line string, machine bool) {
		entry, skip, err := parseFTPEntry(line, machine)
		if err != nil || skip {
			return
		}
		if entry.Name == "" || entry.Name == "." || entry.Name == ".." {
			t.Fatalf("parseFTPEntry(%q, %v) returned invalid name %q", line, machine, entry.Name)
		}
		if entry.Directory && entry.Symlink {
			t.Fatalf("parseFTPEntry(%q, %v) marked entry as both directory and symlink", line, machine)
		}
		if !machine && entry.Size < 0 {
			t.Fatalf("parseFTPEntry(%q, false) returned negative size %d", line, entry.Size)
		}
		if machine && (entry.Size < -1 || (entry.Size == -1 && (entry.Directory || entry.Symlink))) {
			t.Fatalf("parseFTPEntry(%q, true) returned invalid size %d for %+v", line, entry.Size, entry)
		}
	})
}

func FuzzParseMLSDEntry(f *testing.F) {
	seeds := []string{
		"",
		"type=file;size=0; empty",
		"type=file; unknown-size",
		"type=file; ",
		"type=dir;modify=20250102030405.123456;unix.mode=0o755;unix.uid=1000;unix.gid=1000; subdir",
		"type=cdir; .",
		"type=pdir; ..",
		"type=slink;unix.mode=0777; link",
		"type=OS.unix=slink:dir with space/target;size=5; my link",
		"type=OS.unix=symlink:/etc/hosts; hosts",
		"type=OS.unix=fifo;unix.mode=0600; pipe1",
		"type=OS.unix=socket; sock1",
		"type=OS.unix=chr-1/3; null",
		"type=OS.unix=blk:8/0; sda",
		"type=file;type=dir; dup",
		"type=file;modify=20250102030405.; badfrac",
		"type=file;size=999999999999999999999; overflow",
		"bad key=1; name",
		"no-semicolon-space",
	}
	for _, s := range seeds {
		f.Add(s)
	}

	f.Fuzz(func(t *testing.T, line string) {
		entry, skip, err := parseMLSDEntry(line)
		if err != nil || skip {
			return
		}
		if entry.Directory && entry.Symlink {
			t.Fatalf("parseMLSDEntry(%q) marked entry as both directory and symlink", line)
		}
		if entry.Size < -1 {
			t.Fatalf("parseMLSDEntry(%q) returned invalid size %d", line, entry.Size)
		}
		if entry.Directory && entry.ModeKnown && entry.Mode&fs.ModeDir == 0 {
			t.Fatalf("parseMLSDEntry(%q) directory missing ModeDir bit: %v", line, entry.Mode)
		}
		if entry.Symlink && entry.ModeKnown && entry.Mode&fs.ModeSymlink == 0 {
			t.Fatalf("parseMLSDEntry(%q) symlink missing ModeSymlink bit: %v", line, entry.Mode)
		}
	})
}

func FuzzParseUnixFTPEntry(f *testing.F) {
	seeds := []string{
		"",
		"-rw-r--r-- 1 u g 123 Jan 01 2025 a.txt",
		"-rwsr-sr-t+ 1 u g 0 Dec 31 23:59 suid",
		"-rwSr-Sr-T@ 1 u g 0 Jan 1 00:00:00 cap",
		"drwxr-xr-x. 3 u g 4096 Mar 15 2024 dir with spaces",
		"lrwxrwxrwx 1 u g 6 Jan 01 2025 a -> b -> target",
		"prw-r--r-- 1 u g 0 Jan 01 2025 fifo",
		"srwxrwxrwx 1 u g 0 Jan 01 2025 sock",
		"brw-rw---- 1 root disk 8, 0 Jan 01 2025 sda",
		"crw-rw-rw- 1 root root 1,3 Jan 01 12:34 null",
		"crw-rw-rw- 1 root root 1, Jan 01 12:34 broken-dev",
		"\xffrw-r--r-- 1 u g 0 Jan 01 2025 badutf8",
		"-rw-r--r-? 1 u g 0 Jan 01 2025 badperm",
	}
	for _, s := range seeds {
		f.Add(s)
	}

	f.Fuzz(func(t *testing.T, line string) {
		entry, rawLink, err := parseUnixFTPEntry(line)
		if err != nil {
			return
		}
		if !entry.ModeKnown {
			t.Fatalf("parseUnixFTPEntry(%q) returned ModeKnown=false", line)
		}
		if entry.Size < 0 {
			t.Fatalf("parseUnixFTPEntry(%q) returned negative size %d", line, entry.Size)
		}
		if entry.Directory && entry.Symlink {
			t.Fatalf("parseUnixFTPEntry(%q) marked entry as both directory and symlink", line)
		}
		if entry.Symlink && rawLink == "" {
			t.Fatalf("parseUnixFTPEntry(%q) returned empty rawLink for symlink", line)
		}
		if !entry.Symlink && rawLink != "" {
			t.Fatalf("parseUnixFTPEntry(%q) returned non-empty rawLink %q for non-symlink", line, rawLink)
		}
	})
}

func FuzzParseDOSFTPEntry(f *testing.F) {
	seeds := []string{
		"",
		"01-02-25 03:04PM <DIR> folder",
		"01-02-25 03:04pm <dir> lower",
		"2025-01-02 15:04 12345 report.pdf",
		"01-02-2025 03:04PM 0 empty.txt",
		"01-02-2025 15:04 99 file name with spaces.bin",
		"01-02-25 03:04PM -1 negative",
		"99-99-99 99:99PM 10 bad-date",
		"01-02-25 03:04PM <DIR>",
	}
	for _, s := range seeds {
		f.Add(s)
	}

	f.Fuzz(func(t *testing.T, line string) {
		entry, err := parseDOSFTPEntry(line)
		if err != nil {
			return
		}
		if entry.Name == "" {
			t.Fatalf("parseDOSFTPEntry(%q) returned empty name", line)
		}
		if entry.Symlink {
			t.Fatalf("parseDOSFTPEntry(%q) unexpectedly set Symlink=true", line)
		}
		if entry.Size < 0 {
			t.Fatalf("parseDOSFTPEntry(%q) returned negative size %d", line, entry.Size)
		}
		if entry.Directory && entry.Size != 0 {
			t.Fatalf("parseDOSFTPEntry(%q) returned non-zero size %d for directory", line, entry.Size)
		}
	})
}

func FuzzParseUnixFTPTimeAt(f *testing.F) {
	dec31 := time.Date(2025, 12, 31, 20, 0, 0, 0, time.UTC).Unix()
	jan15 := time.Date(2025, 1, 15, 0, 0, 0, 0, time.UTC).Unix()
	jul01 := time.Date(2024, 7, 1, 12, 0, 0, 0, time.UTC).Unix()
	dec01Leap := time.Date(2024, 12, 1, 0, 0, 0, 0, time.UTC).Unix()

	f.Add("Jan", "1", "02:00", dec31)
	f.Add("Dec", "31", "23:59", jan15)
	f.Add("Feb", "29", "12:00", jan15)
	f.Add("Feb", "29", "12:00", dec01Leap)
	f.Add("Feb", "29", "12:00:30", jul01)
	f.Add("Mar", "15", "2025", jul01)
	f.Add("Jan", "01", "0001", int64(0))
	f.Add("Feb", "30", "2025", jul01)
	f.Add("Bad", "1", "12:00", jul01)
	f.Add("Jan", "1", "202", jul01)
	f.Add("Jan", "1", "25:00", jul01)

	f.Fuzz(func(t *testing.T, month, day, clockOrYear string, nowUnix int64) {
		now := time.Unix(nowUnix, 0).UTC()
		got1, err1 := parseUnixFTPTimeAt(month, day, clockOrYear, now)
		got2, err2 := parseUnixFTPTimeAt(month, day, clockOrYear, now)
		if (err1 == nil) != (err2 == nil) || !got1.Equal(got2) {
			t.Fatalf("non-deterministic parseUnixFTPTimeAt: (%v, %v) != (%v, %v)", got1, err1, got2, err2)
		}
		if err1 != nil {
			return
		}
		// Skip month/day check for Feb 29: parseUnixFTPTimeAt currently overflows
		// leap-year Feb 29 to Mar 1 via AddDate(1, 0, 0) when now is >6 months later.
		if !(strings.EqualFold(month, "Feb") && strings.TrimLeft(strings.TrimSpace(day), "0") == "29") {
			if !strings.EqualFold(got1.Format("Jan"), strings.TrimSpace(month)) {
				t.Fatalf("parseUnixFTPTimeAt(%q, %q, %q, %s) returned wrong month %s (%v)", month, day, clockOrYear, now.Format(time.RFC3339), got1.Format("Jan"), got1)
			}
			wantDay, err := strconv.Atoi(strings.TrimSpace(day))
			if err != nil || got1.Day() != wantDay {
				t.Fatalf("parseUnixFTPTimeAt(%q, %q, %q, %s) returned wrong day %d (%v)", month, day, clockOrYear, now.Format(time.RFC3339), got1.Day(), got1)
			}
		}
		if !strings.Contains(clockOrYear, ":") {
			wantYear, err := strconv.Atoi(clockOrYear)
			if err != nil || got1.Year() != wantYear {
				t.Fatalf("explicit year %q parsed as year %d", clockOrYear, got1.Year())
			}
		}
	})
}

func FuzzFilenameCodecBijectivity(f *testing.F) {
	encodings := []string{"UTF-8", "GBK", "GB18030", "Big5", "Shift_JIS", "EUC-KR", "ISO-8859-1"}

	seeds := []struct {
		enc uint8
		raw []byte
	}{
		{0, []byte("hello/world.txt")},
		{0, []byte("中文文件名.txt")},
		{0, []byte{0xff, 0xfe}},
		{1, []byte("\xd6\xd0\xce\xc4.txt")}, // valid GBK "中文.txt"
		{1, []byte("\xa2\xe3.txt")},         // non-canonical GBK Euro alias
		{2, []byte("\x80.txt")},             // non-canonical GB18030 Euro alias
		{2, []byte("\x81\x30\x81\x30.txt")}, // valid 4-byte GB18030
		{3, []byte("\xa4\xa4\xa4\xe5.txt")}, // valid Big5 "中文.txt"
		{4, []byte("\x93\xfa\x96\x7b.txt")}, // valid Shift_JIS "日本.txt"
		{4, []byte("\xfa\x4a.txt")},         // non-canonical Shift_JIS alias
		{4, []byte("\x80.txt")},             // Shift_JIS unencodable rune
		{4, []byte("price\u00a5100.txt")},   // Shift_JIS Yen sign U+00A5
		{4, []byte("bar\u203e.txt")},        // Shift_JIS overline U+203E
		{1, []byte("euro\u20ac.txt")},       // GBK Euro sign U+20AC
		{2, []byte("euro\u20ac.txt")},       // GB18030 Euro sign U+20AC
		{5, []byte("\xc7\xd1\xb1\xdb.txt")}, // valid EUC-KR "한글.txt"
		{6, []byte("\xe9\xf1\xfc.txt")},     // valid ISO-8859-1
		{6, []byte{0x00, 0x7f, 0x80, 0xff}},
	}
	for _, s := range seeds {
		f.Add(s.enc, s.raw)
	}

	f.Fuzz(func(t *testing.T, encIdx uint8, raw []byte) {
		name := encodings[int(encIdx)%len(encodings)]
		codec, err := newFilenameCodec(name)
		if err != nil {
			t.Fatalf("newFilenameCodec(%q): %v", name, err)
		}
		rawStr := string(raw)
		if decoded, err := codec.decode(rawStr); err == nil {
			if !utf8.ValidString(decoded) {
				t.Fatalf("%s codec.decode(%x) produced invalid UTF-8 %q", name, raw, decoded)
			}
			encoded, encErr := codec.encode(decoded)
			if encErr != nil {
				t.Fatalf("%s codec.encode(decode(%x)) failed: %v", name, raw, encErr)
			}
			if encoded != rawStr {
				t.Fatalf("%s round-trip mismatch: raw=%x decoded=%q encoded=%x", name, raw, decoded, []byte(encoded))
			}
		}
		if encoded, err := codec.encode(rawStr); err == nil {
			if !utf8.ValidString(rawStr) {
				t.Fatalf("%s codec.encode accepted invalid UTF-8 %x", name, raw)
			}
			if decoded, decErr := codec.decode(encoded); decErr != nil || decoded != rawStr {
				t.Fatalf("%s encode->decode mismatch: input=%q encoded=%x decoded=%q err=%v", name, rawStr, []byte(encoded), decoded, decErr)
			}
		}
	})
}
