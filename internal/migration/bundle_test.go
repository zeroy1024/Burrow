package migration

import (
	"archive/tar"
	"bytes"
	"errors"
	"testing"
)

func TestExtractEntriesRejectsOversizedDatabase(t *testing.T) {
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	version := "0.1.12"
	if err := tw.WriteHeader(&tar.Header{Name: versionFile, Typeflag: tar.TypeReg, Size: int64(len(version))}); err != nil {
		t.Fatal(err)
	}
	if _, err := tw.Write([]byte(version)); err != nil {
		t.Fatal(err)
	}
	if err := tw.WriteHeader(&tar.Header{Name: databaseFile, Typeflag: tar.TypeReg, Size: maxDatabaseSize + 1}); err != nil {
		t.Fatal(err)
	}
	// No need to write 2 GiB of payload: extractEntries checks h.Size before copying.
	if err := extractEntries(t.Context(), tar.NewReader(&buf), t.TempDir(), version); !errors.Is(err, ErrInvalid) {
		t.Fatalf("extractEntries oversized db = %v, want ErrInvalid", err)
	}
}
