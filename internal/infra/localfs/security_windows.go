package localfs

import (
	"errors"
	"io/fs"
	"os"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	modadvapi32       = windows.NewLazySystemDLL("advapi32.dll")
	procInitializeAcl = modadvapi32.NewProc("InitializeAcl")
	procAddAce        = modadvapi32.NewProc("AddAce")
)

type aclHeader struct {
	revision byte
	sbz1     byte
	size     uint16
	aceCount uint16
	sbz2     uint16
}

func stripInheritedACEs(acl *windows.ACL) (*windows.ACL, error) {
	if acl == nil {
		return nil, nil
	}
	hdr := (*aclHeader)(unsafe.Pointer(acl))
	revision := uint32(hdr.revision)
	if revision == 0 {
		revision = 2 // ACL_REVISION
	}
	bufSize := int(unsafe.Sizeof(aclHeader{}))
	aces := make([]*windows.ACCESS_ALLOWED_ACE, 0, acl.AceCount)
	for i := uint32(0); i < uint32(acl.AceCount); i++ {
		var ace *windows.ACCESS_ALLOWED_ACE
		if err := windows.GetAce(acl, i, &ace); err != nil {
			return nil, err
		}
		if ace.Header.AceFlags&windows.INHERITED_ACE != 0 {
			continue
		}
		bufSize += int(ace.Header.AceSize)
		aces = append(aces, ace)
	}
	words := make([]uint32, (bufSize+3)/4)
	dst := (*windows.ACL)(unsafe.Pointer(&words[0]))
	r1, _, err := procInitializeAcl.Call(uintptr(unsafe.Pointer(dst)), uintptr(len(words)*4), uintptr(revision))
	if r1 == 0 {
		return nil, err
	}
	for _, ace := range aces {
		r1, _, err = procAddAce.Call(
			uintptr(unsafe.Pointer(dst)),
			uintptr(revision),
			0xffffffff,
			uintptr(unsafe.Pointer(ace)),
			uintptr(ace.Header.AceSize),
		)
		if r1 == 0 {
			return nil, err
		}
	}
	return dst, nil
}

func privateDescriptor(isDir bool) (*windows.SECURITY_DESCRIPTOR, error) {
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return nil, err
	}
	// Protect the DACL from parent inheritance. Directory ACEs carry OICI so
	// children inherit the same owner/SYSTEM rules; regular files omit OICI
	// because NTFS strips inheritance flags from non-container objects.
	flags := ""
	if isDir {
		flags = "OICI"
	}
	sid := user.User.Sid.String()
	return windows.SecurityDescriptorFromString("D:P(A;" + flags + ";FA;;;SY)(A;" + flags + ";FA;;;" + sid + ")")
}

func aclText(acl *windows.ACL) (string, error) {
	descriptor, err := windows.NewSecurityDescriptor()
	if err != nil {
		return "", err
	}
	if err := descriptor.SetDACL(acl, true, false); err != nil {
		return "", err
	}
	text := descriptor.String()
	if text == "" {
		return "", errors.New("cannot describe Windows file ACL")
	}
	return text, nil
}

func applyACL(file *os.File, descriptor *windows.SECURITY_DESCRIPTOR, protected bool) error {
	acl, _, err := descriptor.DACL()
	if err != nil {
		return err
	}
	if !protected {
		acl, err = stripInheritedACEs(acl)
		if err != nil {
			return err
		}
	}
	expected, err := aclText(acl)
	if err != nil {
		return err
	}
	// Reopen the exact object through its handle, never through a path that
	// could have changed after the caller's identity check.
	handle, _, err := openRelative(file, "", openOptions{
		access: windows.READ_CONTROL | windows.WRITE_DAC, disposition: windows.FILE_OPEN,
	})
	if err != nil {
		return err
	}
	defer windows.CloseHandle(handle)
	flags := windows.SECURITY_INFORMATION(windows.DACL_SECURITY_INFORMATION | windows.UNPROTECTED_DACL_SECURITY_INFORMATION)
	if protected {
		flags = windows.DACL_SECURITY_INFORMATION | windows.PROTECTED_DACL_SECURITY_INFORMATION
	}
	if err := windows.SetSecurityInfo(handle, windows.SE_FILE_OBJECT, flags, nil, nil, acl, nil); err != nil {
		return err
	}
	actual, err := windows.GetSecurityInfo(handle, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return err
	}
	actualControl, _, err := actual.Control()
	if err != nil {
		return err
	}
	if (actualControl&windows.SE_DACL_PROTECTED != 0) != protected {
		return errors.New("Windows file ACL protection was not preserved")
	}
	actualACL, _, err := actual.DACL()
	if err != nil {
		return err
	}
	if !protected {
		actualACL, err = stripInheritedACEs(actualACL)
		if err != nil {
			return err
		}
	}
	text, err := aclText(actualACL)
	if err != nil {
		return err
	}
	if text != expected {
		return errors.New("Windows file ACL was not preserved")
	}
	return nil
}

func Protect(file *os.File) error {
	info, err := file.Stat()
	if err != nil {
		return err
	}
	descriptor, err := privateDescriptor(info.IsDir())
	if err != nil {
		return err
	}
	return applyACL(file, descriptor, true)
}

func fileSecurity(file *os.File, information windows.SECURITY_INFORMATION) (*windows.SECURITY_DESCRIPTOR, error) {
	raw, err := file.SyscallConn()
	if err != nil {
		return nil, err
	}
	var descriptor *windows.SECURITY_DESCRIPTOR
	var readErr error
	err = raw.Control(func(fd uintptr) {
		descriptor, readErr = windows.GetSecurityInfo(windows.Handle(fd), windows.SE_FILE_OBJECT, information)
	})
	return descriptor, errors.Join(err, readErr)
}

func CheckPrivate(name string, info fs.FileInfo) error {
	file, err := OpenFile(name, os.O_RDONLY, 0)
	if err != nil {
		return err
	}
	defer file.Close()
	opened, err := file.Stat()
	if err != nil {
		return err
	}
	if !os.SameFile(info, opened) {
		return fs.ErrInvalid
	}
	descriptor, err := fileSecurity(file, windows.DACL_SECURITY_INFORMATION|windows.OWNER_SECURITY_INFORMATION)
	if err != nil {
		return err
	}
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return err
	}
	owner, _, err := descriptor.Owner()
	if err != nil {
		return err
	}
	ownerID := owner.String()
	if ownerID != user.User.Sid.String() && ownerID != "S-1-5-18" && ownerID != "S-1-5-32-544" {
		return fs.ErrPermission
	}
	control, _, err := descriptor.Control()
	if err != nil {
		return err
	}
	if control&windows.SE_DACL_PROTECTED == 0 {
		return fs.ErrPermission
	}
	expected, err := privateDescriptor(false)
	if err != nil {
		return err
	}
	wantedACL, _, err := expected.DACL()
	if err != nil {
		return err
	}
	actualACL, _, err := descriptor.DACL()
	if err != nil {
		return err
	}
	wantedText, err := aclText(wantedACL)
	if err != nil {
		return err
	}
	actualText, err := aclText(actualACL)
	if err != nil {
		return err
	}
	if actualText != wantedText {
		return fs.ErrPermission
	}
	return nil
}

func CopyPermissions(source, destination *os.File) error {
	descriptor, err := fileSecurity(source, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return err
	}
	control, _, err := descriptor.Control()
	if err != nil {
		return err
	}
	return applyACL(destination, descriptor, control&windows.SE_DACL_PROTECTED != 0)
}
