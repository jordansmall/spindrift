// Package connectorhost loads a Connector (ADR 0073), a wasip1 reactor module,
// into a sandbox that grants it nothing and runs its protocol handshake.
package connectorhost

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"spindrift.dev/launcher/internal/connectorprotocol"
)

// ProtocolVersion is the Connector protocol core speaks.
const ProtocolVersion = "0.4.2"

// Limits on every call into a Connector. The bases are wide multiples of what
// a Go reactor needs in the interpreter, because Nix CI runs under load. A
// connector_call adds an allowance per request byte (limitsFor): a correct
// Connector's cost grows with its input, while a hostile one is still bounded
// by what the host chose to send. The time budget also stops during an
// http_request and grows with the response bytes delivered (budget), capped
// by maxHTTPRequests, maxHTTPTime and maxResponseCredit.
const (
	callBudget = 5 * time.Second
	// initBudget covers _initialize, which boots Go's runtime inside the
	// interpreter.
	initBudget     = 30 * time.Second
	memoryCapBytes = 64 << 20
	// maxOutput bounds one result, a call response or the handshake; it is checked
	// before the bytes are read.
	maxOutput = 8 << 20
	// maxRequest bounds one connector_call request, refused before the guest sees
	// it. It covers a 4 MiB logscan line, the most the launcher reads: valid JSON
	// at most doubles in encoding (HTML escaping is off, so only " and \ grow),
	// though control bytes and invalid UTF-8 grow up to 6x. It caps every scaled
	// limit: at maxRequest a call gets at most 5 s + 8 min, 192 MiB of memory and
	// 56 MiB of output, plus response credit for bytes the host delivered.
	maxRequest = 8 << 20
	// The allowances per request byte, sized from the fixture Driver's decode under
	// the interpreter: time is linear in request bytes at 4 to 11 s per MiB, peak
	// guest memory is at most ~9 bytes per request byte, and a response is about
	// as long as its request but at most 6 times it, since the JSON escape \u00XX
	// stands for one request byte. The time and memory allowances keep 5x and 2x
	// headroom.
	budgetPerMiB         = 60 * time.Second
	memoryPerRequestByte = 16
	outputPerRequestByte = 6
	// maxHTTPRequests bounds the http_requests in one call. The clock stops while
	// one is served, so this and maxHTTPTime, not the budget, bound a guest
	// looping on them.
	maxHTTPRequests = 128
	// maxHTTPTime bounds the wall-clock time one call spends in http_requests
	// together; 128 requests of httpRequestTimeout each would run over two hours.
	maxHTTPTime = 5 * time.Minute
	// maxResponseCredit bounds the response bytes one call earns budgetPerMiB for,
	// so the credit is at most 32 min however much the host delivers.
	maxResponseCredit = 32 << 20
	// maxTableEntries bounds the tables' declared minimums together, since wazero
	// allocates them in full at instantiation. A Go reactor declares ~6000 entries.
	maxTableEntries = 1 << 16
	// maxFrameSlots bounds one function's frame: its parameters, declared locals
	// and the most operands its stack holds. The interpreter keeps all three on
	// one growing stack, up to its 2000-frame call stack, so 2000 frames of this
	// many 8-byte slots stay near memoryCapBytes even after the slice doubles.
	// The fixture Go reactors need at most 27 slots in a frame.
	maxFrameSlots = 1 << 11
	// maxModuleLocals bounds every function's declared locals together, since
	// wazero sizes them all at compile time. The fixture Go reactors declare
	// 8000 to 12000 in total.
	maxModuleLocals = 1 << 20
)

// limits are the ceilings on one call into a Connector.
type limits struct {
	budget time.Duration
	memory uint64 // bytes of module memory
	output uint64 // bytes of result
}

// initLimits are the limits of _initialize, which sends no request.
var initLimits = limits{budget: initBudget, memory: memoryCap, output: maxOutput}

// memoryCap is the base memory cap: a var only so tests can lower it.
// initLimits copies it at package init, so a writer updates both.
var memoryCap uint64 = memoryCapBytes

// callBudgetBase is the base call budget: a var only so tests can lower it.
var callBudgetBase = callBudget

// httpTimeCap is maxHTTPTime: a var only so tests can lower it.
var httpTimeCap = maxHTTPTime

// guestEnv is the guest's environment: nil in production, set only from tests.
var guestEnv map[string]string

// limitsFor returns the ceilings for a call whose request is requestBytes long;
// the handshake, which sends none, gets the bases. requestBytes never exceeds
// maxRequest, so the Duration cannot overflow.
func limitsFor(requestBytes int) limits {
	n := uint64(requestBytes)
	return limits{
		budget: callBudgetBase + time.Duration(n)*budgetPerMiB>>20,
		memory: memoryCap + n*memoryPerRequestByte,
		output: maxOutput + n*outputPerRequestByte,
	}
}

// currentMinor is the 0.y of ProtocolVersion. Core accepts this minor and the
// one before it, so a Connector survives one core upgrade.
var currentMinor = func() int {
	minor, _ := strconv.Atoi(strings.Split(ProtocolVersion, ".")[1])
	return minor
}()

// brokenAxes are the axes whose methods the current minor changed
// incompatibly: 0.4 dropped forge.remote, made forge.probe required and
// reshaped driver.sessionFlags, so a previous-minor Connector on any of them
// would load and then fail its first call. Reconsider the list on the next
// minor bump.
var brokenAxes = []connectorprotocol.Axis{connectorprotocol.AxisForge, connectorprotocol.AxisDriver}

var (
	// ErrProtocolUnsupported marks a Connector whose protocol version is outside
	// the window core accepts; the concrete error is a *ProtocolError.
	ErrProtocolUnsupported = errors.New("connector protocol unsupported")
	// ErrHandshake marks a module that failed to load or to complete the
	// handshake. It wraps the specific cause, which still matches its own
	// sentinel (ErrBudget, ErrTrap, ErrMemoryCap, ErrDeclaredSize, ErrExport,
	// ErrOutputTooLarge, ErrMalformedOutput, ErrHTTPRequestLimit, the sentinel of
	// a Host call that failed closed (see ErrCall), or context.DeadlineExceeded);
	// invalid wasm or an unlinkable import matches only this.
	ErrHandshake = errors.New("connector handshake failed")
	// ErrCall marks a failed connector_call. It wraps the specific cause, which
	// still matches its own sentinel: ErrBudget, ErrTrap, ErrMemoryCap,
	// ErrOutputTooLarge, ErrMalformedOutput (including a Host call's pointers
	// outside module memory), ErrExport, ErrUnusable, ErrHTTPRequestLimit, the
	// caller's context error, or for a network Connector ErrRouteRefused,
	// ErrResponseTooLarge or ErrAudit (a Host call failed closed; not also
	// ErrTrap). Every such guest failure but ErrExport closes the Connector.
	// A Connector-reported error, or a result failing the Driver's host-side
	// validation (an unknown pattern reason, a ResolveExit answer breaking the
	// invariant), matches only ErrCall and leaves the Connector usable (a
	// *CallError carrying its Class); so does ErrRequestTooLarge, which never
	// reaches the guest.
	ErrCall = errors.New("connector call failed")
	// ErrExport marks an export that is missing or lacks the signature the ABI
	// gives it: connector_handshake takes nothing and returns an i64,
	// connector_alloc takes an i32 and returns an i32, connector_call takes two
	// i32 and returns an i64. It also marks a start section: the ABI initialises
	// through _initialize, under a budget, so a start function, which would run
	// unbudgeted at instantiation, is refused.
	ErrExport = errors.New("connector export missing or of the wrong signature")
	// ErrBudget marks a call that ran past its wall-clock budget. wazero has no
	// instruction budget, so wall-clock time is the only bound on a looping guest.
	ErrBudget = errors.New("connector call exceeded its time budget")
	// ErrHTTPRequestLimit marks a call that made more than maxHTTPRequests
	// http_requests or spent more than maxHTTPTime in them; the host refuses the
	// one past the count and cuts off the one that runs the time out.
	ErrHTTPRequestLimit = errors.New("connector call exceeded its http_request limit")
	// ErrTrap marks a module that trapped or exited during a call. Go's wasip1
	// runtime turns a panic into proc_exit(2), so a panic surfaces here too.
	ErrTrap = errors.New("connector trapped")
	// ErrMemoryCap marks a module that tried to grow its memory past the cap, or
	// declared a memory minimum above it.
	ErrMemoryCap = errors.New("connector exceeded its memory cap")
	// ErrDeclaredSize marks a module that declares tables, vectors, or function
	// frames (parameters, locals and operand-stack height) beyond the host's caps,
	// or a vector count beyond the bytes left in its section; it is refused before
	// it compiles. Other structural problems the size scan finds, such as a section
	// length past the binary or a malformed LEB128, match only ErrHandshake.
	ErrDeclaredSize = errors.New("connector declares tables, frames or vectors beyond the host's caps")
	// ErrOutputTooLarge marks a result whose length is over the output cap.
	ErrOutputTooLarge = errors.New("connector output too large")
	// ErrRequestTooLarge marks a request over maxRequest. The host refuses it
	// before the guest sees it, so the Connector stays usable; a Driver degrades
	// the refused call (a decode line becomes KindUnparsed).
	ErrRequestTooLarge = errors.New("connector request too large")
	// ErrMalformedOutput marks output the host cannot take at face value: a
	// result or buffer pointing outside module memory, a result that is not valid
	// UTF-8 JSON, a response that is not a {result, error} envelope, or a result
	// that does not decode into the caller's value. The handshake result must also
	// carry its required fields.
	ErrMalformedOutput = errors.New("connector output malformed")
	// ErrUnusable marks a Connector that already failed a call or was closed:
	// its module is gone, so every further call is refused.
	ErrUnusable = errors.New("connector unusable")
)

// ProtocolError is a Connector protocol version core refuses: outside its
// window, or inside it on an axis the current minor broke.
type ProtocolError struct {
	Version string // the Connector's protocolVersion as it declared it
	Name    string // the Connector's row name; empty when the load has none
	Axis    string // the broken axis a previous-minor Connector declared; empty when outside the window
}

func (e *ProtocolError) Error() string {
	who := "connector"
	if e.Name != "" {
		who = fmt.Sprintf("connector %q", e.Name)
	}
	if e.Axis != "" {
		return fmt.Sprintf("%s declares protocol %q on the %s axis, which changed in %s: core needs %s; rebuild it against the current SDK",
			who, e.Version, e.Axis, ProtocolVersion, minorSeries(currentMinor))
	}
	return fmt.Sprintf("%s protocol %q is outside core's supported range %s (core speaks %s); rebuild it against the current SDK or upgrade core to match",
		who, e.Version, supportedRange(), ProtocolVersion)
}

func (e *ProtocolError) Unwrap() error { return ErrProtocolUnsupported }

func supportedRange() string {
	return fmt.Sprintf("%s to %s", minorSeries(currentMinor-1), minorSeries(currentMinor))
}

func minorSeries(minor int) string { return fmt.Sprintf("0.%d.x", minor) }

// protocolMinor returns the minor of a strict MAJOR.MINOR.PATCH version of
// decimal digits without leading zeros, major 0; ok is false for anything else.
func protocolMinor(version string) (minor int, ok bool) {
	parts := strings.Split(version, ".")
	if len(parts) != 3 || parts[0] != "0" || !canonical(parts[1]) || !canonical(parts[2]) {
		return 0, false
	}
	minor, err := strconv.Atoi(parts[1])
	return minor, err == nil
}

// CheckProtocol reports whether core accepts a Connector declaring version and
// capabilities: a valid minor version equal to core's, or the one before it
// unless the Connector declares a capability on a brokenAxes axis.
func CheckProtocol(version string, capabilities []string) error {
	minor, ok := protocolMinor(version)
	if !ok || (minor != currentMinor && minor != currentMinor-1) {
		return &ProtocolError{Version: version}
	}
	if minor == currentMinor-1 {
		for _, c := range capabilities {
			if axis := connectorprotocol.Capabilities[c]; slices.Contains(brokenAxes, axis) {
				return &ProtocolError{Version: version, Axis: string(axis)}
			}
		}
	}
	return nil
}

func canonical(p string) bool {
	return p == "0" || (p != "" && p[0] != '0' && strings.Trim(p, "0123456789") == "")
}

// Connector is a loaded Connector that completed the handshake. It is safe for
// concurrent use: calls into its module are serialized.
type Connector struct {
	ProtocolVersion string
	Capabilities    []string
	// DecodeWarn, if set before any decoder is opened, gets the first decode failure
	// of each decoder instance; the line still decodes as unparsed. The caller binds
	// the Driver name. It may run on any goroutine a Decoder runs on.
	DecodeWarn func(error)

	// engine runs the module; every call into it holds mu but Abort.
	engine engine
	// network is the grant LoadNetwork gave, nil for Load.
	network *Network
	// host serves network's Host calls; nil for Load. Its failed flag says a
	// Host call already audited this call's failure. Guarded by mu.
	host *networkCalls
	// now is the wall clock a guest decoder is built against: the guest's own
	// clock is wazero's fixed fake epoch (ADR 0073).
	now func() time.Time
	// mu serializes guest calls, since the engine is not safe for concurrent
	// use, and guards dead.
	mu   sync.Mutex
	dead bool // a call failed or Close ran: the module is gone
	// err is the failure that killed the module; nil after a plain Close. Atomic
	// so Err never waits on mu, which a call holds for its whole exchange.
	err atomic.Pointer[error]
}

// Err returns the call failure that made the Connector unusable, nil while it
// is usable or after only Close. It serves callers with no error return (a
// Decoder degrades a failed call to an unparsed event) and a cache replacing a
// killed Connector. It does not wait for an in-flight call.
func (c *Connector) Err() error {
	if p := c.err.Load(); p != nil {
		return *p
	}
	return nil
}

// Close releases the Connector's engine; later calls return ErrUnusable.
func (c *Connector) Close(ctx context.Context) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.dead = true
	if c.network != nil {
		c.network.closeIdle()
	}
	return c.engine.close(ctx)
}

// Abort kills the module without taking mu, so it ends a call another goroutine
// is inside; Close cannot, since exchange holds mu throughout. The call
// then fails and marks the Connector dead as any other failure. engine is set
// once, in loadWith, so reading it here without mu is safe.
func (c *Connector) Abort() { c.engine.abort() }

// encodeRequest is the one encoding of a connector_call request, so the size
// check in exchange and logWindow measure the same bytes.
func encodeRequest(method string, params any) ([]byte, error) {
	// No HTML escaping: <, > and & would each grow 6x. Encode appends a newline;
	// trim it so the bytes match json.Marshal's.
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(struct {
		Method string `json:"method"`
		Params any    `json:"params"`
	}{method, params}); err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(buf.Bytes(), []byte("\n")), nil
}

// Call sends one request through connector_call and decodes the response's
// result into result, which may be nil to ignore it. A failure wraps ErrCall
// (see there). A failure or a Connector-reported error also carries the
// host-side reason of the call's last http_request if it was admitted but
// could not be sent.
//
// A failed exchange or response leaves the module in an unknown state, so the
// Connector is closed and every later call returns ErrUnusable; a
// Connector-reported error is an answer and does not.
func (c *Connector) Call(ctx context.Context, method string, params, result any) error {
	req, err := encodeRequest(method, params)
	if err != nil {
		return fmt.Errorf("%w: %s: %w", ErrCall, method, err)
	}
	return c.exchange(ctx, method, req, result)
}

// callRaw is Call for a raw request, "<method>\n<payload>": the payload crosses
// as bytes, never JSON-encoded. The request's length, method line included, is
// what the size cap and limitsFor see, as for a JSON one.
func (c *Connector) callRaw(ctx context.Context, method string, payload []byte, result any) error {
	return c.exchange(ctx, method, rawRequest(method, payload), result)
}

// rawRequest is the framing callRaw sends, which a codec sizes its envelope by.
func rawRequest(method string, payload []byte) []byte {
	return append(append([]byte(method), '\n'), payload...)
}

// exchange sends the encoded request req and decodes the response, as Call
// documents.
func (c *Connector) exchange(ctx context.Context, method string, req []byte, result any) error {
	fail := func(err error) error { return fmt.Errorf("%w: %s: %w", ErrCall, method, err) }
	// The guest sees only ErrHTTPSend's fixed text; the detail rides here.
	failWithHost := func(err error) error {
		if c.host != nil && c.host.sendErr != nil {
			err = fmt.Errorf("%w; host: %w", err, c.host.sendErr)
		}
		return fail(err)
	}
	if len(req) > maxRequest {
		return fail(fmt.Errorf("%w: %d bytes, cap %d", ErrRequestTooLarge, len(req), maxRequest))
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.dead {
		return fail(ErrUnusable)
	}
	if c.host != nil {
		c.host.failed = false
		c.host.sendErr = nil
		c.host.limit = rateLimitSignal{}
	}
	raw, err := c.engine.call(ctx, req)
	if errors.Is(err, ErrExport) {
		// The module lacks the call exports: nothing ran, so it stays usable.
		return fail(err)
	}
	var resp *response
	if err == nil {
		resp, err = decodeResponse(raw)
	}
	if err == nil {
		err = decodeResult(resp, result)
	}
	if err != nil {
		c.dead = true
		withoutHost := fail(err)
		err = failWithHost(err)
		c.err.Store(&err)
		// A Host call's fatal failure was audited where it happened; any other
		// failed call (a rejected result, a trap, a budget or memory limit) has not.
		// The send detail stays off it: the request's own entry carries it.
		if c.host != nil && !c.host.failed {
			c.network.recordFailure(DecisionFailed, withoutHost)
		}
		// Not ctx: a cancelled caller must not stop the module being released.
		_ = c.engine.close(context.WithoutCancel(ctx))
		return err
	}
	if resp.Error != nil {
		ce := resp.callError()
		// The host saw the limit, so it overrides the untrusted guest's class and
		// supplies the Reset the guest cannot vouch for.
		if c.host != nil && c.host.limit.kind != "" {
			ce.Class = RateLimited
			ce.Reset = c.host.limit.reset
		}
		return failWithHost(ce)
	}
	return nil
}

type response struct {
	Result json.RawMessage `json:"result"`
	Error  *string         `json:"error"`
	Class  string          `json:"class"`
}

// decodeResponse decodes the {result, error} envelope connector_call returned.
func decodeResponse(raw []byte) (*response, error) {
	var resp response
	if err := json.Unmarshal(raw, &resp); err != nil {
		return nil, fmt.Errorf("connector_call: %w: malformed response: %w", ErrMalformedOutput, err)
	}
	return &resp, nil
}

// decodeResult decodes a successful response's result into result; a
// Connector-reported error or a nil result has nothing to decode.
func decodeResult(resp *response, result any) error {
	if resp.Error != nil || result == nil {
		return nil
	}
	if err := json.Unmarshal(resp.Result, result); err != nil {
		return fmt.Errorf("decode result: %w: %w", ErrMalformedOutput, err)
	}
	return nil
}

type handshake struct {
	ProtocolVersion string   `json:"protocolVersion"`
	Capabilities    []string `json:"capabilities"`
}

// Load compiles wasm, runs its _initialize and handshake, and refuses a
// protocol version outside core's window.
//
// The sandbox grants nothing: wazero's ModuleConfig defaults to no filesystem,
// environment, arguments or stdio, fake clocks and deterministic randomness,
// and WASI is the only host module (bar an escapeprobe build's test-only
// spindrift_escape), so any other import fails to link. A Driver Connector
// gets no Host calls (ADR 0073 rule 2); only LoadNetwork grants
// spindrift.http_request. Memory and table minimums and frame slots are
// capped, reference types, SIMD and multi-value are off (so table.grow does
// not compile), and every call, _initialize included, runs under a wall-clock
// budget. A call's budget and memory and output caps grow with its request
// (limitsFor).
func Load(ctx context.Context, wasm []byte) (*Connector, error) {
	return loadWith(ctx, wasm, interpretedEngine(), nil)
}

// LoadNetwork is Load for a network Connector (ADR 0073): it also links the one
// Host call spindrift.http_request, served by n, which must name the Connector,
// carry a valid Route table and have an Audit log. A config that does not is
// refused before the module compiles, with ErrRouteTable for the routes. The
// interpreter runs it as in Load.
func LoadNetwork(ctx context.Context, wasm []byte, n Network) (*Connector, error) {
	if err := checkGrant(n); err != nil {
		return nil, err
	}
	return loadWith(ctx, wasm, interpretedEngine(), &n)
}

// checkGrant refuses a network grant before any module compiles for it.
func checkGrant(n Network) error {
	if n.Name == "" || n.Audit == nil {
		return errors.New("connector network grant needs a name and an audit log")
	}
	if err := checkSeams(n, testing.Testing()); err != nil {
		return err
	}
	return ValidateRoutes(n.Routes)
}

// LoadCompiled is Load under wazero's compiler where the platform has one,
// trading a slower load for much cheaper guest calls. It is for test binaries
// that push many lines through one Connector; the launcher uses Load (ADR 0073,
// amendment for #6798). A non-empty cacheDir shares the compiled module on
// disk across processes.
func LoadCompiled(ctx context.Context, wasm []byte, cacheDir string) (*Connector, error) {
	return loadWith(ctx, wasm, compiledEngine(cacheDir), nil)
}

// LoadNetworkCompiled is LoadNetwork under the compiler, as LoadCompiled is to
// Load: for test binaries that drive a network Connector hard. The grant is
// checked as in LoadNetwork, before the module compiles.
func LoadNetworkCompiled(ctx context.Context, wasm []byte, n Network, cacheDir string) (*Connector, error) {
	if err := checkGrant(n); err != nil {
		return nil, err
	}
	return loadWith(ctx, wasm, compiledEngine(cacheDir), &n)
}

// loadWith runs the module over the engine mk builds and checks its handshake.
// network is the Host call grant, nil for none.
func loadWith(ctx context.Context, wasm []byte, mk engineFactory, network *Network) (*Connector, error) {
	c := &Connector{network: network, now: time.Now}
	if network != nil {
		network.useChecked()
	}
	// A nil *networkCalls in the interface would read as a grant.
	var host hostCalls
	if network != nil {
		c.host = &networkCalls{n: network}
		host = c.host
	}
	e, err := mk(ctx, wasm, host)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrHandshake, err)
	}
	h, err := handshakeOver(ctx, e)
	if err == nil {
		err = CheckProtocol(h.ProtocolVersion, h.Capabilities)
	}
	if err != nil {
		var pe *ProtocolError
		if network != nil && errors.As(err, &pe) {
			pe.Name = network.Name
		}
		_ = e.close(context.WithoutCancel(ctx))
		return nil, err
	}
	c.engine, c.ProtocolVersion, c.Capabilities = e, h.ProtocolVersion, h.Capabilities
	return c, nil
}

// handshakeOver runs and decodes e's handshake.
func handshakeOver(ctx context.Context, e engine) (*handshake, error) {
	fail := func(err error) (*handshake, error) { return nil, fmt.Errorf("%w: %w", ErrHandshake, err) }
	raw, err := e.handshake(ctx)
	if err != nil {
		return fail(err)
	}
	h, err := decodeHandshake(raw)
	if err != nil {
		return fail(err)
	}
	return h, nil
}

// decodeHandshake decodes the handshake result; protocolVersion and
// capabilities are both required.
func decodeHandshake(raw []byte) (*handshake, error) {
	var h handshake
	if err := json.Unmarshal(raw, &h); err != nil {
		return nil, fmt.Errorf("connector_handshake: %w: %w", ErrMalformedOutput, err)
	}
	// null and {} decode cleanly, so check the fields; capabilities is [] when
	// empty because the SDK always emits it.
	if h.ProtocolVersion == "" || h.Capabilities == nil {
		return nil, fmt.Errorf("connector_handshake: %w: protocolVersion and capabilities are required", ErrMalformedOutput)
	}
	return &h, nil
}
