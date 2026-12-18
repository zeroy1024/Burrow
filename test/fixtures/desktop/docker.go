//go:build desktopintegration

// Package desktop controls only containers created by the requesting test.
package desktop

import (
	"bytes"
	"context"
	"crypto/rand"
	"os/exec"
	"strings"
	"testing"
	"time"
)

func Docker(t *testing.T, args ...string) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	var stderr bytes.Buffer
	cmd := exec.CommandContext(ctx, "docker", args...)
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("docker %s failed: %v: %s", args[0], err, stderr.String())
	}
	return strings.TrimSpace(string(out))
}

type Fixture struct{ ID, Address, Password string }

func Start(t *testing.T, backend string) Fixture { t.Helper(); return start(t, backend, false) }

func start(t *testing.T, backend string, proxy bool) Fixture {
	t.Helper()
	password := rand.Text()[:8]
	port := "5900"
	if backend == "xrdp" || backend == "xrdp-tls10" {
		port = "3389"
	}
	args := []string{"run", "--rm", "-d", "-e", "DESKTOP_PASSWORD=" + password, "-e", "BACKEND=" + backend, "-p", "127.0.0.1::" + port}
	if proxy {
		args = append(args, "-p", "127.0.0.1::4822")
	}
	id := Docker(t, append(args, "burrow/integration-desktop:local")...)
	t.Cleanup(func() {
		if t.Failed() {
			if port == "3389" {
				logs, _ := exec.Command("docker", "exec", id, "tail", "-n", "20", "/var/log/xrdp.log", "/var/log/xrdp-sesman.log").CombinedOutput()
				t.Log(string(logs))
			}
			logs, _ := exec.Command("docker", "logs", "--tail", "10", id).CombinedOutput()
			t.Log(string(logs))
		}
		if err := exec.Command("docker", "stop", "-t", "1", id).Run(); err != nil {
			t.Errorf("fixture cleanup: %v", err)
		}
	})
	address := Docker(t, "port", id, port+"/tcp")
	if !strings.HasPrefix(address, "127.0.0.1:") {
		t.Fatal("fixture not isolated")
	}
	return Fixture{ID: id, Address: address, Password: password}
}

// Proxy shares only the test desktop's network namespace. Both the native
// client and the local WebSocket relay have loopback-only host ports.
func Proxy(t *testing.T, backend string) (Fixture, string) {
	t.Helper()
	f := start(t, backend, true)
	addr := Docker(t, "port", f.ID, "4822/tcp")
	if !strings.HasPrefix(addr, "127.0.0.1:") {
		t.Fatal("proxy not isolated")
	}
	id := Docker(t, "run", "--rm", "-d", "--network", "container:"+f.ID, "guacamole/guacd:1.6.0")
	t.Cleanup(func() {
		if t.Failed() {
			logs, _ := exec.Command("docker", "logs", "--tail", "14", id).CombinedOutput()
			t.Log(string(logs))
		}
		if err := exec.Command("docker", "stop", "-t", "1", id).Run(); err != nil {
			t.Errorf("proxy cleanup: %v", err)
		}
	})
	port := "170C"
	if backend == "xrdp" || backend == "xrdp-tls10" {
		port = "0D3D"
	}
	Docker(t, "exec", f.ID, "sh", "-c", `for i in $(seq 1 100);do if grep -qi ':12D6 .* 0A ' /proc/net/tcp* && grep -qi ':`+port+` .* 0A ' /proc/net/tcp*;then exit 0;fi;sleep .1;done;exit 1`)
	return f, addr
}

// SSH starts a private, ephemeral login for testing both direct shells and
// gateway leases. Obtain the trusted public host key via the Docker control plane.
func SSH(t *testing.T) (Fixture, string) {
	t.Helper()
	password := rand.Text()
	id := Docker(t, "run", "--rm", "-d", "-p", "127.0.0.1::22", "-e", "DESKTOP_PASSWORD="+password, "--entrypoint", "/bin/sh", "burrow/integration-sshd:local", "-ec", `printf 'burrow:%s\n' "$DESKTOP_PASSWORD" | chpasswd && unset DESKTOP_PASSWORD && exec /usr/sbin/sshd -D -e`)
	t.Cleanup(func() { Docker(t, "stop", "-t", "1", id) })
	address := Docker(t, "port", id, "22/tcp")
	if !strings.HasPrefix(address, "127.0.0.1:") {
		t.Fatal("expected loopback-only SSH")
	}
	key := strings.Fields(Docker(t, "exec", id, "ssh-keygen", "-lf", "/etc/ssh/ssh_host_ed25519_key.pub"))
	if len(key) < 2 || !strings.HasPrefix(key[1], "SHA256:") {
		t.Fatal("missing SSH host key")
	}
	return Fixture{ID: id, Address: address, Password: password}, key[1]
}
