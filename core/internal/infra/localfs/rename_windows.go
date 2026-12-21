package localfs

import (
	"errors"
	"io/fs"
	"os"
	"unsafe"

	"golang.org/x/sys/windows"
)

type renameInformation struct {
	ReplaceIfExists uint32
	RootDirectory   windows.Handle
	FileNameLength  uint32
	FileName        [1]uint16
}

const fileRenameInformationEx = 65

func RenameAt(fromRoot *os.Root, from string, toRoot *os.Root, to string, noReplace bool) error {
	if !ValidName(from) || !ValidName(to) {
		return fs.ErrInvalid
	}
	source, err := fromRoot.Open(".")
	if err != nil {
		return err
	}
	defer source.Close()
	target, err := toRoot.Open(".")
	if err != nil {
		return err
	}
	defer target.Close()
	handle, _, err := openRelative(source, from, openOptions{
		access: windows.DELETE | windows.FILE_READ_ATTRIBUTES, disposition: windows.FILE_OPEN,
	})
	if err != nil {
		return &os.LinkError{Op: "rename", Old: from, New: to, Err: err}
	}
	defer windows.CloseHandle(handle)
	name, err := windows.UTF16FromString(to)
	if err != nil {
		return err
	}
	var layout renameInformation
	length := int(unsafe.Offsetof(layout.FileName)) + len(name)*2
	// uintptr storage keeps the Win32 structure aligned on both architectures.
	storage := make([]uintptr, (length+int(unsafe.Sizeof(uintptr(0)))-1)/int(unsafe.Sizeof(uintptr(0))))
	info := (*renameInformation)(unsafe.Pointer(&storage[0]))
	info.FileNameLength = uint32((len(name) - 1) * 2)
	copy(unsafe.Slice(&info.FileName[0], len(name)), name)
	raw, err := target.SyscallConn()
	if err != nil {
		return err
	}
	var renameErr error
	err = raw.Control(func(fd uintptr) {
		info.RootDirectory = windows.Handle(fd)
		var status windows.IO_STATUS_BLOCK
		// Use the NT API to interpret the destination relative to its open directory.
		buffer := (*byte)(unsafe.Pointer(info))
		bufferSize := uint32(len(storage) * int(unsafe.Sizeof(uintptr(0))))
		if noReplace {
			renameErr = windows.NtSetInformationFile(handle, &status, buffer, bufferSize, windows.FileRenameInformation)
			return
		}
		info.ReplaceIfExists = windows.FILE_RENAME_REPLACE_IF_EXISTS | windows.FILE_RENAME_POSIX_SEMANTICS | windows.FILE_RENAME_IGNORE_READONLY_ATTRIBUTE
		renameErr = windows.NtSetInformationFile(handle, &status, buffer, bufferSize, fileRenameInformationEx)
		switch renameErr {
		case windows.STATUS_INVALID_INFO_CLASS, windows.STATUS_INVALID_PARAMETER, windows.STATUS_NOT_SUPPORTED, windows.STATUS_INVALID_DEVICE_REQUEST:
			info.ReplaceIfExists = 1
			renameErr = windows.NtSetInformationFile(handle, &status, buffer, bufferSize, windows.FileRenameInformation)
		}
	})
	if status, ok := renameErr.(windows.NTStatus); ok {
		renameErr = status.Errno()
	}
	if err != nil || renameErr != nil {
		return &os.LinkError{Op: "rename", Old: from, New: to, Err: errors.Join(err, renameErr)}
	}
	return nil
}
