package sshclient

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"sync"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
)

type delayedForwardClose struct {
	ssh.Channel
	reading, readDone, closeRequested chan struct{}
}

func (c *delayedForwardClose) Read([]byte) (int, error) {
	close(c.reading)
	<-c.readDone
	return 0, io.EOF
}

func (c *delayedForwardClose) CloseWrite() error     { return nil }
func (c *delayedForwardClose) Stderr() io.ReadWriter { return new(bytes.Buffer) }
func (c *delayedForwardClose) Close() error {
	close(c.closeRequested)
	return nil
}

func TestForwardStreamStopsLocallyBeforeSSHCloseConfirmation(t *testing.T) {
	listener, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	peer, err := net.DialTCP("tcp4", nil, listener.Addr().(*net.TCPAddr))
	if err != nil {
		t.Fatal(err)
	}
	defer peer.Close()
	local, err := listener.AcceptTCP()
	if err != nil {
		t.Fatal(err)
	}
	defer local.Close()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	remote := &delayedForwardClose{
		reading: make(chan struct{}), readDone: make(chan struct{}), closeRequested: make(chan struct{}),
	}
	requests := make(chan *ssh.Request)
	stream := &forwardStream{start: make(chan struct{}), localDone: make(chan struct{})}
	workerDone := make(chan struct{})
	go func() {
		defer close(workerDone)
		stream.relay(ctx, local, remote, requests, new(ForwardTraffic))
	}()
	// Always let the fake peer finish, including after a failed assertion.
	finishRead := sync.OnceFunc(func() { close(remote.readDone) })
	confirmClose := sync.OnceFunc(func() { close(requests) })
	defer func() {
		local.Close()
		finishRead()
		confirmClose()
		cancel()
		<-workerDone
	}()
	await := func(done <-chan struct{}, operation string) {
		t.Helper()
		select {
		case <-done:
		case <-time.After(2 * time.Second):
			t.Fatalf("timed out waiting for %s", operation)
		}
	}
	close(stream.start)
	await(remote.reading, "SSH read to begin")
	cancel()
	await(stream.localDone, "local socket to close")
	await(remote.closeRequested, "SSH close request")
	if err := peer.SetReadDeadline(time.Now().Add(2 * time.Second)); err != nil {
		t.Fatal(err)
	}
	var b [1]byte
	if _, err := peer.Read(b[:]); !errors.Is(err, io.EOF) {
		t.Fatalf("client read after local stop = %v, want EOF", err)
	}
	finishRead()
	select {
	case <-workerDone:
		t.Fatal("SSH worker exited before the remote channel closed")
	case <-time.After(20 * time.Millisecond):
	}
	confirmClose()
	await(workerDone, "SSH worker to release the channel")
}

func TestForwardChannelLimitAndFailedSetupRelease(t *testing.T) {
	connection := &Connection{forwardConns: make(chan struct{}, 1)}
	connection.forwardConns <- struct{}{}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	if _, err := connection.openForwardStream(ctx, ctx, nil, "service.test:8080", nil); !errors.Is(err, errForwardChannelLimit) {
		t.Fatalf("open at capacity = %v, want forwarding channel limit", err)
	}
	<-connection.forwardConns
	cancel()
	if _, err := connection.openForwardStream(ctx, ctx, nil, "service.test:8080", nil); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled setup = %v, want context.Canceled", err)
	}
	if len(connection.forwardConns) != 0 {
		t.Fatal("failed setup retained a forwarding channel reservation")
	}
}
