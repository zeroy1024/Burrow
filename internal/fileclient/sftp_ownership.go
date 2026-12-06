package fileclient

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"io/fs"

	"github.com/pkg/sftp"
	"golang.org/x/crypto/cryptobyte"
	"golang.org/x/crypto/ssh"
)

// v1 FileStat discards the attribute-presence flags. Use a serialized,
// read-only SFTP subsystem for the two queries on which staging trust depends.
// Its lifetime is tied to the same SSH connection and cancellation as file I/O.
type sftpOwnership struct {
	stream     io.ReadWriteCloser
	login      string
	requestID  uint32
	uid        uint32
	identified bool
	broken     bool
}

// Only a STATUS reply may confirm absence; an I/O or prerequisite error cannot.
var errOwnershipNoSuchFile = errors.New("SFTP server reports no such file")

const sftpUserNames = "users-groups-by-id" + "@openssh.com"

func (p *sftpOwnership) packet(payload []byte) (byte, cryptobyte.String, error) {
	frame := binary.BigEndian.AppendUint32(nil, uint32(len(payload)))
	frame = append(frame, payload...)
	if n, err := p.stream.Write(frame); err != nil {
		return 0, nil, err
	} else if n != len(frame) {
		return 0, nil, io.ErrShortWrite
	}
	var header [4]byte
	if _, err := io.ReadFull(p.stream, header[:]); err != nil {
		return 0, nil, err
	}
	size := binary.BigEndian.Uint32(header[:])
	if size < 1 || size > 256<<10 {
		return 0, nil, errors.New("invalid SFTP ownership reply size")
	}
	data := make([]byte, size)
	if _, err := io.ReadFull(p.stream, data); err != nil {
		return 0, nil, err
	}
	return data[0], data[1:], nil
}

func readSFTPString(in *cryptobyte.String, out *cryptobyte.String) bool {
	var size uint32
	if !in.ReadUint32(&size) || uint64(size) > uint64(len(*in)) {
		return false
	}
	*out = (*in)[:size]
	*in = (*in)[size:]
	return true
}

func (p *sftpOwnership) initialize() error {
	kind, reply, err := p.packet([]byte{1, 0, 0, 0, 3}) // SSH_FXP_INIT, version 3
	if err != nil {
		return err
	}
	var version uint32
	if kind != 2 || !reply.ReadUint32(&version) || version != 3 {
		return errors.New("SFTP ownership checks require version 3")
	}
	for !reply.Empty() {
		var name, value cryptobyte.String
		if !readSFTPString(&reply, &name) || !readSFTPString(&reply, &value) {
			return errors.New("invalid SFTP extension list")
		}
		if string(name) == sftpUserNames && string(value) == "1" {
			return nil
		}
	}
	return errors.New("SFTP server cannot map numeric owners to authenticated account names")
}

func (p *sftpOwnership) query(kind, want byte, args []byte) (cryptobyte.String, error) {
	p.requestID++
	req := binary.BigEndian.AppendUint32([]byte{kind}, p.requestID)
	got, reply, err := p.packet(append(req, args...))
	if err != nil {
		p.broken = true
		return nil, err
	}
	var id uint32
	if !reply.ReadUint32(&id) || id != p.requestID {
		p.broken = true
		return nil, errors.New("SFTP ownership reply has the wrong request ID")
	}
	if got == 101 { // SSH_FXP_STATUS
		var status uint32
		if !reply.ReadUint32(&status) {
			p.broken = true
			return nil, errors.New("invalid SFTP status")
		}
		switch status {
		case 2:
			return nil, errOwnershipNoSuchFile
		case 3:
			return nil, fs.ErrPermission
		default:
			return nil, fmt.Errorf("SFTP ownership lookup returned status %d", status)
		}
	}
	if got != want {
		p.broken = true
		return nil, fmt.Errorf("unexpected SFTP ownership reply %d", got)
	}
	return reply, nil
}

type stageAttrs struct {
	sftp.FileStat
	sizeKnown bool
}

func (p *sftpOwnership) stat(name string) (stageAttrs, error) {
	reply, err := p.query(7, 105, ssh.Marshal(struct{ Path string }{name})) // LSTAT, ATTRS
	if err != nil {
		return stageAttrs{}, err
	}
	attrs, err := decodeStageAttrs(reply)
	if err != nil {
		p.broken = true
	}
	return attrs, err
}

func decodeStageAttrs(reply cryptobyte.String) (stageAttrs, error) {
	var flags uint32
	var stat stageAttrs
	if !reply.ReadUint32(&flags) || flags&6 != 6 {
		return stat, errors.New("SFTP server omitted ownership or permission attributes")
	}
	stat.sizeKnown = flags&1 != 0
	if stat.sizeKnown && !reply.ReadUint64(&stat.Size) {
		return stat, errors.New("incomplete SFTP staging size")
	}
	if !reply.ReadUint32(&stat.UID) || !reply.ReadUint32(&stat.GID) || !reply.ReadUint32(&stat.Mode) {
		return stat, errors.New("incomplete SFTP staging attributes")
	}
	// FileStat.FileMode maps unknown wire types to a Go regular file.
	switch stat.Mode & 0o170000 {
	case 0o040000, 0o100000: // POSIX directory or regular file
	default:
		return stat, errors.New("SFTP staging requires a known directory or regular file type")
	}
	return stat, nil
}

// A successful mapping binds a UID to this transport's authenticated login.
// REALPATH(".") can point at a root-owned chroot, independent of the login UID.
func (p *sftpOwnership) identify(candidate uint32) error {
	if p.identified {
		if candidate != p.uid {
			return errors.New("SFTP staging directory is owned by another account")
		}
		return nil
	}
	args := struct {
		Name       string
		UIDs, GIDs []byte
	}{sftpUserNames, binary.BigEndian.AppendUint32(nil, candidate), nil}
	reply, err := p.query(200, 201, ssh.Marshal(args))
	if err != nil {
		return err
	}
	var users, groups, name cryptobyte.String
	if !readSFTPString(&reply, &users) || !readSFTPString(&reply, &groups) || !reply.Empty() || !groups.Empty() || !readSFTPString(&users, &name) || !users.Empty() || len(name) == 0 || string(name) != p.login {
		return errors.New("SFTP server could not confirm the staging owner's authenticated account")
	}
	p.uid, p.identified = candidate, true
	return nil
}
