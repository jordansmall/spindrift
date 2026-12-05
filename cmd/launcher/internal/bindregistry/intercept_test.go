package bindregistry

import (
	"bytes"
	"strconv"
	"strings"
	"testing"

	"spindrift.dev/launcher/internal/ecosystem"
	"spindrift.dev/launcher/internal/registrymanifest"
	"spindrift.dev/launcher/internal/registryvocab"
)

func setInterceptManifestEnv(t *testing.T, endpoint registrymanifest.Endpoint) {
	t.Helper()
	encoded, err := registrymanifest.Encode(registrymanifest.Manifest{Endpoint: endpoint, Binding: registryvocab.BindingIntercept})
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv(registrymanifest.EnvVar, encoded)
}

func TestResolveGate_InterceptListensOnPort443RelayingTheUnixSocket(t *testing.T) {
	socketPath := shortUnixSocketPath(t)
	listenOnFakeSocket(t, socketPath)
	setInterceptManifestEnv(t, registrymanifest.NewUnixEndpoint(socketPath))

	var probed, spawnedPort int
	var spawnedSocket string
	up := false
	gate := ResolveGate(&bytes.Buffer{}, withGateDefaults(GateDeps{
		Probe: func(p int) bool { probed = p; return up },
		Spawn: func(sock string, p int) (int, error) { spawnedSocket, spawnedPort = sock, p; up = true; return 7, nil },
	}))
	if !gate.Ready() || !gate.Intercept() {
		t.Fatalf("gate ready=%v intercept=%v (reason %q), want both", gate.Ready(), gate.Intercept(), gate.Reason())
	}
	if probed != 443 || spawnedPort != 443 || spawnedSocket != socketPath {
		t.Errorf("probed %d, spawned %q on %d, want 443 relaying %q", probed, spawnedSocket, spawnedPort, socketPath)
	}
}

func TestResolveGate_InterceptSpawnsTheRawRelayForATCPEndpoint(t *testing.T) {
	setInterceptManifestEnv(t, registrymanifest.NewTCPEndpoint("host.example", "1234"))
	t.Setenv("REGISTRY_PROXY_TCP_SECRET", "s3cr3t")
	var gotHost, gotSecret string
	var gotUpstreamPort, gotListenPort int
	up := false
	gate := ResolveGate(&bytes.Buffer{}, withGateDefaults(GateDeps{
		Probe: func(int) bool { return up },
		Spawn: spawnNoop,
		SpawnTCP: func(string, int, string, int) (int, error) {
			t.Fatal("spawned the HTTP TCP Forwarder under Intercept")
			return 0, nil
		},
		SpawnTCPRelay: func(h string, p int, s string, l int) (int, error) {
			gotHost, gotUpstreamPort, gotSecret, gotListenPort = h, p, s, l
			up = true
			return 9, nil
		},
	}))
	if !gate.Ready() || !gate.Intercept() {
		t.Fatalf("ready=%v intercept=%v reason=%q, want both ready and intercept", gate.Ready(), gate.Intercept(), gate.Reason())
	}
	if gotHost != "host.example" || gotUpstreamPort != 1234 || gotSecret != "s3cr3t" || gotListenPort != InterceptForwarderPort {
		t.Errorf("SpawnTCPRelay called with (%q, %d, %q, %d), want (host.example, 1234, s3cr3t, %d)", gotHost, gotUpstreamPort, gotSecret, gotListenPort, InterceptForwarderPort)
	}
}

func TestResolveGate_InterceptTCPEndpointWithoutSecretIsUnusable(t *testing.T) {
	setInterceptManifestEnv(t, registrymanifest.NewTCPEndpoint("host.example", "1234"))
	t.Setenv("REGISTRY_PROXY_TCP_SECRET", "")
	gate := ResolveGate(&bytes.Buffer{}, withGateDefaults(GateDeps{
		Probe: probeNever,
		Spawn: spawnNoop,
		SpawnTCPRelay: func(string, int, string, int) (int, error) {
			t.Fatal("spawned the raw relay without a secret")
			return 0, nil
		},
	}))
	if gate.Ready() || !strings.Contains(gate.Reason(), "REGISTRY_PROXY_TCP_SECRET") {
		t.Errorf("ready=%v reason=%q, want an unusable gate naming the missing secret", gate.Ready(), gate.Reason())
	}
}

func TestResolveGate_ConfigBindingStaysOnTheForwarderPort(t *testing.T) {
	mountSocketManifest(t)
	var probed int
	gate := ResolveGate(&bytes.Buffer{}, withGateDefaults(GateDeps{Probe: func(p int) bool { probed = p; return true }, Spawn: spawnNoop}))
	if gate.Intercept() || !gate.Ready() || probed != ForwarderPort {
		t.Errorf("intercept=%v ready=%v probed %d, want config on %s", gate.Intercept(), gate.Ready(), probed, strconv.Itoa(ForwarderPort))
	}
}

func TestPlaceholderExports_ReadyGateExportsWithoutTheInTreeRewrite(t *testing.T) {
	dir := placeholderRepo(t, "x.lock", "# v1\n", placeholderConfig)
	gate := ReadyGate(registrymanifest.Manifest{})
	exports, ok := PlaceholderExports(&bytes.Buffer{}, dir, []ecosystem.Strategy{placeholderRow}, gate)
	if !ok || len(exports) != 2 {
		t.Errorf("exports = %v ok=%v, want the two inert placeholders", exports, ok)
	}
	if exports, _ := PlaceholderExports(&bytes.Buffer{}, dir, []ecosystem.Strategy{placeholderRow}, Gate{}); len(exports) != 0 {
		t.Errorf("absent gate exported %v", exports)
	}
}
