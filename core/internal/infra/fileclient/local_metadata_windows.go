package fileclient

import (
	"io/fs"
	"os"

	"github.com/zeroy1024/Burrow/core/internal/infra/localfs"
)

func setLocalMetadata(entry *Entry, _ fs.FileInfo) {
	// Windows access is governed by ACLs, not the mode bits synthesized by Stat.
	entry.ModeKnown, entry.Permissions = false, "ACL"
}

func secureLocalWrite(file *os.File) error { return localfs.Protect(file) }
