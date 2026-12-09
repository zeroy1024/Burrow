package migration

import (
	"archive/tar"
	"bufio"
	"bytes"
	"context"
	"testing"
)

func FuzzMigrationParsers(f *testing.F) {
	f.Add([]byte("BURROW-MIGRATION-1 0.1.15\n"))
	f.Add([]byte("{\"channel\":\"stable\"}"))
	f.Add([]byte("BURROW-MIGRATION-1 ../evil\n"))
	f.Add([]byte(""))

	// Seed a minimal valid tar stream header.
	var tarBuf bytes.Buffer
	tw := tar.NewWriter(&tarBuf)
	_ = tw.WriteHeader(&tar.Header{Name: versionFile, Mode: 0600, Size: 6, Typeflag: tar.TypeReg})
	_, _ = tw.Write([]byte("0.1.15"))
	_ = tw.Close()
	f.Add(tarBuf.Bytes())

	f.Fuzz(func(t *testing.T, data []byte) {
		if len(data) > 1<<20 {
			return
		}
		_, _ = readVersion(bufio.NewReaderSize(bytes.NewReader(data), headerLimit))
		_ = ValidVersion(string(data))
		_ = validateUpdate(data)
		_ = extractEntries(context.Background(), tar.NewReader(bytes.NewReader(data)), t.TempDir(), "0.1.15")
	})
}
