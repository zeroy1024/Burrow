package fileclient

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/textproto"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestMLSDDistinguishesUnknownSizeFromEmptyFile(t *testing.T) {
	for _, test := range []struct {
		name, listing string
		wantSize      int64
	}{
		{name: "missing file size", listing: "type=file; data", wantSize: -1},
		{name: "empty file", listing: "type=file;size=0; data", wantSize: 0},
		{name: "directory without size", listing: "type=dir; data", wantSize: 0},
	} {
		t.Run(test.name, func(t *testing.T) {
			entry, skip, err := parseMLSDEntry(test.listing)
			if err != nil || skip || entry.Size != test.wantSize {
				t.Fatalf("size = %d, skip = %v, error = %v", entry.Size, skip, err)
			}
		})
	}
}

type pipeFTP struct{}

func startPipeFTP(t *testing.T, handler func(cmd, arg string, acceptData func() net.Conn, writeCtrl func(string)) bool) Client {
	t.Helper()
	ctrlClient, ctrlServer := net.Pipe()
	pendingServerData := make(chan net.Conn, 4)
	pendingClientData := make(chan net.Conn, 4)

	go func() {
		defer ctrlServer.Close()
		w := bufio.NewWriter(ctrlServer)
		r := bufio.NewReader(ctrlServer)
		writeCtrl := func(line string) {
			_, _ = w.WriteString(line + "\r\n")
			_ = w.Flush()
		}
		acceptData := func() net.Conn {
			return <-pendingServerData
		}
		writeCtrl("220 fake FTP ready")
		for {
			line, err := r.ReadString('\n')
			if err != nil {
				return
			}
			line = strings.TrimRight(line, "\r\n")
			cmd, arg, _ := strings.Cut(line, " ")
			cmd = strings.ToUpper(cmd)
			if handler != nil && handler(cmd, arg, acceptData, writeCtrl) {
				continue
			}
			switch cmd {
			case "USER":
				writeCtrl("331 password required")
			case "PASS":
				writeCtrl("230 logged in")
			case "TYPE":
				writeCtrl("200 Type set to I")
			case "FEAT":
				writeCtrl("211-Features:")
				writeCtrl(" MLST type*;size*;modify*;")
				writeCtrl(" MLSD")
				writeCtrl(" UTF8")
				writeCtrl("211 End")
			case "OPTS":
				writeCtrl("200 OK")
			case "PWD":
				writeCtrl("257 \"/home/user\" is current directory")
			case "EPSV":
				c1, c2 := net.Pipe()
				pendingClientData <- c1
				pendingServerData <- c2
				writeCtrl("229 Entering Extended Passive Mode (|||12345|)")
			default:
				writeCtrl("502 not implemented")
			}
		}
	}()

	usedCtrl := false
	var mu sync.Mutex
	client, err := DialFTP(t.Context(), FTPConfig{
		Host: "127.0.0.1", Port: 21, User: "u", Password: "p",
		DialContext: func(_ context.Context, _, _ string) (net.Conn, error) {
			mu.Lock()
			defer mu.Unlock()
			if !usedCtrl {
				usedCtrl = true
				return ctrlClient, nil
			}
			return <-pendingClientData, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { client.Close() })
	return client
}

func TestFTPStatToleratesOpportunisticLISTProbeErrors(t *testing.T) {
	for _, code := range []int{501, 550, 450} {
		t.Run(fmt.Sprintf("code_%d", code), func(t *testing.T) {
			client := startPipeFTP(t, func(cmd, arg string, acceptData func() net.Conn, writeCtrl func(string)) bool {
				switch cmd {
				case "CWD":
					writeCtrl("250 OK")
					return true
				case "MLSD":
					writeCtrl("150 Opening data connection")
					d := acceptData()
					_, _ = io.WriteString(d, "type=file;size=5; hello.txt\r\n")
					d.Close()
					writeCtrl("226 Transfer complete")
					return true
				case "LIST":
					d := acceptData()
					d.Close()
					writeCtrl(fmt.Sprintf("%d LIST probe unavailable", code))
					return true
				}
				return false
			})
			entry, err := client.Stat(t.Context(), "/home/user/hello.txt")
			if err != nil {
				t.Fatalf("Stat failed when LIST probe returned %d: %v", code, err)
			}
			if entry.ModeKnown || entry.Size != 5 || entry.Name != "hello.txt" {
				t.Fatalf("unexpected Stat entry: %+v", entry)
			}
		})
	}
}

func TestFTPReadDirLISTFallbackAndEmptyNLST(t *testing.T) {
	for _, nlstCode := range []int{550, 450} {
		t.Run(fmt.Sprintf("empty_dir_nlst_%d", nlstCode), func(t *testing.T) {
			var listArgs []string
			client := startPipeFTP(t, func(cmd, arg string, acceptData func() net.Conn, writeCtrl func(string)) bool {
				switch cmd {
				case "CWD":
					writeCtrl("250 OK")
					return true
				case "MLSD":
					d := acceptData()
					d.Close()
					writeCtrl("502 MLSD unsupported")
					return true
				case "LIST":
					listArgs = append(listArgs, arg)
					d := acceptData()
					if arg == "-a" {
						d.Close()
						writeCtrl("501 invalid option")
						return true
					}
					writeCtrl("150 Opening data connection")
					d.Close()
					writeCtrl("226 Transfer complete")
					return true
				case "NLST":
					d := acceptData()
					d.Close()
					writeCtrl(fmt.Sprintf("%d No files found", nlstCode))
					return true
				}
				return false
			})
			entries, err := client.ReadDir(t.Context(), "/home/user/empty")
			if err != nil {
				t.Fatalf("ReadDir failed on empty dir with LIST fallback and NLST %d: %v", nlstCode, err)
			}
			if len(entries) != 0 {
				t.Fatalf("entries = %+v, want empty", entries)
			}
			if len(listArgs) != 2 || listArgs[0] != "-a" || listArgs[1] != "" {
				t.Fatalf("expected LIST -a then LIST fallback, got %v", listArgs)
			}
		})
	}

	t.Run("non_empty_list_with_nlst_550_still_fails", func(t *testing.T) {
		client := startPipeFTP(t, func(cmd, arg string, acceptData func() net.Conn, writeCtrl func(string)) bool {
			switch cmd {
			case "CWD":
				writeCtrl("250 OK")
				return true
			case "MLSD":
				d := acceptData()
				d.Close()
				writeCtrl("502 MLSD unsupported")
				return true
			case "LIST":
				writeCtrl("150 Opening data connection")
				d := acceptData()
				_, _ = io.WriteString(d, "-rw-r--r-- 1 u g 3 Jan 01 2025 a.txt\r\n")
				d.Close()
				writeCtrl("226 Transfer complete")
				return true
			case "NLST":
				d := acceptData()
				d.Close()
				writeCtrl("550 No files found")
				return true
			}
			return false
		})
		if _, err := client.ReadDir(t.Context(), "/home/user"); err == nil {
			t.Fatal("ReadDir accepted NLST 550 when LIST returned entries")
		}
	})
}

func TestFTPStreamWriteErrorAbortsCloseImmediately(t *testing.T) {
	var serverData net.Conn
	dataReady := make(chan struct{})
	client := startPipeFTP(t, func(cmd, arg string, acceptData func() net.Conn, writeCtrl func(string)) bool {
		switch cmd {
		case "STOR":
			writeCtrl("150 Opening data connection")
			serverData = acceptData()
			close(dataReady)
			return true
		}
		return false
	})
	w, err := client.OpenWrite(t.Context(), "/home/user/out.bin", 0, true)
	if err != nil {
		t.Fatal(err)
	}
	<-dataReady
	// Close the server side of the data socket without sending 226.
	serverData.Close()
	if _, err := w.Write([]byte("payload")); err == nil {
		t.Fatal("expected write error on closed data connection")
	}
	start := time.Now()
	closeErr := w.Close()
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("ftpStream.Close waited %v instead of aborting immediately", elapsed)
	}
	if closeErr == nil {
		t.Fatal("expected Close to return write error")
	}
}

func TestFTPRenameNoReplaceSingleRunRelativeCaseOnlyAndPWDRejectsControlChars(t *testing.T) {
	var ops []string
	files := map[string]string{"foo.txt": "type=file;size=4; foo.txt\r\n"}
	client := startPipeFTP(t, func(cmd, arg string, acceptData func() net.Conn, writeCtrl func(string)) bool {
		ops = append(ops, cmd+" "+arg)
		switch cmd {
		case "CWD":
			if strings.Contains(arg, "badpwd") {
				writeCtrl("250 OK")
				return true
			}
			writeCtrl("250 OK")
			return true
		case "PWD":
			if len(ops) >= 2 && strings.Contains(ops[len(ops)-2], "badpwd") {
				writeCtrl("257 \"/bad\rpath\" is current")
				return true
			}
			writeCtrl("257 \"/home/user\" is current directory")
			return true
		case "MLST":
			base := strings.TrimPrefix(arg, "/home/user/")
			if line, ok := files[base]; ok {
				writeCtrl("250-Listing")
				writeCtrl(" " + strings.TrimRight(line, "\r\n"))
				writeCtrl("250 End")
			} else {
				writeCtrl("550 Not found")
			}
			return true
		case "MLSD":
			writeCtrl("150 Opening data connection")
			d := acceptData()
			for _, line := range files {
				_, _ = io.WriteString(d, line)
			}
			d.Close()
			writeCtrl("226 Transfer complete")
			return true
		case "LIST":
			d := acceptData()
			d.Close()
			writeCtrl("501 not needed")
			return true
		case "RNFR":
			base := strings.TrimPrefix(arg, "/home/user/")
			if _, ok := files[base]; ok {
				writeCtrl("350 Ready")
			} else {
				writeCtrl("550 Not found")
			}
			return true
		case "RNTO":
			newBase := strings.TrimPrefix(arg, "/home/user/")
			var oldBase string
			for k := range files {
				oldBase = k
				break
			}
			files[newBase] = fmt.Sprintf("type=file;size=4; %s\r\n", newBase)
			delete(files, oldBase)
			writeCtrl("250 Renamed")
			return true
		}
		return false
	})

	if err := client.Rename(t.Context(), "foo.txt", "FOO.txt", RenameOptions{NoReplace: true}); err != nil {
		t.Fatalf("case-only relative Rename failed: %v", err)
	}
	if _, ok := files["FOO.txt"]; !ok {
		t.Fatalf("files after case-only rename = %v", files)
	}

	// Verify ResolveDirectory rejects CR in PWD response.
	resolver := client.(DirectoryResolver)
	if _, err := resolver.ResolveDirectory(t.Context(), "/badpwd"); err == nil || errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("ResolveDirectory accepted CR in PWD response: %v", err)
	}
	_ = pipeFTP{}
}

func TestFilenameCodecBijectivityAndFTPErrorNormalization(t *testing.T) {
	// Non-canonical multi-byte aliases and non-round-tripping bytes must be rejected.
	for _, tc := range []struct {
		enc, raw string
	}{
		{"GBK", "\xA2\xE3.txt"},       // non-canonical Euro sign (encodes back as 0x80)
		{"GB18030", "\x80.txt"},       // non-canonical Euro sign (encodes back as 0xA2 0xE3)
		{"Shift_JIS", "\xFA\x4A.txt"}, // non-canonical Roman numeral I (encodes back as 0x87 0x54)
		{"Shift_JIS", "\x80.txt"},     // decodes to U+0080 without FFFD, fails to re-encode
	} {
		codec, err := newFilenameCodec(tc.enc)
		if err != nil {
			t.Fatalf("newFilenameCodec(%s): %v", tc.enc, err)
		}
		if decoded, err := codec.decode(tc.raw); err == nil {
			t.Errorf("%s codec.decode(%x) = %q, want bijectivity error", tc.enc, tc.raw, decoded)
		}
	}
	gb18030, err := newFilenameCodec("GB18030")
	if err != nil {
		t.Fatalf("newFilenameCodec(GB18030): %v", err)
	}
	// GB18030 PUA U+E6B6 encodes to 8339c635 which decodes as U+F6CA.
	if encoded, err := gb18030.encode("\ue6b6.txt"); err == nil {
		t.Errorf("GB18030 codec.encode(U+E6B6) = %x, want bijectivity error", encoded)
	}

	// Standard Linux FTP server 550 messages must normalize to fs.ErrNotExist.
	for _, msg := range []string{
		"Could not get file size.",
		"Failed to change directory.",
		"'/dir/README.md' cannot be listed",
		"Can't check for file existence",
	} {
		err := normalizeFTPError(&textproto.Error{Code: 550, Msg: msg})
		if !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("normalizeFTPError(550 %q) did not wrap fs.ErrNotExist: %v", msg, err)
		}
	}

	// statAbsolute must ignore LIST -a output whose filename does not match the target.
	client := startPipeFTP(t, func(cmd, arg string, acceptData func() net.Conn, writeCtrl func(string)) bool {
		switch cmd {
		case "CWD":
			writeCtrl("250 OK")
			return true
		case "MLSD":
			writeCtrl("150 Opening data connection")
			d := acceptData()
			_, _ = io.WriteString(d, "type=file;size=5; foo bar\r\n")
			_, _ = io.WriteString(d, "type=file;size=5; bar\r\n")
			d.Close()
			writeCtrl("226 Transfer complete")
			return true
		case "LIST":
			writeCtrl("150 Opening data connection")
			d := acceptData()
			// Server splits "foo bar" on space and lists sibling "bar" with 0644.
			_, _ = io.WriteString(d, "-rw-r--r-- 1 u g 5 Jan 01 2025 bar\r\n")
			d.Close()
			writeCtrl("226 Transfer complete")
			return true
		}
		return false
	})
	entry, err := client.Stat(t.Context(), "/home/user/foo bar")
	if err != nil {
		t.Fatalf("Stat failed: %v", err)
	}
	if entry.ModeKnown {
		t.Fatalf("statAbsolute copied ModeKnown from mismatched sibling LIST entry: %+v", entry)
	}
}

func TestFTPM15TimeMLSDAndSymlinkReconciliation(t *testing.T) {
	// Year wrap across Dec 31 UTC (+1 year for eastern-timezone Jan 1 entry).
	dec31 := time.Date(2025, 12, 31, 20, 0, 0, 0, time.UTC)
	got, err := parseUnixFTPTimeAt("Jan", "1", "02:00", dec31)
	if err != nil || got.Year() != 2026 {
		t.Fatalf("parseUnixFTPTimeAt(Jan 1 on Dec 31) = %v, %v; want year 2026", got, err)
	}
	// Feb 29 on a non-leap current year falls back to previous leap year.
	marNonLeap := time.Date(2025, 1, 15, 0, 0, 0, 0, time.UTC)
	feb29, err := parseUnixFTPTimeAt("Feb", "29", "12:00", marNonLeap)
	if err != nil || feb29.Year() != 2024 || feb29.Day() != 29 {
		t.Fatalf("parseUnixFTPTimeAt(Feb 29 in 2025) = %v, %v; want 2024-02-29", feb29, err)
	}
	// Feb 29 late in a leap year (>6 months later) must not shift into a non-leap year (Mar 1).
	decLeap := time.Date(2024, 12, 1, 0, 0, 0, 0, time.UTC)
	feb29Late, err := parseUnixFTPTimeAt("Feb", "29", "12:00", decLeap)
	if err != nil || feb29Late.Year() != 2024 || feb29Late.Month() != time.February || feb29Late.Day() != 29 {
		t.Fatalf("parseUnixFTPTimeAt(Feb 29 on 2024-12-01) = %v, %v; want 2024-02-29", feb29Late, err)
	}

	// MLSD symlink target containing spaces & Unix special entry types.
	for _, tc := range []struct {
		line     string
		wantName string
		wantLink bool
		wantMode fs.FileMode
	}{
		{"type=OS.unix=slink:dir with space/target;size=5; my link", "my link", true, 0},
		{"type=OS.unix=fifo;unix.mode=0600; pipe1", "pipe1", false, fs.ModeNamedPipe},
		{"type=OS.unix=socket; sock1", "sock1", false, fs.ModeSocket},
		{"type=OS.unix=chr-1/3; null", "null", false, fs.ModeDevice | fs.ModeCharDevice},
		{"type=OS.unix=blk-8/0; sda", "sda", false, fs.ModeDevice},
	} {
		e, skip, err := parseMLSDEntry(tc.line)
		if err != nil || skip || e.Name != tc.wantName || e.Symlink != tc.wantLink {
			t.Fatalf("parseMLSDEntry(%q) = %+v, skip=%v, err=%v", tc.line, e, skip, err)
		}
		if tc.wantMode != 0 && e.Mode&tc.wantMode != tc.wantMode {
			t.Fatalf("parseMLSDEntry(%q) mode = %v, want bit %v", tc.line, e.Mode, tc.wantMode)
		}
	}

	// Unix LIST symlink whose own name contains " -> " reconciles cleanly with NLST.
	entry, rawLink, err := parseUnixFTPEntry("lrwxrwxrwx 1 u g 6 Jan 01 2025 a -> b -> realtarget")
	if err != nil {
		t.Fatal(err)
	}
	reconciled, err := reconcileFTPNames([]Entry{entry}, []string{rawLink}, []string{"a -> b"})
	if err != nil || len(reconciled) != 1 || reconciled[0].Name != "a -> b" {
		t.Fatalf("reconcileFTPNames symlink arrow = %+v, %v", reconciled, err)
	}
}

func TestFTPListingByteLimitRejectsCRLFOverflow(t *testing.T) {
	line := "type=file;size=5; item.txt\r\n"
	prev := maxFTPListingBytes
	// Fit exactly 3 CRLF lines; a 4th line exceeds the raw byte limit even though
	// stripping \r\n leaves fewer text bytes than maxFTPListingBytes.
	maxFTPListingBytes = int64(len(line) * 3)
	t.Cleanup(func() { maxFTPListingBytes = prev })

	runList := func(lines int) ([]Entry, error) {
		payload := strings.Repeat(line, lines)
		client := startPipeFTP(t, func(cmd, arg string, acceptData func() net.Conn, writeCtrl func(string)) bool {
			switch cmd {
			case "CWD":
				writeCtrl("250 OK")
				return true
			case "MLSD":
				writeCtrl("150 Opening data connection")
				d := acceptData()
				_, _ = io.WriteString(d, payload)
				_ = d.Close()
				writeCtrl("226 Transfer complete")
				return true
			}
			return false
		})
		return client.ReadDir(t.Context(), "/home/user")
	}

	entries, err := runList(3)
	if err != nil {
		t.Fatalf("listing at exact byte limit failed: %v", err)
	}
	if len(entries) != 3 {
		t.Fatalf("got %d entries at exact byte limit, want 3", len(entries))
	}

	if _, err := runList(4); err == nil || !strings.Contains(err.Error(), "size limit") {
		t.Fatalf("CRLF listing exceeding raw byte limit got err=%v, want size limit error", err)
	}
}

func TestFTPNLSTByteLimitRejectsCRLFOverflow(t *testing.T) {
	prev := maxFTPListingBytes
	// Three 7-byte CRLF entries = 21 bytes; a 4th entry "d.txt\r\n" would be
	// truncated by LimitReader to "d" if bytes were counted without '\r'.
	maxFTPListingBytes = 21
	t.Cleanup(func() { maxFTPListingBytes = prev })

	runNLST := func(payload string) ([]string, error) {
		client := startPipeFTP(t, func(cmd, arg string, acceptData func() net.Conn, writeCtrl func(string)) bool {
			if cmd == "NLST" {
				writeCtrl("150 Opening data connection")
				d := acceptData()
				_, _ = io.WriteString(d, payload)
				_ = d.Close()
				writeCtrl("226 Transfer complete")
				return true
			}
			return false
		}).(*ftpClient)
		return client.listNames(t.Context(), "/home/user")
	}

	names, err := runNLST("a.txt\r\nb.txt\r\nc.txt\r\n")
	if err != nil {
		t.Fatalf("NLST at exact raw byte limit failed: %v", err)
	}
	if len(names) != 3 || names[2] != "c.txt" {
		t.Fatalf("NLST names = %v, want [a.txt b.txt c.txt]", names)
	}

	if got, err := runNLST("a.txt\r\nb.txt\r\nc.txt\r\nd.txt\r\n"); err == nil || !strings.Contains(err.Error(), "size limit") {
		t.Fatalf("NLST exceeding raw byte limit got names=%v err=%v, want size limit error", got, err)
	}
}

func TestFTPControlReplyOverflowClosesConnection(t *testing.T) {
	client := startPipeFTP(t, func(cmd, arg string, acceptData func() net.Conn, writeCtrl func(string)) bool {
		if cmd == "CWD" {
			// Exceed maxFTPControlReplyBytes (64 KiB) with a multi-line reply.
			writeCtrl("250-start")
			chunk := " " + strings.Repeat("x", 1024)
			for range 80 {
				writeCtrl(chunk)
			}
			writeCtrl("250 end")
			return true
		}
		return false
	})

	if _, err := client.ReadDir(t.Context(), "/home/user"); !errors.Is(err, errFTPControlReplyTooLarge) {
		t.Fatalf("oversized control reply got err=%v, want errFTPControlReplyTooLarge", err)
	}
	// The desynchronized control connection must be permanently closed so later
	// calls cannot reuse leftover bytes from the oversized reply.
	if _, err := client.InitialPath(t.Context()); !errors.Is(err, fs.ErrClosed) {
		t.Fatalf("subsequent call after control reply overflow got err=%v, want fs.ErrClosed", err)
	}
}
