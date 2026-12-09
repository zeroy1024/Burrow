package hostinfo

import (
	"testing"
	"time"
	"unicode"
	"unicode/utf8"
)

func FuzzHostinfoParsers(f *testing.F) {
	f.Add("__SSH_DESK_MONITOR_V2__\x00cpu\x00cpu  10 2 3 40 0 0 0\ncpu0 5 1 1 20\n\x00memory\x00MemTotal: 1024 kB\nMemAvailable: 512 kB\n\x00")
	f.Add("__BURROW_WINDOWS_FACTS_V2__hostname=d2luLWJveA==;caption=V2luZG93cyAxMQ==;version=MTAuMC4yMjYyMQ==;arch=QU1ENjQ=")
	f.Add("1 1 8:1 / / rw - ext4 /dev/sda1 rw\n")
	f.Add("PRETTY_NAME=\"Ubuntu 24.04\"\nID=ubuntu\nVERSION_ID=\"24.04\"\n")
	f.Add("\x00\x00\x1b[31m\u202ehost\x00")

	now := time.Unix(1700000000, 0).UTC()
	f.Fuzz(func(t *testing.T, input string) {
		_, _ = parseMonitorSample(input)
		_ = parseMonitorRoot(input)
		_ = osReleaseValue(input, "PRETTY_NAME")
		_ = sanitizeRemoteText(input, 256)
		if facts, err := parseWindowsFacts(input, now); err == nil {
			for _, field := range []string{facts.Hostname, facts.OSName, facts.OSVersion, facts.Kernel, facts.Arch} {
				if !utf8.ValidString(field) {
					t.Fatalf("parseWindowsFacts returned invalid UTF-8: %q", field)
				}
				for _, r := range field {
					if unicode.IsControl(r) {
						t.Fatalf("parseWindowsFacts leaked control rune %U in %q", r, field)
					}
				}
			}
		}
	})
}
