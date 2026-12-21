package sshclient_test

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/zeroy1024/Burrow/core/internal/infra/sshclient"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/agent"
)

func channelServer(t *testing.T, handle func(context.Context, ssh.NewChannel, int)) sshclient.Config {
	t.Helper()
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(key)
	if err != nil {
		t.Fatal(err)
	}
	config := &ssh.ServerConfig{NoClientAuth: true}
	config.AddHostKey(signer)
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		raw, err := listener.Accept()
		if err != nil {
			return
		}
		defer raw.Close()
		server, channels, requests, err := ssh.NewServerConn(raw, config)
		if err != nil {
			return
		}
		defer server.Close()
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		var workers sync.WaitGroup
		workers.Go(func() { server.Wait(); cancel() })
		workers.Go(func() { ssh.DiscardRequests(requests) })
		count := 0
		for channel := range channels {
			count++
			index := count
			workers.Go(func() { handle(ctx, channel, index) })
		}
		workers.Wait()
	}()
	t.Cleanup(func() {
		listener.Close()
		select {
		case <-done:
		case <-time.After(3 * time.Second):
			t.Error("controlled SSH server did not stop")
		}
	})
	host, portText, err := net.SplitHostPort(listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	port, err := strconv.Atoi(portText)
	if err != nil {
		t.Fatal(err)
	}
	return sshclient.Config{Host: host, Port: port, User: "fixture", Auth: "password", HostKey: ssh.FixedHostKey(signer.PublicKey())}
}

func echoChannel(_ context.Context, incoming ssh.NewChannel, _ int) {
	channel, requests, err := incoming.Accept()
	if err != nil {
		return
	}
	defer channel.Close()
	var workers sync.WaitGroup
	workers.Go(func() { io.Copy(channel, channel) })
	for request := range requests {
		request.Reply(request.Type == "pty-req" || request.Type == "shell", nil)
	}
	workers.Wait()
}

func waitConnection(t *testing.T, connection *sshclient.Connection) {
	t.Helper()
	done := make(chan struct{})
	go func() { connection.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("connection did not join its channel workers")
	}
}

func TestConnectionCanceledChannelOpenDoesNotRetainOrMultiply(t *testing.T) {
	entered := make(chan struct{})
	var channelCount atomic.Int32
	cfg := channelServer(t, func(ctx context.Context, incoming ssh.NewChannel, index int) {
		channelCount.Add(1)
		if index == 1 {
			echoChannel(ctx, incoming, index)
			return
		}
		close(entered)
		// Deliberately never accept/reject this request. SSH has no per-request cancel.
		<-ctx.Done()
	})
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	connection, err := sshclient.Dial(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { connection.Close(); waitConnection(t, connection) })
	shell, err := connection.OpenShell(ctx, sshclient.ShellOptions{Columns: 80, Rows: 24})
	if err != nil {
		t.Fatal(err)
	}
	childCtx, cancelChild := context.WithCancel(ctx)
	opened := make(chan error, 1)
	go func() {
		_, err := connection.OpenShell(childCtx, sshclient.ShellOptions{Columns: 80, Rows: 24})
		opened <- err
	}()
	select {
	case <-entered:
	case <-ctx.Done():
		t.Fatal("second channel was not requested")
	}
	cancelChild()
	select {
	case err := <-opened:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("canceled request: %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("cancel did not release the caller")
	}
	if _, err := connection.OpenShell(ctx, sshclient.ShellOptions{Columns: 80, Rows: 24}); !errors.Is(err, sshclient.ErrChannelPending) {
		t.Fatalf("pending request did not block another worker: %v", err)
	}
	if channelCount.Load() != 2 {
		t.Fatalf("server saw %d channel requests, want 2", channelCount.Load())
	}
	waitCtx, cancelWait := context.WithTimeout(ctx, 20*time.Millisecond)
	defer cancelWait()
	if err := connection.WaitChannelReady(waitCtx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("canceled internal open became ready before server replied: %v", err)
	}
	if _, err := io.WriteString(shell, "still-alive"); err != nil {
		t.Fatal(err)
	}
	response := make([]byte, len("still-alive"))
	if _, err := io.ReadFull(shell, response); err != nil || string(response) != "still-alive" {
		t.Fatalf("cancel affected healthy sibling: %q, %v", response, err)
	}
	shell.Close()
	// The canceled internal request must not keep the transport alive.
	waitConnection(t, connection)
	if _, err := connection.Retain(); !errors.Is(err, sshclient.ErrClosed) {
		t.Fatalf("closed transport accepted another intent: %v", err)
	}
	if err := connection.WaitChannelReady(ctx); !errors.Is(err, sshclient.ErrClosed) {
		t.Fatalf("closed transport reported a ready channel slot: %v", err)
	}
}

func TestConnectionChannelReadySignalsCreationCompletion(t *testing.T) {
	entered, allow := make(chan struct{}), make(chan struct{})
	cfg := channelServer(t, func(ctx context.Context, incoming ssh.NewChannel, index int) {
		if index == 2 {
			close(entered)
			select {
			case <-allow:
			case <-ctx.Done():
				return
			}
		}
		echoChannel(ctx, incoming, index)
	})
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	connection, err := sshclient.Dial(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { connection.Close(); waitConnection(t, connection) })
	if err := connection.WaitChannelReady(ctx); err != nil {
		t.Fatal(err)
	}
	first, err := connection.OpenShell(ctx, sshclient.ShellOptions{Columns: 80, Rows: 24})
	if err != nil {
		t.Fatal(err)
	}
	type opened struct {
		conn *sshclient.Conn
		err  error
	}
	second := make(chan opened, 1)
	go func() {
		conn, err := connection.OpenShell(ctx, sshclient.ShellOptions{Columns: 80, Rows: 24})
		second <- opened{conn: conn, err: err}
	}()
	select {
	case <-entered:
	case <-ctx.Done():
		t.Fatal("delayed channel creation did not reach the server")
	}
	waiting := make(chan error, 1)
	go func() { waiting <- connection.WaitChannelReady(ctx) }()
	close(allow)
	select {
	case err := <-waiting:
		if err != nil {
			t.Fatal(err)
		}
	case <-ctx.Done():
		t.Fatal("channel creation completion did not wake a queued intent")
	}
	select {
	case ready := <-second:
		if ready.err != nil {
			t.Fatal(ready.err)
		}
		ready.conn.Close()
	case <-ctx.Done():
		t.Fatal("second Shell did not open")
	}
	first.Close()
	waitConnection(t, connection)
}

func TestConnectionSubsystemKeepsProtocolAndSiblingIndependent(t *testing.T) {
	payload := []byte{0, 0, 0, 5, 2, 0, 0, 0, 3}
	var ptyRequests atomic.Int32
	cfg := channelServer(t, func(ctx context.Context, incoming ssh.NewChannel, index int) {
		if index == 1 {
			echoChannel(ctx, incoming, index)
			return
		}
		channel, requests, err := incoming.Accept()
		if err != nil {
			return
		}
		defer channel.Close()
		for request := range requests {
			if request.Type == "pty-req" {
				ptyRequests.Add(1)
			}
			if request.Type != "subsystem" {
				request.Reply(false, nil)
				continue
			}
			request.Reply(true, nil)
			channel.Stderr().Write([]byte("diagnostic, not protocol"))
			channel.Write(payload)
			channel.CloseWrite()
			return
		}
	})
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	connection, err := sshclient.Dial(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { connection.Close(); waitConnection(t, connection) })
	shell, err := connection.OpenShell(ctx, sshclient.ShellOptions{Columns: 80, Rows: 24})
	if err != nil {
		t.Fatal(err)
	}
	stream, err := connection.OpenSubsystem(ctx, "sftp")
	if err != nil {
		t.Fatal(err)
	}
	got, err := io.ReadAll(stream)
	if err != nil || !bytes.Equal(got, payload) || ptyRequests.Load() != 0 {
		t.Fatalf("binary subsystem: %x, PTY requests=%d, err=%v", got, ptyRequests.Load(), err)
	}
	stream.Close()
	if _, err := io.WriteString(shell, "sibling"); err != nil {
		t.Fatal(err)
	}
	got = make([]byte, len("sibling"))
	if _, err := io.ReadFull(shell, got); err != nil || string(got) != "sibling" {
		t.Fatalf("subsystem exit affected shell: %q, %v", got, err)
	}
	shell.Close()
	waitConnection(t, connection)
}

func TestConnectionDialAndExecIndependentOfShellAndBounded(t *testing.T) {
	execEntered := make(chan struct{})
	execRelease := make(chan struct{})
	var execCount atomic.Int32
	var execOnce sync.Once

	cfg := channelServer(t, func(ctx context.Context, incoming ssh.NewChannel, _ int) {
		switch incoming.ChannelType() {
		case "direct-tcpip":
			// Deliberately hang direct-tcpip opening without replying.
			<-ctx.Done()
		case "session":
			ch, reqs, err := incoming.Accept()
			if err != nil {
				return
			}
			defer ch.Close()
			var wg sync.WaitGroup
			for req := range reqs {
				switch req.Type {
				case "pty-req", "shell":
					req.Reply(true, nil)
					if req.Type == "shell" {
						wg.Go(func() { io.Copy(ch, ch) })
					}
				case "exec":
					req.Reply(true, nil)
					if execCount.Add(1) == 12 {
						execOnce.Do(func() { close(execEntered) })
					}
					wg.Go(func() {
						select {
						case <-execRelease:
						case <-ctx.Done():
						}
						ch.Write([]byte("ok"))
						ch.SendRequest("exit-status", false, ssh.Marshal(struct{ Status uint32 }{0}))
						ch.Close()
					})
				default:
					req.Reply(false, nil)
				}
			}
			wg.Wait()
		default:
			incoming.Reject(ssh.Prohibited, "unsupported")
		}
	})

	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	connection, err := sshclient.Dial(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { connection.Close(); waitConnection(t, connection) })
	release, err := connection.Retain()
	if err != nil {
		t.Fatal(err)
	}
	defer release()

	// Start a hung direct-tcpip DialContext; it must not block OpenShell or Exec.
	dialCtx, cancelDial := context.WithCancel(ctx)
	dialErr := make(chan error, 1)
	go func() {
		_, err := connection.DialContext(dialCtx, "tcp", "example.com:80")
		dialErr <- err
	}()

	shell, err := connection.OpenShell(ctx, sshclient.ShellOptions{Columns: 80, Rows: 24})
	if err != nil {
		t.Fatalf("hung DialContext blocked OpenShell: %v", err)
	}
	defer shell.Close()

	// Start 12 concurrent Exec calls (> semaphore 8); all 12 must enter concurrently
	// because the open semaphore is released right after session.Start(command).
	execDone := make(chan error, 12)
	for range 12 {
		go func() {
			out, err := connection.Exec(ctx, "slow")
			if err == nil && string(out) != "ok" {
				err = errors.New("unexpected stdout")
			}
			execDone <- err
		}()
	}
	select {
	case <-execEntered:
	case <-time.After(3 * time.Second):
		t.Fatal("12 concurrent Exec calls did not run concurrently (semaphore held past session.Start)")
	}
	close(execRelease)
	for range 12 {
		if err := <-execDone; err != nil {
			t.Fatalf("concurrent Exec failed: %v", err)
		}
	}

	cancelDial()
	if err := <-dialErr; !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled DialContext returned %v, want context.Canceled", err)
	}
}

func TestExecMonitorReturnsAfterReleasingMonitorReservation(t *testing.T) {
	cfg := channelServer(t, func(_ context.Context, incoming ssh.NewChannel, _ int) {
		channel, requests, err := incoming.Accept()
		if err != nil {
			return
		}
		defer channel.Close()
		for request := range requests {
			switch request.Type {
			case "exec":
				request.Reply(true, nil)
				channel.SendRequest("exit-status", false, ssh.Marshal(struct{ Status uint32 }{0}))
				return
			case "subsystem":
				request.Reply(true, nil)
			default:
				request.Reply(false, nil)
			}
		}
	})
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	connection, err := sshclient.Dial(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { connection.Close(); waitConnection(t, connection) })
	release, err := connection.Retain()
	if err != nil {
		t.Fatal(err)
	}
	defer release()

	for range 100 {
		if _, err := connection.ExecMonitor(ctx, "true"); err != nil {
			t.Fatalf("monitor command after previous successful sample: %v", err)
		}
	}
	stream, err := connection.OpenMonitorSFTP(ctx, nil)
	if err != nil {
		t.Fatalf("open disk probe after successful sample: %v", err)
	}
	defer stream.Close()
}

func TestConnectionExecAbortSendsSIGTERMAndTrimsStderr(t *testing.T) {
	sigCh := make(chan string, 1)
	started := make(chan struct{})
	cfg := channelServer(t, func(ctx context.Context, incoming ssh.NewChannel, _ int) {
		ch, reqs, err := incoming.Accept()
		if err != nil {
			return
		}
		defer ch.Close()
		for req := range reqs {
			switch req.Type {
			case "exec":
				var payload struct{ Command string }
				_ = ssh.Unmarshal(req.Payload, &payload)
				req.Reply(true, nil)
				if payload.Command == "whitespace-stderr" {
					ch.Stderr().Write([]byte("  \r\n\t "))
					ch.Write([]byte("clean"))
					ch.SendRequest("exit-status", false, ssh.Marshal(struct{ Status uint32 }{0}))
					return
				}
				close(started)
			case "signal":
				var payload struct{ Signal string }
				if ssh.Unmarshal(req.Payload, &payload) == nil {
					select {
					case sigCh <- payload.Signal:
					default:
					}
				}
				req.Reply(true, nil)
				return
			default:
				req.Reply(false, nil)
			}
		}
	})

	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	connection, err := sshclient.Dial(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { connection.Close(); waitConnection(t, connection) })
	release, err := connection.Retain()
	if err != nil {
		t.Fatal(err)
	}
	defer release()

	// Whitespace-only stderr with exit code 0 must not fail Exec.
	out, err := connection.Exec(ctx, "whitespace-stderr")
	if err != nil || string(out) != "clean" {
		t.Fatalf("Exec with whitespace-only stderr got out=%q err=%v", out, err)
	}

	execCtx, cancelExec := context.WithCancel(ctx)
	execDone := make(chan error, 1)
	go func() {
		_, err := connection.Exec(execCtx, "hang")
		execDone <- err
	}()
	<-started
	cancelExec()
	if err := <-execDone; !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled Exec returned %v, want context.Canceled", err)
	}
	select {
	case sig := <-sigCh:
		if sig != string(ssh.SIGTERM) {
			t.Fatalf("signal = %q, want %q", sig, ssh.SIGTERM)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("aborted Exec did not send SIGTERM before Close")
	}
}

func customAuthServer(t *testing.T, configure func(*ssh.ServerConfig)) (string, int, ssh.PublicKey) {
	t.Helper()
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	hostSigner, err := ssh.NewSignerFromKey(key)
	if err != nil {
		t.Fatal(err)
	}
	sc := &ssh.ServerConfig{}
	sc.AddHostKey(hostSigner)
	configure(sc)
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			raw, err := listener.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				server, chans, reqs, err := ssh.NewServerConn(c, sc)
				if err != nil {
					return
				}
				defer server.Close()
				go ssh.DiscardRequests(reqs)
				for ch := range chans {
					ch.Reject(ssh.Prohibited, "unused")
				}
			}(raw)
		}
	}()
	t.Cleanup(func() {
		listener.Close()
		<-done
	})
	host, portText, _ := net.SplitHostPort(listener.Addr().String())
	port, _ := strconv.Atoi(portText)
	return host, port, hostSigner.PublicKey()
}

func TestDialKeyboardInteractiveWithPublicKeyMFAAndBounds(t *testing.T) {
	_, clientKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	clientSigner, err := ssh.NewSignerFromKey(clientKey)
	if err != nil {
		t.Fatal(err)
	}

	// 1. Publickey + KeyboardInteractive MFA succeeds.
	host, port, hostPub := customAuthServer(t, func(sc *ssh.ServerConfig) {
		sc.PublicKeyCallback = func(_ ssh.ConnMetadata, key ssh.PublicKey) (*ssh.Permissions, error) {
			if bytes.Equal(key.Marshal(), clientSigner.PublicKey().Marshal()) {
				return nil, &ssh.PartialSuccessError{
					Next: ssh.ServerAuthCallbacks{
						KeyboardInteractiveCallback: func(_ ssh.ConnMetadata, challenge ssh.KeyboardInteractiveChallenge) (*ssh.Permissions, error) {
							ans, err := challenge("mfa", "Enter OTP", []string{"OTP:"}, []bool{true})
							if err != nil || len(ans) != 1 || ans[0] != "123456" {
								return nil, errors.New("bad OTP")
							}
							return &ssh.Permissions{}, nil
						},
					},
				}
			}
			return nil, errors.New("bad key")
		}
	})
	conn, err := sshclient.Dial(t.Context(), sshclient.Config{
		Host: host, Port: port, User: "u", Auth: "key", Signer: clientSigner,
		HostKey: ssh.FixedHostKey(hostPub),
		KeyboardInteractive: func(_, _ string, questions []string, _ []bool) ([]string, error) {
			if len(questions) != 1 || questions[0] != "OTP:" {
				return nil, errors.New("unexpected question")
			}
			return []string{"123456"}, nil
		},
	})
	if err != nil {
		t.Fatalf("publickey+keyboard-interactive MFA failed: %v", err)
	}
	conn.Close()
	waitConnection(t, conn)

	// 2. Oversized instruction/question (> 4 KiB) truncated cleanly at UTF-8 boundary,
	//    and answers cleared on error.
	longText := strings.Repeat("界", 2000) // 6000 bytes (> 4096)
	var seenInstruction, seenQuestion string
	var leaked []string
	host2, port2, hostPub2 := customAuthServer(t, func(sc *ssh.ServerConfig) {
		sc.KeyboardInteractiveCallback = func(_ ssh.ConnMetadata, challenge ssh.KeyboardInteractiveChallenge) (*ssh.Permissions, error) {
			_, err := challenge("n", longText, []string{longText}, []bool{false})
			return nil, err
		}
	})
	_, err = sshclient.Dial(t.Context(), sshclient.Config{
		Host: host2, Port: port2, User: "u", Auth: "password", Password: "pw",
		HostKey: ssh.FixedHostKey(hostPub2),
		KeyboardInteractive: func(_, instruction string, questions []string, _ []bool) ([]string, error) {
			seenInstruction = instruction
			seenQuestion = questions[0]
			leaked = []string{"secret-otp"}
			return leaked, errors.New("user canceled")
		},
	})
	if err == nil {
		t.Fatal("expected canceled keyboard-interactive dial to fail")
	}
	if len(seenInstruction) > 4096 || !utf8.ValidString(seenInstruction) {
		t.Fatalf("instruction not bounded/valid UTF-8: len=%d valid=%v", len(seenInstruction), utf8.ValidString(seenInstruction))
	}
	if len(seenQuestion) > 4096 || !utf8.ValidString(seenQuestion) {
		t.Fatalf("question not bounded/valid UTF-8: len=%d valid=%v", len(seenQuestion), utf8.ValidString(seenQuestion))
	}
	if leaked[0] != "" {
		t.Fatalf("expected answers slice to be cleared on error, got %q", leaked[0])
	}

	// 3. Reject > 16 prompts per packet and > 32 prompts per dial.
	tooManyPrompts := make([]string, 17)
	tooManyEchoes := make([]bool, 17)
	for i := range tooManyPrompts {
		tooManyPrompts[i] = "q"
	}
	host3, port3, hostPub3 := customAuthServer(t, func(sc *ssh.ServerConfig) {
		sc.KeyboardInteractiveCallback = func(_ ssh.ConnMetadata, challenge ssh.KeyboardInteractiveChallenge) (*ssh.Permissions, error) {
			_, err := challenge("n", "", tooManyPrompts, tooManyEchoes)
			return nil, err
		}
	})
	var invoked atomic.Bool
	_, err = sshclient.Dial(t.Context(), sshclient.Config{
		Host: host3, Port: port3, User: "u", Auth: "password", Password: "pw",
		HostKey: ssh.FixedHostKey(hostPub3),
		KeyboardInteractive: func(_, _ string, _ []string, _ []bool) ([]string, error) {
			invoked.Store(true)
			return nil, nil
		},
	})
	if err == nil || invoked.Load() {
		t.Fatalf("expected >16 prompts packet to be rejected before callback (err=%v, invoked=%v)", err, invoked.Load())
	}

	prompts16 := tooManyPrompts[:16]
	echoes16 := tooManyEchoes[:16]
	host4, port4, hostPub4 := customAuthServer(t, func(sc *ssh.ServerConfig) {
		sc.KeyboardInteractiveCallback = func(_ ssh.ConnMetadata, challenge ssh.KeyboardInteractiveChallenge) (*ssh.Permissions, error) {
			for range 3 {
				if _, err := challenge("n", "", prompts16, echoes16); err != nil {
					return nil, err
				}
			}
			return &ssh.Permissions{}, nil
		}
	})
	var calls atomic.Int32
	_, err = sshclient.Dial(t.Context(), sshclient.Config{
		Host: host4, Port: port4, User: "u", Auth: "password", Password: "pw",
		HostKey: ssh.FixedHostKey(hostPub4),
		KeyboardInteractive: func(_, _ string, q []string, _ []bool) ([]string, error) {
			calls.Add(1)
			return make([]string, len(q)), nil
		},
	})
	if err == nil || calls.Load() != 2 {
		t.Fatalf("expected 3rd round (48 > 32 prompts) to be rejected after 2 rounds, err=%v calls=%d", err, calls.Load())
	}
}

type basicHostKeyStore struct{}

func (basicHostKeyStore) CheckHostKey(context.Context, string, net.Addr, ssh.PublicKey) error {
	return nil
}
func (basicHostKeyStore) TrustHostKey(context.Context, string, net.Addr, ssh.PublicKey) error {
	return nil
}

type algoProviderStore struct {
	basicHostKeyStore
	algos []string
}

func (s algoProviderStore) HostKeyAlgorithms(context.Context, string, int) ([]string, error) {
	return s.algos, nil
}

func TestPreferredHostKeyAlgorithmsAndNegotiation(t *testing.T) {
	if got := sshclient.PreferredHostKeyAlgorithms(t.Context(), basicHostKeyStore{}, "host", 22); got != nil {
		t.Fatalf("store without provider should return nil, got %v", got)
	}
	algos := sshclient.PreferredHostKeyAlgorithms(t.Context(), algoProviderStore{algos: []string{ssh.KeyAlgoECDSA256, ssh.KeyAlgoRSA}}, "host", 22)
	if len(algos) < 4 || algos[0] != ssh.KeyAlgoECDSA256 || !slices.Contains(algos[:4], ssh.KeyAlgoRSASHA512) {
		t.Fatalf("unexpected prioritized algorithms: %v", algos)
	}

	// Verify real negotiation prefers trusted ECDSA key over server's Ed25519 key.
	_, edPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	edSigner, err := ssh.NewSignerFromKey(edPriv)
	if err != nil {
		t.Fatal(err)
	}
	ecdsaPriv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	ecdsaSigner, err := ssh.NewSignerFromKey(ecdsaPriv)
	if err != nil {
		t.Fatal(err)
	}

	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	go func() {
		raw, err := listener.Accept()
		if err != nil {
			return
		}
		defer raw.Close()
		sc := &ssh.ServerConfig{NoClientAuth: true}
		sc.AddHostKey(edSigner)
		sc.AddHostKey(ecdsaSigner)
		server, chans, reqs, err := ssh.NewServerConn(raw, sc)
		if err != nil {
			return
		}
		defer server.Close()
		go ssh.DiscardRequests(reqs)
		for ch := range chans {
			ch.Reject(ssh.Prohibited, "unused")
		}
	}()
	host, portText, _ := net.SplitHostPort(listener.Addr().String())
	port, _ := strconv.Atoi(portText)

	var negotiated ssh.PublicKey
	preferred := sshclient.PreferredHostKeyAlgorithms(t.Context(), algoProviderStore{algos: []string{ssh.KeyAlgoECDSA256}}, host, port)
	conn, err := sshclient.Dial(t.Context(), sshclient.Config{
		Host: host, Port: port, User: "u", Auth: "password",
		HostKeyAlgorithms: preferred,
		HostKey: func(_ string, _ net.Addr, key ssh.PublicKey) error {
			negotiated = key
			return nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	conn.Close()
	waitConnection(t, conn)
	if negotiated == nil || negotiated.Type() != ssh.KeyAlgoECDSA256 {
		t.Fatalf("expected ECDSA256 host key to be negotiated first, got %v", negotiated)
	}
}

func TestConnResizeUsesInputFailedAndAuthCapsPrivateKeySize(t *testing.T) {
	// Auth caps private key reads at 1 MiB.
	oversized := filepath.Join(t.TempDir(), "huge.key")
	if err := os.WriteFile(oversized, bytes.Repeat([]byte("A"), (1<<20)+1), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := sshclient.Dial(t.Context(), sshclient.Config{
		Host: "127.0.0.1", Port: 22, User: "u", Auth: "key", KeyPath: oversized,
		HostKey: func(string, net.Addr, ssh.PublicKey) error { return nil },
	})
	if err == nil || !strings.Contains(err.Error(), "exceeds") {
		t.Fatalf("expected oversized key error, got %v", err)
	}

	// Resize uses inputFailed: Resize after Close returns ErrClosedPipe and never triggers OnError.
	// Also test Resize when server closes channel while holding exit-status/stdout so WindowChange fails.
	cfg := channelServer(t, func(ctx context.Context, incoming ssh.NewChannel, _ int) {
		ch, reqs, err := incoming.Accept()
		if err != nil {
			return
		}
		defer ch.Close()
		for req := range reqs {
			req.Reply(req.Type == "pty-req" || req.Type == "shell", nil)
			if req.Type == "shell" {
				go func() {
					<-ctx.Done()
				}()
			}
		}
	})
	conn, err := sshclient.Dial(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close(); waitConnection(t, conn) })

	var onErrCount atomic.Int32
	shell, err := conn.OpenShell(t.Context(), sshclient.ShellOptions{
		Columns: 80, Rows: 24,
		OnError: func(error) { onErrCount.Add(1) },
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := shell.Resize(100, 30); err != nil {
		t.Fatalf("Resize on live shell failed: %v", err)
	}
	shell.Close()
	if err := shell.Resize(120, 40); !errors.Is(err, io.ErrClosedPipe) {
		t.Fatalf("expected ErrClosedPipe after Close, got %v", err)
	}
	if onErrCount.Load() != 0 {
		t.Fatalf("Resize after Close must not trigger OnError, got %d", onErrCount.Load())
	}
}

func TestDialRejectsLegacyAlgorithmsByDefaultAndAllowsOptIn(t *testing.T) {
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(key)
	if err != nil {
		t.Fatal(err)
	}
	insecure := ssh.InsecureAlgorithms()
	if len(insecure.Ciphers) == 0 {
		t.Skip("ssh.InsecureAlgorithms() has no legacy ciphers")
	}
	legacyCipher := insecure.Ciphers[0]

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			raw, err := ln.Accept()
			if err != nil {
				return
			}
			go func(raw net.Conn) {
				defer raw.Close()
				sc := &ssh.ServerConfig{
					Config:       ssh.Config{Ciphers: []string{legacyCipher}},
					NoClientAuth: true,
				}
				sc.AddHostKey(signer)
				server, chans, reqs, err := ssh.NewServerConn(raw, sc)
				if err != nil {
					return
				}
				defer server.Close()
				go ssh.DiscardRequests(reqs)
				for ch := range chans {
					ch.Reject(ssh.Prohibited, "unused")
				}
			}(raw)
		}
	}()

	host, portText, _ := net.SplitHostPort(ln.Addr().String())
	port, _ := strconv.Atoi(portText)
	baseCfg := sshclient.Config{
		Host: host, Port: port, User: "u", Auth: "password",
		HostKey: func(string, net.Addr, ssh.PublicKey) error { return nil },
	}
	if conn, err := sshclient.Dial(t.Context(), baseCfg); err == nil {
		conn.Close()
		waitConnection(t, conn)
		t.Fatalf("Dial unexpectedly negotiated legacy cipher %q without LegacyAlgorithms=true", legacyCipher)
	}

	optIn := baseCfg
	optIn.LegacyAlgorithms = true
	conn, err := sshclient.Dial(t.Context(), optIn)
	if err != nil {
		t.Fatalf("Dial with LegacyAlgorithms=true failed: %v", err)
	}
	conn.Close()
	waitConnection(t, conn)

	// PreferredHostKeyAlgorithmsWithLegacy omits SHA-1 ssh-rsa unless explicitly allowed.
	modern := sshclient.PreferredHostKeyAlgorithmsWithLegacy(t.Context(), algoProviderStore{algos: []string{ssh.KeyAlgoRSA}}, host, port, false)
	if slices.Contains(modern, ssh.KeyAlgoRSA) {
		t.Fatalf("modern host key algorithms unexpectedly included legacy ssh-rsa: %v", modern)
	}
	legacy := sshclient.PreferredHostKeyAlgorithmsWithLegacy(t.Context(), algoProviderStore{algos: []string{ssh.KeyAlgoRSA}}, host, port, true)
	if !slices.Contains(legacy, ssh.KeyAlgoRSA) || legacy[0] != ssh.KeyAlgoRSASHA512 {
		t.Fatalf("legacy host key algorithms should prefer rsa-sha2 then ssh-rsa, got: %v", legacy)
	}
}

func TestDialRestrictsUserPublicKeyAuthSigningUnlessLegacyEnabled(t *testing.T) {
	_, hostKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	hostSigner, err := ssh.NewSignerFromKey(hostKey)
	if err != nil {
		t.Fatal(err)
	}
	clientRSA, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	clientSigner, err := ssh.NewSignerFromKey(clientRSA)
	if err != nil {
		t.Fatal(err)
	}

	startAuthServer := func(pubKeyAuthAlgos []string) (string, int) {
		t.Helper()
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { ln.Close() })
		go func() {
			for {
				raw, err := ln.Accept()
				if err != nil {
					return
				}
				go func(raw net.Conn) {
					defer raw.Close()
					sc := &ssh.ServerConfig{
						PublicKeyAuthAlgorithms: pubKeyAuthAlgos,
						PublicKeyCallback: func(_ ssh.ConnMetadata, key ssh.PublicKey) (*ssh.Permissions, error) {
							if bytes.Equal(key.Marshal(), clientSigner.PublicKey().Marshal()) {
								return nil, nil
							}
							return nil, errors.New("unknown key")
						},
					}
					sc.AddHostKey(hostSigner)
					server, chans, reqs, err := ssh.NewServerConn(raw, sc)
					if err != nil {
						return
					}
					defer server.Close()
					go ssh.DiscardRequests(reqs)
					for ch := range chans {
						ch.Reject(ssh.Prohibited, "unused")
					}
				}(raw)
			}
		}()
		host, portText, _ := net.SplitHostPort(ln.Addr().String())
		port, _ := strconv.Atoi(portText)
		return host, port
	}

	// Server accepting only legacy SHA-1 ssh-rsa user signatures.
	legacyHost, legacyPort := startAuthServer([]string{ssh.KeyAlgoRSA})
	legacyCfg := sshclient.Config{
		Host: legacyHost, Port: legacyPort, User: "u", Auth: "key", Signer: clientSigner,
		HostKey: func(string, net.Addr, ssh.PublicKey) error { return nil },
	}
	if conn, err := sshclient.Dial(t.Context(), legacyCfg); err == nil {
		conn.Close()
		waitConnection(t, conn)
		t.Fatal("Dial unexpectedly signed user auth with SHA-1 ssh-rsa when LegacyAlgorithms=false")
	}
	legacyOptIn := legacyCfg
	legacyOptIn.LegacyAlgorithms = true
	if conn, err := sshclient.Dial(t.Context(), legacyOptIn); err != nil {
		t.Fatalf("Dial with LegacyAlgorithms=true failed against SHA-1 RSA server: %v", err)
	} else {
		conn.Close()
		waitConnection(t, conn)
	}

	// Server accepting modern rsa-sha2-256 user signatures succeeds with LegacyAlgorithms=false.
	modernHost, modernPort := startAuthServer([]string{ssh.KeyAlgoRSASHA256})
	modernCfg := sshclient.Config{
		Host: modernHost, Port: modernPort, User: "u", Auth: "key", Signer: clientSigner,
		HostKey: func(string, net.Addr, ssh.PublicKey) error { return nil },
	}
	if conn, err := sshclient.Dial(t.Context(), modernCfg); err != nil {
		t.Fatalf("Dial with LegacyAlgorithms=false failed against rsa-sha2-256 server: %v", err)
	} else {
		conn.Close()
		waitConnection(t, conn)
	}
}

func TestDialPreservesModernUserCertificatesInSSHAgent(t *testing.T) {
	_, hostKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	hostSigner, err := ssh.NewSignerFromKey(hostKey)
	if err != nil {
		t.Fatal(err)
	}
	_, caKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	caSigner, err := ssh.NewSignerFromKey(caKey)
	if err != nil {
		t.Fatal(err)
	}
	_, userEdKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	userEdSigner, err := ssh.NewSignerFromKey(userEdKey)
	if err != nil {
		t.Fatal(err)
	}
	cert := &ssh.Certificate{
		Key:             userEdSigner.PublicKey(),
		Serial:          1,
		CertType:        ssh.UserCert,
		KeyId:           "agent-ed25519-cert",
		ValidPrincipals: []string{"u"},
		ValidAfter:      uint64(time.Now().Add(-time.Minute).Unix()),
		ValidBefore:     uint64(time.Now().Add(time.Hour).Unix()),
	}
	if err := cert.SignCert(rand.Reader, caSigner); err != nil {
		t.Fatal(err)
	}

	keyring := agent.NewKeyring()
	if err := keyring.Add(agent.AddedKey{
		PrivateKey:  userEdKey,
		Certificate: cert,
	}); err != nil {
		t.Fatal(err)
	}
	agentLn, sockPath := listenTestAgent(t)
	t.Cleanup(func() { agentLn.Close() })
	go func() {
		for {
			c, err := agentLn.Accept()
			if err != nil {
				return
			}
			go func(conn net.Conn) {
				defer conn.Close()
				_ = agent.ServeAgent(keyring, conn)
			}(c)
		}
	}()
	t.Setenv("SSH_AUTH_SOCK", sockPath)

	checker := &ssh.CertChecker{
		IsUserAuthority: func(auth ssh.PublicKey) bool {
			return bytes.Equal(auth.Marshal(), caSigner.PublicKey().Marshal())
		},
	}
	sshLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { sshLn.Close() })
	go func() {
		for {
			raw, err := sshLn.Accept()
			if err != nil {
				return
			}
			go func(raw net.Conn) {
				defer raw.Close()
				sc := &ssh.ServerConfig{
					PublicKeyCallback: checker.Authenticate,
				}
				sc.AddHostKey(hostSigner)
				server, chans, reqs, err := ssh.NewServerConn(raw, sc)
				if err != nil {
					return
				}
				defer server.Close()
				go ssh.DiscardRequests(reqs)
				for ch := range chans {
					ch.Reject(ssh.Prohibited, "unused")
				}
			}(raw)
		}
	}()

	host, portText, _ := net.SplitHostPort(sshLn.Addr().String())
	port, _ := strconv.Atoi(portText)
	conn, err := sshclient.Dial(t.Context(), sshclient.Config{
		Host: host, Port: port, User: "u", Auth: "agent",
		HostKey: func(string, net.Addr, ssh.PublicKey) error { return nil },
	})
	if err != nil {
		t.Fatalf("Dial with modern Ed25519 user certificate in ssh-agent failed: %v", err)
	}
	conn.Close()
	waitConnection(t, conn)
}
