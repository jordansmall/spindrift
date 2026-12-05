package bindregistry

import (
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"os/exec"
	"strings"
	"time"

	"spindrift.dev/launcher/internal/registrymanifest"
)

func validateUpstream(host string, port int, secret string) error {
	if host == "" {
		return fmt.Errorf("bindregistry: upstream host must not be empty")
	}
	if port == 0 {
		return fmt.Errorf("bindregistry: upstream port must not be zero")
	}
	if secret == "" {
		return fmt.Errorf("bindregistry: secret must not be empty")
	}
	return nil
}

// NewTCPForwarder relays every request to http://upstreamHost:upstreamPort,
// attaching secret via registrymanifest.TCPSecretHeader (issue #3111). That
// header authenticates the hop: a TCP port has none of the filesystem
// permissions guarding the unix-socket transport, and socat cannot inject it.
// GET/HEAD enforcement and the upstream credential attach stay launcher-side.
func NewTCPForwarder(upstreamHost string, upstreamPort int, secret string) (http.Handler, error) {
	if err := validateUpstream(upstreamHost, upstreamPort, secret); err != nil {
		return nil, err
	}

	target := &url.URL{
		Scheme: "http",
		Host:   fmt.Sprintf("%s:%d", upstreamHost, upstreamPort),
	}

	rp := &httputil.ReverseProxy{
		Rewrite: func(pr *httputil.ProxyRequest) {
			// SetURL also rewrites the Host header to target's host; restore
			// the inbound Host, which the launcher-side proxy relies on to
			// derive the Forwarder's own address for the cargo dl rewrite.
			pr.SetURL(target)
			pr.Out.Host = pr.In.Host
			pr.Out.Header.Set(registrymanifest.TCPSecretHeader, secret)
		},
	}

	return rp, nil
}

// ServeRawRelay accepts connections on l and, for each, dials
// upstreamHost:upstreamPort, writes secret as the raw preamble the launcher's
// TLS-over-TCP listener requires, then copies bytes both ways untouched. It is
// Intercept Binding's Forwarder over TCP: the Box-side TLS bytes must reach the
// launcher unterminated, and socat cannot inject the preamble. It returns on
// invalid arguments or a non-temporary l.Accept error.
func ServeRawRelay(l net.Listener, upstreamHost string, upstreamPort int, secret string) error {
	if err := validateUpstream(upstreamHost, upstreamPort, secret); err != nil {
		return err
	}
	upstream := net.JoinHostPort(upstreamHost, fmt.Sprintf("%d", upstreamPort))
	var backoff time.Duration
	for {
		c, err := l.Accept()
		if err != nil {
			// Same retry policy as net/http.Server.Serve: a temporary error
			// (e.g. EMFILE) must not kill the relay for the whole run.
			if ne, ok := err.(net.Error); ok && ne.Temporary() { //nolint:staticcheck
				if backoff == 0 {
					backoff = 5 * time.Millisecond
				} else if backoff *= 2; backoff > time.Second {
					backoff = time.Second
				}
				time.Sleep(backoff)
				continue
			}
			return err
		}
		backoff = 0
		go relayWithPreamble(c, upstream, secret)
	}
}

func relayWithPreamble(client net.Conn, upstream, secret string) {
	defer client.Close()
	up, err := net.Dial("tcp", upstream)
	if err != nil {
		return
	}
	defer up.Close()
	if _, err := io.WriteString(up, secret); err != nil {
		return
	}
	done := make(chan struct{})
	go func() {
		_, _ = io.Copy(client, up)
		closeWrite(client)
		close(done)
	}()
	_, _ = io.Copy(up, client)
	closeWrite(up)
	<-done
}

// closeWrite half-closes c so the peer sees EOF while the other direction
// drains.
func closeWrite(c net.Conn) {
	if cw, ok := c.(interface{ CloseWrite() error }); ok {
		_ = cw.CloseWrite()
	}
}

// SpawnHTTPForwarder starts a detached Forwarder on 127.0.0.1:port relaying
// to upstreamHost:upstreamPort with secret attached via NewTCPForwarder. It
// execs binary's "forward-registry-tcp" subcommand (only driver-exec has one)
// because the image carries no standalone HTTP proxy the way it carries socat.
func SpawnHTTPForwarder(binary, upstreamHost string, upstreamPort int, secret string, port int) (int, error) {
	return spawnTCPForwarder(binary, upstreamHost, upstreamPort, secret, port)
}

// SpawnRawRelayForwarder is SpawnHTTPForwarder's Intercept Binding sibling: the
// child runs ServeRawRelay (-intercept) instead of the HTTP reverse proxy.
func SpawnRawRelayForwarder(binary, upstreamHost string, upstreamPort int, secret string, port int) (int, error) {
	return spawnTCPForwarder(binary, upstreamHost, upstreamPort, secret, port, "-intercept")
}

func spawnTCPForwarder(binary, upstreamHost string, upstreamPort int, secret string, port int, extraArgs ...string) (int, error) {
	cmd := exec.Command(binary, append([]string{
		"forward-registry-tcp",
		"-listen-port", fmt.Sprintf("%d", port),
		"-upstream-host", upstreamHost,
		"-upstream-port", fmt.Sprintf("%d", upstreamPort),
	}, extraArgs...)...)
	// The secret rides the environment, never argv, which ps and /proc expose
	// to any local user. Drop any inherited value so the child gets exactly
	// one entry.
	cmd.Env = append(filterEnv(os.Environ(), "REGISTRY_PROXY_TCP_SECRET"), "REGISTRY_PROXY_TCP_SECRET="+secret)
	return startDetached(cmd)
}

// filterEnv returns env with every entry for key removed.
func filterEnv(env []string, key string) []string {
	prefix := key + "="
	out := make([]string, 0, len(env))
	for _, e := range env {
		if !strings.HasPrefix(e, prefix) {
			out = append(out, e)
		}
	}
	return out
}
