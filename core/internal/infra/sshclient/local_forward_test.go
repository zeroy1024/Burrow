package sshclient_test

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"net/netip"
	"strings"
	"testing"
	"time"

	"github.com/zeroy1024/Burrow/core/internal/infra/sshclient"
	"golang.org/x/crypto/ssh"
)

func TestForwardListener(t *testing.T) {
	const hostname, port = "service.test", 8080
	config := channelServer(t, func(_ context.Context, request ssh.NewChannel, _ int) {
		var target struct {
			Host       string
			Port       uint32
			Origin     string
			OriginPort uint32
		}
		if request.ChannelType() != "direct-tcpip" || ssh.Unmarshal(request.ExtraData(), &target) != nil || target.Host != hostname || target.Port != port {
			t.Error("forwarded channel did not carry the expected destination")
			request.Reject(ssh.ConnectionFailed, "unexpected destination")
			return
		}
		channel, requests, err := request.Accept()
		if err != nil {
			t.Error(err)
			return
		}
		defer channel.Close()
		go ssh.DiscardRequests(requests)
		// Waiting for EOF before answering exposes relays that drop the return stream on a half-close.
		payload, err := io.ReadAll(channel)
		if err != nil {
			t.Error(err)
			return
		}
		if _, err := channel.Write(append([]byte("from fixture: "), payload...)); err != nil {
			t.Error(err)
		}
	})
	connection, err := sshclient.Dial(t.Context(), config)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { connection.Close(); waitConnection(t, connection) })
	release, err := connection.Retain()
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	for _, kind := range []string{"fixed destination", "socks5 hostname"} {
		t.Run(kind, func(t *testing.T) {
			target := ""
			if kind == "fixed destination" {
				target, err = sshclient.ForwardTarget(hostname, port)
				if err != nil {
					t.Fatal(err)
				}
			}
			reservation, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
			if err != nil {
				t.Fatal(err)
			}
			local := reservation.Addr().(*net.TCPAddr)
			reservation.Close()
			forward, err := connection.ListenForward(t.Context(), local.AddrPort(), target, func(err error) { t.Error(err) })
			if err != nil {
				t.Fatal(err)
			}
			defer func() { forward.Close(); forward.Wait() }()
			client, err := net.DialTCP("tcp4", nil, local)
			if err != nil {
				t.Fatal(err)
			}
			defer client.Close()
			if err := client.SetDeadline(time.Now().Add(3 * time.Second)); err != nil {
				t.Fatal(err)
			}
			if target == "" {
				if _, err := client.Write([]byte{5, 1, 0}); err != nil {
					t.Fatal(err)
				}
				var method [2]byte
				if _, err := io.ReadFull(client, method[:]); err != nil || method != [2]byte{5, 0} {
					t.Fatalf("SOCKS5 method: %v, %v", method, err)
				}
				request := append([]byte{5, 1, 0, 3, byte(len(hostname))}, hostname...)
				request = append(request, port>>8, port&255)
				if _, err := client.Write(request); err != nil {
					t.Fatal(err)
				}
				var reply [10]byte
				if _, err := io.ReadFull(client, reply[:]); err != nil || reply[0] != 5 || reply[1] != 0 {
					t.Fatalf("SOCKS5 reply: %v, %v", reply, err)
				}
			}
			if _, err := client.Write([]byte("hello")); err != nil {
				t.Fatal(err)
			}
			if err := client.CloseWrite(); err != nil {
				t.Fatal(err)
			}
			response, err := io.ReadAll(client)
			if err != nil || !bytes.Equal(response, []byte("from fixture: hello")) {
				t.Fatalf("forwarded response: %q, %v", response, err)
			}
			forward.Close()
			if err := forward.Wait(); err != nil {
				t.Fatal(err)
			}
			if in, out := forward.Traffic().Bytes(); in != int64(len(response)) || out != int64(len("hello")) {
				t.Fatalf("payload bytes in/out = %d/%d, want %d/%d", in, out, len(response), len("hello"))
			}
			if unexpected, err := net.DialTCP("tcp4", nil, local); err == nil {
				unexpected.Close()
				t.Fatal("closed rule still accepts connections")
			}
		})
	}
}

func TestListenForwardRejectsNonLoopbackSOCKSAndStopsOnConnectionClose(t *testing.T) {
	cfg := channelServer(t, func(_ context.Context, request ssh.NewChannel, _ int) {
		request.Reject(ssh.Prohibited, "unused")
	})
	connection, err := sshclient.Dial(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { connection.Close(); waitConnection(t, connection) })
	release, err := connection.Retain()
	if err != nil {
		t.Fatal(err)
	}
	defer release()

	for _, addr := range []string{"0.0.0.0:1080", "[::]:1080", "192.0.2.1:1080"} {
		if _, err := connection.ListenForward(t.Context(), netip.MustParseAddrPort(addr), "", nil); err == nil {
			t.Fatalf("SOCKS5 ListenForward should reject non-loopback %s", addr)
		}
	}

	// Non-SOCKS local TCP forward allows configurable non-loopback listen addresses.
	probe, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4zero})
	if err != nil {
		t.Fatal(err)
	}
	port := uint16(probe.Addr().(*net.TCPAddr).Port)
	probe.Close()
	fwdAll, err := connection.ListenForward(t.Context(), netip.AddrPortFrom(netip.IPv4Unspecified(), port), "service.test:8080", nil)
	if err != nil {
		t.Fatalf("local TCP ListenForward on 0.0.0.0 failed: %v", err)
	}
	fwdAll.Close()
	if err := fwdAll.Wait(); err != nil {
		t.Fatalf("fwdAll.Wait: %v", err)
	}

	// M5-net: ForwardListener stops immediately when Connection.Close() is called
	// even if neither ForwardListener's ctx nor c.ctx is canceled.
	probe2, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	local := probe2.Addr().(*net.TCPAddr)
	probe2.Close()

	fwd, err := connection.ListenForward(context.Background(), local.AddrPort(), "", nil)
	if err != nil {
		t.Fatal(err)
	}
	connection.Close()
	done := make(chan error, 1)
	go func() { done <- fwd.Wait() }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("ForwardListener.Wait after Connection.Close: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("ForwardListener did not stop when Connection closed")
	}
	if unexpected, err := net.DialTCP("tcp4", nil, local); err == nil {
		unexpected.Close()
		t.Fatal("ForwardListener still accepts connections after Connection.Close")
	}
}

func TestForwardListenerRemoteHalfCloseKeepsSending(t *testing.T) {
	received := make(chan string, 1)
	cfg := channelServer(t, func(_ context.Context, request ssh.NewChannel, _ int) {
		if request.ChannelType() != "direct-tcpip" {
			request.Reject(ssh.UnknownChannelType, "unexpected channel")
			return
		}
		channel, requests, err := request.Accept()
		if err != nil {
			return
		}
		defer channel.Close()
		go ssh.DiscardRequests(requests)
		if _, err := io.WriteString(channel, "from remote"); err != nil || channel.CloseWrite() != nil {
			return
		}
		data, err := io.ReadAll(channel)
		if err == nil {
			received <- string(data)
		}
	})
	connection, err := sshclient.Dial(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { connection.Close(); waitConnection(t, connection) })
	reservation, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	local := reservation.Addr().(*net.TCPAddr)
	reservation.Close()
	forward, err := connection.ListenForward(t.Context(), local.AddrPort(), "service.test:8080", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { forward.Close(); forward.Wait() }()
	client, err := net.DialTCP("tcp4", nil, local)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	if err := client.SetDeadline(time.Now().Add(2 * time.Second)); err != nil {
		t.Fatal(err)
	}
	if payload, err := io.ReadAll(client); err != nil || string(payload) != "from remote" {
		t.Fatalf("remote response = %q, %v", payload, err)
	}
	if _, err := io.WriteString(client, "from local after EOF"); err != nil {
		t.Fatal(err)
	}
	if err := client.CloseWrite(); err != nil {
		t.Fatal(err)
	}
	select {
	case payload := <-received:
		if payload != "from local after EOF" {
			t.Fatalf("late local payload = %q", payload)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("remote half-close prevented the local client from sending")
	}
}

func TestForwardListenerStopWhileOpeningChannel(t *testing.T) {
	opening, accept, released := make(chan struct{}), make(chan struct{}), make(chan struct{})
	cfg := channelServer(t, func(ctx context.Context, request ssh.NewChannel, _ int) {
		if request.ChannelType() == "session" {
			echoChannel(ctx, request, 0)
			return
		}
		close(opening)
		select {
		case <-accept:
		case <-ctx.Done():
			return
		}
		channel, requests, err := request.Accept()
		if err != nil {
			return
		}
		defer channel.Close()
		ssh.DiscardRequests(requests)
		close(released)
	})
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	connection, err := sshclient.Dial(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { connection.Close(); waitConnection(t, connection) })
	shell, err := connection.OpenShell(t.Context(), sshclient.ShellOptions{Columns: 80, Rows: 24})
	if err != nil {
		t.Fatal(err)
	}
	defer shell.Close()
	reservation, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	local := reservation.Addr().(*net.TCPAddr)
	reservation.Close()
	forward, err := connection.ListenForward(t.Context(), local.AddrPort(), "service.test:8080", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer forward.Close()
	client, err := net.DialTCP("tcp4", nil, local)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	select {
	case <-opening:
	case <-time.After(2 * time.Second):
		t.Fatal("forward never requested its SSH channel")
	}
	forward.Close()
	stopped := make(chan error, 1)
	go func() { stopped <- forward.Wait() }()
	select {
	case err := <-stopped:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("stopping the listener waited for the remote open response")
	}
	close(accept)
	select {
	case <-released:
	case <-time.After(2 * time.Second):
		t.Fatal("late SSH channel was not closed")
	}
	if _, err := io.WriteString(shell, "sibling still present"); err != nil {
		t.Fatal(err)
	}
	var echo [len("sibling still present")]byte
	if _, err := io.ReadFull(shell, echo[:]); err != nil || string(echo[:]) != "sibling still present" {
		t.Fatalf("sibling shell echo = %q, %v", echo, err)
	}
}

func TestForwardTargetRejectsZoneAndInvalidDNSLength(t *testing.T) {
	for _, bad := range []struct {
		host string
		port int
	}{
		{"fe80::1%eth0", 80},
		{"[fe80::1%eth0]", 80},
		{"127.0.0.1%lo0", 80},
		{"a..b.test", 80},
		{strings.Repeat("a", 64) + ".test", 80},
	} {
		if _, err := sshclient.ForwardTarget(bad.host, bad.port); !errors.Is(err, sshclient.ErrInvalidForwardTarget) {
			t.Fatalf("ForwardTarget(%q, %d) got %v, want ErrInvalidForwardTarget", bad.host, bad.port, err)
		}
	}
	for _, good := range []struct {
		host string
		port int
		want string
	}{
		{"127.0.0.1", 8080, "127.0.0.1:8080"},
		{"[::1]", 8080, "[::1]:8080"},
		{"example.com", 443, "example.com:443"},
	} {
		got, err := sshclient.ForwardTarget(good.host, good.port)
		if err != nil || got != good.want {
			t.Fatalf("ForwardTarget(%q, %d) = (%q, %v), want (%q, nil)", good.host, good.port, got, err, good.want)
		}
	}
}

func TestForwardListenerCloseReleasesPortBeforeReturn(t *testing.T) {
	config := channelServer(t, func(context.Context, ssh.NewChannel, int) {})
	connection, err := sshclient.Dial(t.Context(), config)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { connection.Close(); waitConnection(t, connection) })
	release, err := connection.Retain()
	if err != nil {
		t.Fatal(err)
	}
	defer release()

	reservation, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	local := reservation.Addr().(*net.TCPAddr)
	reservation.Close()

	for i := range 200 {
		parent, cancel := context.WithCancel(t.Context())
		forward, err := connection.ListenForward(parent, local.AddrPort(), "", nil)
		if err != nil {
			cancel()
			t.Fatalf("iteration %d ListenForward: %v", i, err)
		}
		// Let serve register AfterFunc and enter AcceptTCP before stopping.
		client, err := net.DialTCP("tcp4", nil, local)
		if err != nil {
			cancel()
			forward.Close()
			t.Fatalf("iteration %d dial: %v", i, err)
		}
		client.Close()
		// Match session.Forward.Close, which cancels the parent context before calling Close.
		cancel()
		forward.Close()
		rebound, err := net.ListenTCP("tcp4", local)
		if err != nil {
			t.Fatalf("iteration %d rebind after Close: %v", i, err)
		}
		rebound.Close()
		_ = forward.Wait()
	}
}
