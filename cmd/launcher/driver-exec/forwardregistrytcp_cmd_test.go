package main

import (
	"bytes"
	"io"
	"net"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestRunForwardRegistryTCP_MissingListenPortFlag(t *testing.T) {
	var stdout bytes.Buffer
	rc := runForwardRegistryTCP([]string{"-upstream-host", "127.0.0.1", "-upstream-port", "1"}, &stdout)
	if rc != 1 {
		t.Fatalf("runForwardRegistryTCP exit = %d, want 1 (stdout=%q)", rc, stdout.String())
	}
}

func TestRunForwardRegistryTCP_MissingUpstreamHostFlag(t *testing.T) {
	var stdout bytes.Buffer
	rc := runForwardRegistryTCP([]string{"-listen-port", "1", "-upstream-port", "1"}, &stdout)
	if rc != 1 {
		t.Fatalf("runForwardRegistryTCP exit = %d, want 1 (stdout=%q)", rc, stdout.String())
	}
}

func TestRunForwardRegistryTCP_MissingUpstreamPortFlag(t *testing.T) {
	var stdout bytes.Buffer
	rc := runForwardRegistryTCP([]string{"-listen-port", "1", "-upstream-host", "127.0.0.1"}, &stdout)
	if rc != 1 {
		t.Fatalf("runForwardRegistryTCP exit = %d, want 1 (stdout=%q)", rc, stdout.String())
	}
}

// The secret must never have a flag fallback, because a flag value is
// visible via ps and proc. Every flag is present here, so only the missing
// env var can make the run fail.
func TestRunForwardRegistryTCP_MissingSecretEnv(t *testing.T) {
	t.Setenv("REGISTRY_PROXY_TCP_SECRET", "")

	var stdout bytes.Buffer
	rc := runForwardRegistryTCP([]string{"-listen-port", "1", "-upstream-host", "127.0.0.1", "-upstream-port", "1"}, &stdout)
	if rc != 1 {
		t.Fatalf("runForwardRegistryTCP exit = %d, want 1 (stdout=%q)", rc, stdout.String())
	}
}

func TestRunForwardRegistryTCP_InterceptStillRequiresSecretEnv(t *testing.T) {
	t.Setenv("REGISTRY_PROXY_TCP_SECRET", "")

	var stdout bytes.Buffer
	rc := runForwardRegistryTCP([]string{"-intercept", "-listen-port", "1", "-upstream-host", "127.0.0.1", "-upstream-port", "1"}, &stdout)
	if rc != 1 || !strings.Contains(stdout.String(), "REGISTRY_PROXY_TCP_SECRET") {
		t.Fatalf("exit = %d, stdout=%q, want 1 naming the secret env", rc, stdout.String())
	}
}

// -intercept must select the raw relay: the upstream sees the secret as the
// first bytes of a relayed connection, which the HTTP forwarder never sends.
func TestRunForwardRegistryTCP_InterceptServesTheRawRelay(t *testing.T) {
	const secret = "s3cr3t"
	t.Setenv("REGISTRY_PROXY_TCP_SECRET", secret)
	up, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer up.Close()
	got := make(chan string, 1)
	go func() {
		c, err := up.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		_ = c.SetReadDeadline(time.Now().Add(5 * time.Second))
		pre := make([]byte, len(secret))
		if _, err := io.ReadFull(c, pre); err != nil {
			got <- "preamble read: " + err.Error()
			return
		}
		got <- string(pre)
	}()

	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := l.Addr().(*net.TCPAddr).Port
	l.Close()

	// Serves forever on success, so it is left running for the test's life.
	go runForwardRegistryTCP([]string{
		"-intercept",
		"-listen-port", strconv.Itoa(port),
		"-upstream-host", "127.0.0.1",
		"-upstream-port", strconv.Itoa(up.Addr().(*net.TCPAddr).Port),
	}, io.Discard)

	var c net.Conn
	for deadline := time.Now().Add(5 * time.Second); ; {
		c, err = net.Dial("tcp", "127.0.0.1:"+strconv.Itoa(port))
		if err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("relay never listened: %v", err)
		}
		time.Sleep(10 * time.Millisecond)
	}
	defer c.Close()

	select {
	case pre := <-got:
		if pre != secret {
			t.Errorf("upstream preamble = %q, want %q", pre, secret)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("upstream never received a relayed connection")
	}
}
