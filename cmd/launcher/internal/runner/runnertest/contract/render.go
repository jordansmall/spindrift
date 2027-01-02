package contract

import (
	"bytes"
	"cmp"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"testing"

	"spindrift.dev/launcher/internal/registrymanifest"
	"spindrift.dev/launcher/internal/runner"
	"spindrift.dev/launcher/internal/runner/runnertest"
)

// Mount is one bind a decoder recovered.
type Mount struct {
	Source, Target string
	ReadOnly       bool
}

// Decoded is what a decoder recovers from one recorded launch argv.
type Decoded struct {
	Name     string
	Env      map[string]string // every on-argv env entry, baked ones included; build it with PutEnv
	Mounts   []Mount           // every bind, baked ones included
	AddHosts []string          // hosts mapped to host-gateway
	// LoopbackHosts are the hosts the launch maps to loopback, in order.
	LoopbackHosts []string
	// PortFloor is the unprivileged-port floor the launch lowers the Box's
	// network namespace to; empty when it lowers none.
	PortFloor string
	// TrustBundle is the content of the file the launch binds read-only at
	// runner.TrustBundleTarget, as the Box saw it; nil when it binds none.
	TrustBundle []byte
	Network     runner.NetworkMode
	// ClosureGeneration is nil when the argv binds no generation.
	ClosureGeneration *runner.AgentGeneration
	// ClosurePrefetch is the PREFETCH content a bound generation rendered;
	// empty when no generation is bound.
	ClosurePrefetch string
}

// Launch is one row's input: a Box plus the adapter's network-mode config,
// which is not a Box field today (ADR 0069 decision 6 moves it into the
// shared plan).
type Launch struct {
	Box     runner.Box
	Network runner.NetworkMode
	// ImageRoots is the harness's ImageRoots, which checkRow fills in so a
	// facet can compose the bundle the Box should have seen.
	ImageRoots []byte
}

// BakedSet names what an adapter renders whatever its Box.
type BakedSet struct {
	EnvKeys, MountTargets []string
}

// PutEnv records k=v in env, the way every decoder must: a key a launch
// renders twice is an error, not a silent overwrite.
func PutEnv(env map[string]string, k, v string) error {
	if _, dup := env[k]; dup {
		return fmt.Errorf("env %s rendered twice", k)
	}
	env[k] = v
	return nil
}

// RenderingHarness is what an adapter supplies to run the rendering contract.
type RenderingHarness interface {
	// Family is the harness's runner family: runner.KindOCI or runner.KindBwrap.
	Family() string
	// Render runs l.Box through the adapter's real Run under l.Network
	// against a recording fake CLI (runnertest.NewFakeCLI) whose launch
	// invocation prints Stdout to stdout, and returns that invocation's
	// recorded argv. The adapter must be configured with
	// runnertest.DriverSessionCacheTarget as its Driver session-cache dir.
	Render(t *testing.T, l Launch) []string
	// Decode parses argv from Render back into what it rendered.
	Decode(t *testing.T, argv []string) Decoded
	// Baked lists the env keys and mount targets the adapter renders for l
	// regardless of its Box. The contract subtracts each listed entry
	// exactly once before comparing, so a duplicate of one still fails. They
	// are keyed by env key and mount target because their values vary per
	// closure generation and per run.
	Baked(l Launch) BakedSet
	// ImageRoots is the public-roots file the harness's fake environment holds
	// where the adapter reads it (runner.ImageRootsPath), which the adapter
	// must compose into the bundle bound at runner.TrustBundleTarget.
	ImageRoots() []byte
}

const (
	// Stdout is what the fake CLI's launch invocation prints.
	Stdout = "contract-stdout-marker"
	// envKey must stay outside runner.OffArgvKeys: those values never reach
	// argv by design, which the per-adapter tests pin.
	envKey = "CONTRACT_PROBE"

	// outboxTarget mirrors the in-Box target runner.BuildMountSpecs binds
	// Box.OutboxDir at.
	outboxTarget = "/outbox"

	// networkField is the pseudo-field for the adapter's network-mode config,
	// which is not a Box field.
	networkField = "Network"
)

type familyOnly struct {
	Family string
	Reason string
	// Otherwise rewrites the row's launch into what every other family
	// renders instead: the field absent, or the mode it aliases to. The row's
	// own facet then pins that rendering, so a wrong one is not mistaken for
	// the absence the guard promises. A stale guard fails too: the facet must
	// NOT hold for the row's own launch on any other family.
	Otherwise func(Launch) Launch
}

func absentName(l Launch) Launch { l.Box.Name = ""; return l }

func noAddHost(l Launch) Launch {
	l.Box.RegistryProxy.TCPAddHost = false
	l.Box.SignalSocket.TCPAddHost = false
	return l
}

func noClosureGeneration(l Launch) Launch { l.Box.ClosureGeneration = nil; return l }

func rendersAs(m runner.NetworkMode) func(Launch) Launch {
	return func(l Launch) Launch { l.Network = m; return l }
}

type row struct {
	name  string
	field string // a runner.Box field name, or networkField
	// launch builds the row's input; every Box it returns has a Name.
	launch func(t *testing.T) Launch
	// only restricts the row to one family; see familyOnly.Otherwise.
	only *familyOnly
}

// unrendered lists Box fields no adapter renders, each with the reason.
var unrendered = map[string]string{
	"Issue":     "neither adapter reads it; Name carries the Box identity",
	"OnOOMKill": "a callback the bwrap runner invokes after the Box exits; it is not part of the launch rendering",
}

func minimal() Launch { return Launch{Box: runner.Box{Name: boxName}} }

func withBox(f func(t *testing.T, b *runner.Box)) func(t *testing.T) Launch {
	return func(t *testing.T) Launch {
		l := minimal()
		f(t, &l.Box)
		return l
	}
}

func network(m runner.NetworkMode) func(*testing.T) Launch {
	return func(*testing.T) Launch { l := minimal(); l.Network = m; return l }
}

func sockets(pairs ...[2]string) func(*testing.T, *runner.Box) {
	return func(t *testing.T, b *runner.Box) {
		for _, p := range pairs {
			b.Sockets = append(b.Sockets, runner.SocketMount{
				Source: runnertest.NewTestSocket(t, p[0]),
				Target: p[1],
			})
		}
	}
}

var (
	tcpHost = registrymanifest.NewTCPEndpoint("host.docker.internal", "8080")

	ociOnlyAddHost = &familyOnly{
		Family:    runner.KindOCI,
		Reason:    "bwrap's registry transport is always unix (RegistryProxyTransport returns a unix endpoint), and the Signal socket takes that same verdict (dispatch/box.go passes it to startSignalSocket), so bwrap never needs a host-gateway mapping",
		Otherwise: noAddHost,
	}

	bwrapOnlyClosure = &familyOnly{
		Family:    runner.KindBwrap,
		Reason:    "OCI boots a baked image and never binds a closure generation",
		Otherwise: noClosureGeneration,
	}
)

// closureGenerationWith binds a generation whose fields all differ from the
// baked ones and whose prefetch file holds prefetch.
func closureGenerationWith(prefetch string) func(t *testing.T) Launch {
	return withBox(func(t *testing.T, b *runner.Box) {
		file := filepath.Join(t.TempDir(), "prefetch")
		if err := os.WriteFile(file, []byte(prefetch), 0o600); err != nil {
			t.Fatal(err)
		}
		b.ClosureGeneration = &runner.AgentGeneration{
			PrefetchFile:  file,
			AgentFiles:    "/nix/store/contract-agent-files",
			AgentEnv:      "/nix/store/contract-agent-env",
			NixConfigFile: "/nix/store/contract-nix-conf",
			Generation:    "contract-gen-1",
		}
	})
}

var table = []row{
	{"Name", "Name", withBox(func(*testing.T, *runner.Box) {}),
		&familyOnly{Family: runner.KindOCI, Reason: "bwrap keys a Box by its cgroup dir and running map, never argv", Otherwise: absentName}},
	{"Env/plain", "Env", withBox(func(_ *testing.T, b *runner.Box) {
		b.Env = map[string]string{envKey: "one", envKey + "_2": "two"}
	}), nil},
	{"Output/buffer", "Output", withBox(func(_ *testing.T, b *runner.Box) { b.Output = &bytes.Buffer{} }), nil},
	{"DriverCacheDir/set", "DriverCacheDir", withBox(func(t *testing.T, b *runner.Box) {
		b.DriverCacheDir = t.TempDir()
	}), nil},
	{"DriverCacheDir/unset", "DriverCacheDir", withBox(func(*testing.T, *runner.Box) {}), nil},
	{"OutboxDir/set", "OutboxDir", withBox(func(t *testing.T, b *runner.Box) {
		b.OutboxDir = t.TempDir()
	}), nil},
	{"OutboxDir/unset", "OutboxDir", withBox(func(*testing.T, *runner.Box) {}), nil},
	{"MirrorDir/set", "MirrorDir", withBox(func(t *testing.T, b *runner.Box) {
		b.MirrorDir = t.TempDir()
	}), nil},
	{"MirrorDir/unset", "MirrorDir", withBox(func(*testing.T, *runner.Box) {}), nil},
	{"Sockets/single", "Sockets", withBox(sockets([2]string{"a.sock", "/run/contract/a.sock"})), nil},
	{"Sockets/two", "Sockets", withBox(sockets(
		[2]string{"a.sock", "/run/contract/a.sock"},
		[2]string{"b.sock", "/run/contract/b.sock"},
	)), nil},
	{"RegistryProxy/unix", "RegistryProxy", withBox(func(t *testing.T, b *runner.Box) {
		b.RegistryProxy.Endpoint = registrymanifest.NewUnixEndpoint(runner.RegistryProxySocketTarget)
		sockets([2]string{"registry.sock", runner.RegistryProxySocketTarget})(t, b)
	}), nil},
	{"RegistryProxy/tcp-add-host", "RegistryProxy", withBox(func(_ *testing.T, b *runner.Box) {
		b.RegistryProxy = runner.RegistryProxyLocation{Endpoint: tcpHost, TCPSecret: "s", TCPAddHost: true}
	}), ociOnlyAddHost},
	{"RegistryProxy/tcp-no-add-host", "RegistryProxy", withBox(func(_ *testing.T, b *runner.Box) {
		b.RegistryProxy = runner.RegistryProxyLocation{Endpoint: tcpHost, TCPSecret: "s"}
	}), nil},
	{"SignalSocket/unix", "SignalSocket", withBox(sockets([2]string{"signal.sock", runner.SignalSocketTarget})), nil},
	{"SignalSocket/tcp-add-host", "SignalSocket", withBox(func(_ *testing.T, b *runner.Box) {
		b.SignalSocket = runner.SignalSocketLocation{Endpoint: tcpHost, TCPAddHost: true}
	}), ociOnlyAddHost},
	{"SignalSocket/tcp-add-host-shared", "SignalSocket", withBox(func(_ *testing.T, b *runner.Box) {
		// The production shape: both share one transport verdict, so one host.
		b.RegistryProxy = runner.RegistryProxyLocation{Endpoint: tcpHost, TCPSecret: "s", TCPAddHost: true}
		b.SignalSocket = runner.SignalSocketLocation{Endpoint: tcpHost, TCPAddHost: true}
	}), ociOnlyAddHost},
	{"SignalSocket/tcp-no-add-host", "SignalSocket", withBox(func(_ *testing.T, b *runner.Box) {
		b.SignalSocket = runner.SignalSocketLocation{Endpoint: tcpHost}
	}), nil},
	{"Intercept/off", "Intercept", withBox(func(*testing.T, *runner.Box) {}), nil},
	{"Intercept/one-route-host", "Intercept", withBox(routeHosts("api.example.com")), nil},
	{"Intercept/two-route-hosts", "Intercept", withBox(routeHosts("api.example.com", "git.example.org")), nil},
	{"ClosureGeneration/unset", "ClosureGeneration", withBox(func(*testing.T, *runner.Box) {}), nil},
	{"ClosureGeneration/set", "ClosureGeneration", closureGenerationWith("echo contract-prefetch"), bwrapOnlyClosure},
	// An empty prefetch is a legitimate swapped value, not "unset": bwrap must
	// render "" rather than fall back to the baked one.
	{"ClosureGeneration/set-empty-prefetch", "ClosureGeneration", closureGenerationWith(""), bwrapOnlyClosure},
	{"Network/open", networkField, network(runner.NetworkModeOpen),
		&familyOnly{Family: runner.KindOCI, Reason: "bwrap's pasta namespace always runs --no-map-gw (ADR 0042), so open renders identically to no-host-loopback", Otherwise: rendersAs(runner.NetworkModeNoHostLoopback)}},
	{"Network/zero", networkField, network(""),
		&familyOnly{Family: runner.KindOCI, Reason: "bwrap isolates every mode but host, the zero value included (BwrapNetwork), so pasta's --no-map-gw renders it identically to no-host-loopback", Otherwise: rendersAs(runner.NetworkModeNoHostLoopback)}},
	{"Network/no-host-loopback", networkField, network(runner.NetworkModeNoHostLoopback), nil},
	{"Network/none", networkField, network(runner.NetworkModeNone), nil},
	{"Network/host", networkField, network(runner.NetworkModeHost),
		&familyOnly{Family: runner.KindBwrap, Reason: "OCI has no host-netns rendering; Config.OCINetwork treats host as open", Otherwise: rendersAs(runner.NetworkModeOpen)}},
}

// facets compare what a decoder recovered against the spec exactly, after
// checkRow subtracts the harness's baked set, so a stray or repeated entry
// fails.
var facets = map[string]func(d Decoded, l Launch) error{
	"Name": func(d Decoded, l Launch) error {
		if d.Name != l.Box.Name {
			return fmt.Errorf("name = %q, want %q", d.Name, l.Box.Name)
		}
		return nil
	},
	"Env": launchWide,
	"Output": func(_ Decoded, l Launch) error {
		buf, ok := l.Box.Output.(*bytes.Buffer)
		if !ok {
			return fmt.Errorf("Output is %T, want *bytes.Buffer", l.Box.Output)
		}
		if !bytes.Contains(buf.Bytes(), []byte(Stdout)) {
			return fmt.Errorf("Output = %q, want it to contain %q", buf.String(), Stdout)
		}
		return nil
	},
	"DriverCacheDir":    launchWide,
	"OutboxDir":         launchWide,
	"MirrorDir":         launchWide,
	"Sockets":           addHosts,
	"RegistryProxy":     addHosts,
	"SignalSocket":      addHosts,
	"ClosureGeneration": closureGeneration,
	"Intercept":         intercept,
	networkField: func(d Decoded, l Launch) error {
		// The zero value is specced as open: OCINetwork emits no --network
		// flag for it, so both families render it exactly as they render open.
		want := l.Network
		if want == "" {
			want = runner.NetworkModeOpen
		}
		if d.Network != want {
			return fmt.Errorf("network = %q, want %q", d.Network, want)
		}
		return nil
	},
}

// launchWide is the facet of a field whose whole rendering is env or mounts:
// checkRow's whole-launch env and mount equality is its check.
func launchWide(Decoded, Launch) error { return nil }

func isLaunchWide(f func(Decoded, Launch) error) bool {
	return reflect.ValueOf(f).Pointer() == reflect.ValueOf(launchWide).Pointer()
}

func env(d Decoded, l Launch) error {
	if !maps.Equal(d.Env, l.Box.Env) {
		return fmt.Errorf("env = %v, want %v", d.Env, l.Box.Env)
	}
	return nil
}

// ownedMounts is every bind the spec asks for; only the mirror is read-only.
func ownedMounts(b runner.Box) []Mount {
	var want []Mount
	if b.DriverCacheDir != "" {
		want = append(want, Mount{b.DriverCacheDir, runnertest.DriverSessionCacheTarget, false})
	}
	if b.OutboxDir != "" {
		want = append(want, Mount{b.OutboxDir, outboxTarget, false})
	}
	if b.MirrorDir != "" {
		want = append(want, Mount{b.MirrorDir, runner.MirrorTarget, true})
	}
	for _, s := range b.Sockets {
		want = append(want, Mount{s.Source, s.Target, false})
	}
	return want
}

func compareMounts(a, b Mount) int {
	return cmp.Or(
		cmp.Compare(a.Target, b.Target),
		cmp.Compare(a.Source, b.Source),
		cmp.Compare(boolInt(a.ReadOnly), boolInt(b.ReadOnly)),
	)
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

// mounts wants the launch's binds to be exactly the ones the spec asks for,
// in any order, plus under Intercept Binding one read-only bind at
// runner.TrustBundleTarget whatever its source: the intercept facet pins what
// that file holds.
func mounts(d Decoded, l Launch) error {
	all := slices.Clone(d.Mounts)
	if l.Box.Intercept.On() {
		i := slices.IndexFunc(all, func(m Mount) bool { return m.Target == runner.TrustBundleTarget })
		if i < 0 {
			return fmt.Errorf("mounts = %+v, want a bind at %s", d.Mounts, runner.TrustBundleTarget)
		}
		if !all[i].ReadOnly {
			return fmt.Errorf("trust bundle bind %+v is writable, want read-only", all[i])
		}
		all = slices.Delete(all, i, i+1)
	}
	got := slices.SortedFunc(slices.Values(all), compareMounts)
	want := slices.SortedFunc(slices.Values(ownedMounts(l.Box)), compareMounts)
	if !slices.Equal(got, want) {
		return fmt.Errorf("mounts = %+v, want %+v", got, want)
	}
	return nil
}

// subtractBaked returns d without the harness's baked env and mounts, one
// mount per baked target. A baked entry the launch lacks is an error: the
// harness's declaration is stale.
func subtractBaked(d Decoded, baked BakedSet) (Decoded, error) {
	d.Env = maps.Clone(d.Env)
	for _, k := range baked.EnvKeys {
		if _, ok := d.Env[k]; !ok {
			return d, fmt.Errorf("baked env %s is not rendered: stale Baked declaration", k)
		}
		delete(d.Env, k)
	}
	d.Mounts = slices.Clone(d.Mounts)
	for _, target := range baked.MountTargets {
		i := slices.IndexFunc(d.Mounts, func(m Mount) bool { return m.Target == target })
		if i < 0 {
			return d, fmt.Errorf("baked mount %s is not rendered: stale Baked declaration", target)
		}
		d.Mounts = slices.Delete(d.Mounts, i, i+1)
	}
	return d, nil
}

// bakedCollision rejects a row whose spec names an env key or mount target
// the harness bakes, which subtraction would otherwise mask.
func bakedCollision(l Launch, baked BakedSet) error {
	for k := range l.Box.Env {
		if slices.Contains(baked.EnvKeys, k) {
			return fmt.Errorf("env key %s collides with a baked env key", k)
		}
	}
	for _, m := range ownedMounts(l.Box) {
		if slices.Contains(baked.MountTargets, m.Target) {
			return fmt.Errorf("mount target %s collides with a baked mount target", m.Target)
		}
	}
	return nil
}

// closureGeneration wants the Box's generation recovered field for field. The
// prefetch file is compared by content: bwrap renders what the file holds, not
// its path.
func closureGeneration(d Decoded, l Launch) error {
	want, got := l.Box.ClosureGeneration, d.ClosureGeneration
	if (want == nil) != (got == nil) {
		return fmt.Errorf("ClosureGeneration = %+v, want %+v", got, want)
	}
	if want == nil {
		return nil
	}
	w, g := *want, *got
	w.PrefetchFile, g.PrefetchFile = "", ""
	if w != g {
		return fmt.Errorf("ClosureGeneration (PrefetchFile aside) = %+v, want %+v", g, w)
	}
	content, err := os.ReadFile(want.PrefetchFile)
	if err != nil {
		return fmt.Errorf("read PrefetchFile: %w", err)
	}
	if d.ClosurePrefetch != string(content) {
		return fmt.Errorf("ClosurePrefetch = %q, want %q", d.ClosurePrefetch, content)
	}
	return nil
}

// addHosts serves the three fields whose rendering is a socket bind, a
// host-gateway mapping, or both. The binds are checkRow's to pin, so this
// pins the mappings, and the empty ones on rows that carry none.
func addHosts(d Decoded, l Launch) error {
	// Registry proxy then Signal socket, as oci's addHostTargets orders them.
	// They share one transport verdict, so the normal TCP case maps one host.
	var want []string
	if p := l.Box.RegistryProxy; p.TCPAddHost {
		want = append(want, p.Endpoint.Host())
	}
	if s := l.Box.SignalSocket; s.TCPAddHost && !slices.Contains(want, s.Endpoint.Host()) {
		want = append(want, s.Endpoint.Host())
	}
	if !slices.Equal(d.AddHosts, want) {
		return fmt.Errorf("add-hosts = %v, want %v", d.AddHosts, want)
	}
	return nil
}

// Rendering runs the rendering contract against h: every Box field a runner
// renders on argv reads back as the spec asked, or is explicitly named as
// unrendered, or is a statement about one family only.
func Rendering(t *testing.T, h RenderingHarness) {
	t.Helper()
	rendering(t, h, table, unrendered)
}

func rendering(t *testing.T, h RenderingHarness, rows []row, unrendered map[string]string) {
	t.Helper()
	if err := validate(t, rows, unrendered); err != nil {
		t.Fatal(err)
	}
	for _, r := range rows {
		t.Run(r.name, func(t *testing.T) {
			if err := checkRow(t, h, r); err != nil {
				t.Error(err)
			}
		})
	}
}

// validate fails on a malformed table: a guard without a reason or an
// Otherwise, a guard on a launch-wide field, a row for an unknown field, a Box
// field no row and no unrendered entry covers, or a network mode (the zero
// value included) no networkField row covers.
func validate(t *testing.T, rows []row, unrendered map[string]string) error {
	boxType := reflect.TypeOf(runner.Box{})
	covered := map[string]bool{}
	modes := map[runner.NetworkMode]bool{}
	for _, r := range rows {
		if r.only != nil && r.only.Reason == "" {
			return fmt.Errorf("row %s: only(%s) carries no Reason", r.name, r.only.Family)
		}
		if r.only != nil && r.only.Otherwise == nil {
			return fmt.Errorf("row %s: only(%s) carries no Otherwise", r.name, r.only.Family)
		}
		facet, ok := facets[r.field]
		if !ok {
			return fmt.Errorf("row %s: no facet for field %q", r.name, r.field)
		}
		if r.only != nil && isLaunchWide(facet) {
			return fmt.Errorf("row %s: only(%s) guards %s, whose env and mounts checkRow compares for every family", r.name, r.only.Family, r.field)
		}
		covered[r.field] = true
		if r.field == networkField {
			modes[r.launch(t).Network] = true
		}
	}
	for _, m := range append([]runner.NetworkMode{""}, runner.NetworkModes()...) {
		if !modes[m] {
			return fmt.Errorf("network mode %q has no row: add a %s row for it", m, networkField)
		}
	}
	for name, reason := range unrendered {
		if _, ok := boxType.FieldByName(name); !ok {
			return fmt.Errorf("unrendered %q is not a runner.Box field", name)
		}
		if reason == "" {
			return fmt.Errorf("unrendered %q carries no reason", name)
		}
		if covered[name] {
			return fmt.Errorf("Box field %s is both unrendered and tabled", name)
		}
		covered[name] = true
	}
	for i := range boxType.NumField() {
		if name := boxType.Field(i).Name; !covered[name] {
			return fmt.Errorf("runner.Box field %s has no row and is not listed unrendered: add a rendering row or an unrendered entry with a reason", name)
		}
	}
	return nil
}

func checkRow(t *testing.T, h RenderingHarness, r row) error {
	t.Helper()
	l := r.launch(t)
	if l.Box.Name == "" {
		return fmt.Errorf("row %s: launch has no Box.Name", r.name)
	}
	for k := range l.Box.Env {
		if runner.IsOffArgvKey(k) {
			return fmt.Errorf("row %s: env key %s is off-argv by design", r.name, k)
		}
	}
	l.ImageRoots = h.ImageRoots()
	baked := h.Baked(l)
	if err := bakedCollision(l, baked); err != nil {
		return fmt.Errorf("row %s: %w", r.name, err)
	}
	d, err := subtractBaked(h.Decode(t, h.Render(t, l)), baked)
	if err != nil {
		return fmt.Errorf("row %s: %w", r.name, err)
	}
	// validate rejects a guard on a launch-wide field, so every row owes the
	// whole-launch equality: a stray or repeated entry fails whichever field
	// the row probes.
	if err := errors.Join(env(d, l), mounts(d, l)); err != nil {
		return fmt.Errorf("row %s: %w", r.name, err)
	}
	err = facets[r.field](d, l)
	if r.only != nil && r.only.Family != h.Family() {
		if err == nil {
			return fmt.Errorf("stale guard: %s renders %s though the row says only %s (%s); remove the guard",
				h.Family(), r.name, r.only.Family, r.only.Reason)
		}
		if err := facets[r.field](d, r.only.Otherwise(l)); err != nil {
			return fmt.Errorf("row %s: %s renders it neither as the row asks nor as the guard says it does instead: %w",
				r.name, h.Family(), err)
		}
		return nil
	}
	return err
}

func routeHosts(hosts ...string) func(*testing.T, *runner.Box) {
	return func(t *testing.T, b *runner.Box) {
		b.Intercept.RouteHosts = hosts
		b.Intercept.BoxCACert = runnertest.CertPEM(t)
	}
}

// intercept wants exactly the route hosts mapped to loopback, in order, the
// port floor lowered to 443, and the trust bundle the Box saw to be the
// image's roots plus the Box CA certificate; none of them when Intercept is
// off.
func intercept(d Decoded, l Launch) error {
	var wantBundle []byte
	if l.Box.Intercept.On() {
		wantBundle = runner.TrustBundle(l.ImageRoots, l.Box.Intercept.BoxCACert)
	}
	if !bytes.Equal(d.TrustBundle, wantBundle) {
		return fmt.Errorf("trust bundle = %q, want %q", d.TrustBundle, wantBundle)
	}
	if want := l.Box.Intercept.RouteHosts; !slices.Equal(d.LoopbackHosts, want) {
		return fmt.Errorf("loopback hosts = %v, want %v", d.LoopbackHosts, want)
	}
	want := ""
	if l.Box.Intercept.On() {
		want = strconv.Itoa(runner.InterceptPortFloor)
	}
	if d.PortFloor != want {
		return fmt.Errorf("port floor = %q, want %q", d.PortFloor, want)
	}
	return nil
}
