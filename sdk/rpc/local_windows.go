package rpc

import (
	"context"
	"crypto/rand"
	"net"
	"strings"

	"github.com/Microsoft/go-winio"
	"github.com/zeroy1024/Burrow/sdk/contract"
	"golang.org/x/sys/windows"
)

const pipePrefix = `\\.\pipe\burrow-plugin-`

func ListenLocal() (net.Listener, func(), error) {
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return nil, nil, err
	}
	l, err := winio.ListenPipe(pipePrefix+rand.Text(), &winio.PipeConfig{
		SecurityDescriptor: "D:P(A;;GA;;;" + user.User.Sid.String() + ")",
		MessageMode:        true, InputBufferSize: 128 << 10, OutputBufferSize: 128 << 10,
	})
	if err != nil {
		return nil, nil, err
	}
	return l, func() { _ = l.Close() }, nil
}
func dialLocal(ctx context.Context, addr string) (net.Conn, error) {
	tail, ok := strings.CutPrefix(addr, pipePrefix)
	if !ok || tail == "" || strings.ContainsAny(tail, `/\:`) {
		return nil, contract.ErrProtocol
	}
	return winio.DialPipeContext(ctx, addr)
}
