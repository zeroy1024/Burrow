//go:build !windows

package vault

import (
	"errors"
	"os"

	"github.com/zeroy1024/Burrow/core/internal/infra/localfs"
)

func syncDirectory(path string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	return errors.Join(f.Sync(), f.Close())
}

func openRegularKeyFile(path string) (*os.File, error) {
	return localfs.OpenFile(path, os.O_RDONLY, 0)
}
