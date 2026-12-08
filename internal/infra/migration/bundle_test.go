package migration

import (
	"archive/tar"
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestScheduleReportsPendingMigrationWhenRollbackFails(t *testing.T) {
	for _, blocked := range []bool{false, true} {
		name := "rename rolled back"
		if blocked {
			name = "pending cannot be rolled back"
		}
		t.Run(name, func(t *testing.T) {
			directory := t.TempDir()
			stage := filepath.Join(directory, "stage")
			if err := os.Mkdir(stage, 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(stage, "fixture"), []byte("import"), 0600); err != nil {
				t.Fatal(err)
			}
			syncErr := errors.New("sync failed")
			published, err := schedule(directory, stage, func(string) error {
				if blocked {
					if err := os.Mkdir(stage, 0700); err != nil {
						t.Fatal(err)
					}
					if err := os.WriteFile(filepath.Join(stage, "collision"), []byte("occupied"), 0600); err != nil {
						t.Fatal(err)
					}
				}
				return syncErr
			})
			if published != blocked || !errors.Is(err, syncErr) {
				t.Fatalf("schedule returned published=%v, err=%v", published, err)
			}
			location := stage
			if published {
				location = filepath.Join(directory, pendingName)
			}
			if _, err := os.Stat(filepath.Join(location, "fixture")); err != nil {
				t.Fatalf("migration data is missing from %s: %v", location, err)
			}
		})
	}
}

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
