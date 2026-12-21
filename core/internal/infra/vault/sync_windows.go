package vault

import (
	"os"

	"github.com/zeroy1024/Burrow/core/internal/infra/localfs"
)

// File.Sync flushes the new key before the database can reference it.
// Opening a directory for FlushFileBuffers is not supported on Windows.
func syncDirectory(string) error { return nil }

func openRegularKeyFile(path string) (*os.File, error) {
	return localfs.OpenFile(path, os.O_RDONLY, 0)
}
