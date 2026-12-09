package localfs

import (
	"errors"
	"fmt"
	"io"
	"os"
)

// ErrFileTooLarge reports that a regular file exceeded ReadRegularLimited's cap.
var ErrFileTooLarge = errors.New("file exceeds size limit")

// ReadRegularLimited opens path safely (rejecting symlinks and non-regular
// files) and reads at most maxBytes bytes.
func ReadRegularLimited(path string, maxBytes int64) ([]byte, error) {
	if maxBytes < 0 {
		return nil, errors.New("invalid size limit")
	}
	f, err := OpenFile(path, os.O_RDONLY, 0)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxBytes+1))
	if err != nil {
		clear(data)
		return nil, err
	}
	if int64(len(data)) > maxBytes {
		clear(data)
		return nil, fmt.Errorf("%w (%d bytes)", ErrFileTooLarge, maxBytes)
	}
	return data, nil
}
