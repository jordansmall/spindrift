// Package connectorruntime owns what a Launcher process needs to host
// Connectors: the backend rows, each row's credential source, the sandboxes it
// loads them into (one per row, since every row holds a credential), and the
// live sessions, closed together. The sandbox is the runtime's own, given at
// construction; a runtime built with none fails every load with
// connectorsandbox.ErrNoConnectorSandbox, so no load falls back to loading
// in-process.
//
// A session is the one Connector a (row, Target) pair keeps alive, whichever
// axis (tracker, Code Forge or read-only forge view) or direct request for the
// Connector asks for it. It owns, for every backend, the
// load, the reload of a Connector that died, the cooldown after repeated load
// failures, the failure note (unless the backend notes its own), and the
// check, on every call, of the capabilities that call's backend requires.
package connectorruntime

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"spindrift.dev/launcher/internal/backend/backendrows"
	"spindrift.dev/launcher/internal/connectorforge"
	"spindrift.dev/launcher/internal/connectorhost"
	"spindrift.dev/launcher/internal/connectorrecord"
	"spindrift.dev/launcher/internal/connectorsandbox"
	"spindrift.dev/launcher/internal/connectortracker"
	"spindrift.dev/launcher/internal/credsource"
	"spindrift.dev/launcher/internal/driver"
	"spindrift.dev/launcher/internal/driver/driverrows"
	"spindrift.dev/launcher/internal/forge"
	"spindrift.dev/launcher/internal/gitexec"
	"spindrift.dev/launcher/internal/retry"
)

// ErrMissingCapabilities is a Connector whose handshake omits a capability its
// backend requires.
var ErrMissingCapabilities = errors.New("Connector lacks required capabilities")

// ErrClosed is a Tracker or Code Forge request on a runtime already closed.
var ErrClosed = errors.New("Connector runtime closed")

// ErrNoRuntime is a tracker or Code Forge built without a Connector runtime.
var ErrNoRuntime = errors.New("tracker or Code Forge built without a Connector runtime")

const (
	maxLoadFailures = 3
	loadRetryAfter  = time.Minute
)

// Runtime is the rows, their credential sources, the sandbox and the live
// sessions, with one Close. A Connector request and core's own git both read a
// row's credential from its source at the moment of use.
type Runtime struct {
	rows backendrows.Set
	// creds is each row's credential source by row name; a row without one has
	// an unset credential, never an environment fallback.
	creds   map[string]credsource.Row
	sandbox connectorsandbox.Loader
	// now is the cooldown's clock, a test seam.
	now func() time.Time

	mu       sync.Mutex
	closed   bool
	sessions map[sessionKey]*session
	// owned are the sandboxes started for rows, by row name.
	owned map[string]connectorsandbox.Sandbox
	// onClose run once, in order, at the end of Close.
	onClose []func() error
	// drivers is the Drivers this runtime offers; UseDriverRows sets it.
	drivers *driver.Set
	// answers is the conditional-read cache every session's Network carries;
	// UseAnswerCache sets it, and nil leaves reads unconditional.
	answers *connectorhost.AnswerCache
}

type sessionKey struct {
	row    string
	target connectortracker.Target
}

// New is a runtime over rows and their credential sources that loads
// Connectors into sandbox; a nil sandbox is none, and every load fails with
// connectorsandbox.ErrNoConnectorSandbox. A sandbox that starts sandboxes of
// its own (connectorsandbox.OwningLoader) hosts each row in one of its own,
// started by the row's first load; any other Loader is shared by every row.
func New(rows backendrows.Set, creds map[string]credsource.Row, sandbox connectorsandbox.Loader) *Runtime {
	return &Runtime{rows: rows, creds: creds, sandbox: sandbox, now: time.Now, sessions: map[sessionKey]*session{}, owned: map[string]connectorsandbox.Sandbox{}}
}

// InProcess is the Box's runtime: no backend rows, no credentials and no
// sandbox, offering the Drivers rows names loaded in-process, first-party
// Connectors only (driverrows.Rows.InProcess). Any load through Load fails with
// connectorsandbox.ErrNoConnectorSandbox.
func InProcess(rows driverrows.Rows) *Runtime {
	r := New(backendrows.Set{}, nil, nil)
	r.drivers = rows.InProcess()
	return r
}

// HasSandbox is whether the runtime was built with a sandbox to load into; a
// nil runtime has none.
func (r *Runtime) HasSandbox() bool { return r != nil && r.sandbox != nil }

// Sandbox is the sandbox the runtime loads into, nil when none. A short-lived
// runtime built for one load shares it.
func (r *Runtime) Sandbox() connectorsandbox.Loader { return r.sandbox }

// SandboxFailure is the sandbox's start failure, which the run reports as its
// own whatever the load site did with the error; nil when none failed or the
// runtime has no sandbox.
func (r *Runtime) SandboxFailure() error {
	if r.sandbox == nil {
		return nil
	}
	return r.sandbox.Err()
}

// Load loads wasm into the runtime's sandbox, or fails with
// connectorsandbox.ErrNoConnectorSandbox when it has none.
func (r *Runtime) Load(ctx context.Context, wasm []byte) (*connectorhost.Connector, error) {
	if r.sandbox == nil {
		return nil, connectorsandbox.ErrNoConnectorSandbox
	}
	return r.sandbox.Load(ctx, wasm)
}

// UseDriverRows makes the runtime's Drivers each row's Driver, a Connector
// Driver loading into the runtime's own shared
// sandbox (for an OwningLoader its own Load, which every Driver Connector
// shares). With no sandbox such a load fails with
// connectorsandbox.ErrNoConnectorSandbox. Call it before the first Drivers.
func (r *Runtime) UseDriverRows(rows driverrows.Rows) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.drivers = rows.Hosted(r.Load)
}

// UseAnswerCache has every session this runtime opens afterwards load its
// Connector with c, so its reads send validators and replay unchanged answers.
// Call it before the first load; the caller saves c.
func (r *Runtime) UseAnswerCache(c *connectorhost.AnswerCache) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.answers = c
}

// Drivers is the Drivers this runtime offers; a nil runtime, or one before
// UseDriverRows, offers an empty Set.
func (r *Runtime) Drivers() *driver.Set {
	if r == nil {
		return driver.NewSet()
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.drivers == nil {
		r.drivers = driver.NewSet()
	}
	return r.drivers
}

// gitUsername is the username core's git presents with a row's token: GitHub
// and Forgejo/Gitea both authenticate on the token as password and ignore it.
const gitUsername = "x-access-token"

// secret is row's secret source; an unset one yields "".
func (r *Runtime) secret(row backendrows.Row) credsource.Source {
	if s := r.creds[row.Name].Secret; s != nil {
		return s
	}
	return credsource.Static("")
}

// getenv answers a row's credential and identity envs from its sources and
// every other name with "", so a Connector request never reads the process
// environment.
func (r *Runtime) getenv(row backendrows.Row) func(string) string {
	cr := r.creds[row.Name]
	return func(env string) string {
		switch {
		case env == row.CredentialEnv && cr.Secret != nil:
			return cr.Secret.Value()
		case env == row.IdentityEnv && cr.Identity != nil:
			return cr.Identity.Value()
		}
		return ""
	}
}

// Credential is the token that row's source holds now; "" when unset.
func (r *Runtime) Credential(row backendrows.Row) string { return r.secret(row).Value() }

// CredentialSet is whether row's source holds a token now.
func (r *Runtime) CredentialSet(row backendrows.Row) bool { return r.Credential(row) != "" }

// GitCredential is core's git credential for row, read from the row's source at
// each use so a rotated token reaches the next git call. An unset token fails
// by name instead of reaching git as an empty password.
func (r *Runtime) GitCredential(row backendrows.Row) gitexec.CredentialSource {
	secret := r.secret(row)
	return func() (gitexec.Credential, error) {
		token := secret.Value()
		if token == "" {
			return gitexec.Credential{}, errors.New(row.CredentialEnv + " is not set")
		}
		return gitexec.Credential{Username: gitUsername, Password: token}, nil
	}
}

// Row is the named backend row; a nil runtime has none.
func (r *Runtime) Row(name string) (backendrows.Row, bool) {
	if r == nil {
		return backendrows.Row{}, false
	}
	return r.rows.Lookup(name)
}

// Rows is every backend row, sorted by name; a nil runtime has none.
func (r *Runtime) Rows() []backendrows.Row {
	if r == nil {
		return nil
	}
	return r.rows.All()
}

// BaseError is why the named row was dropped for an unusable base, nil when it
// was not; see backendrows.Set.BaseError.
func (r *Runtime) BaseError(name string) error {
	if r == nil {
		return nil
	}
	return r.rows.BaseError(name)
}

// OnClose registers f to run at the end of Close, after the sessions and the
// row sandboxes closed, in registration order; its error joins Close's. A
// runtime already closed never runs it.
func (r *Runtime) OnClose(f func() error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.onClose = append(r.onClose, f)
}

// Close closes every session's live Connector, then every sandbox it started
// for a row, then runs the OnClose funcs, and refuses further Trackers and
// Code Forges; a second Close does nothing.
func (r *Runtime) Close() error {
	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		return nil
	}
	r.closed = true
	sessions := r.sessions
	r.sessions = nil
	owned := r.owned
	r.owned = nil
	onClose := r.onClose
	r.onClose = nil
	r.mu.Unlock()
	var errs []error
	for _, s := range sessions {
		errs = append(errs, s.close())
	}
	// After the sessions: a Connector closes through the sandbox that hosts it.
	for _, sb := range owned {
		errs = append(errs, sb.Close(context.Background()))
	}
	for _, f := range onClose {
		errs = append(errs, f())
	}
	return errors.Join(errs...)
}

// SessionSpec names a (row, Target) session and how it loads. Its loading
// fields Record and Options are those of the call that first opened the
// session, whichever axis made it; Requires is checked on every call.
type SessionSpec struct {
	Target connectortracker.Target
	// Requires are the capabilities the backend requires; a call whose
	// Connector lacks one is refused.
	Requires []string
	// Record names the connectorrecord files the failure note goes to; empty
	// means the row's name.
	Record string
	// Options are the host's Client for the load; the runtime supplies the
	// sandbox and the row's credential.
	Options backendrows.Options
	// NotesOperations is a backend that notes each failed operation itself,
	// under its own name, so the session notes only the reload, which the
	// backend cannot see; its load, call and compose failures go unnoted.
	NotesOperations bool
}

// TrackerSpec is what a tracker needs of its backend beyond the row.
type TrackerSpec struct {
	SessionSpec
	Lifecycle connectortracker.Lifecycle
	// Clock paces the retry backoff; the zero value sleeps for real.
	Clock retry.Clock
}

// Tracker is a live tracker for row and spec.Target. Trackers for one
// (row, Target) share its session, so the Connector loads once and a dead one
// reloads before the next call, whichever tracker makes it.
func (r *Runtime) Tracker(row backendrows.Row, spec TrackerSpec) (forge.IssueTracker, error) {
	s, err := r.session(row, spec.SessionSpec)
	if err != nil {
		return nil, err
	}
	c, err := s.liveCovering(spec.Requires)
	if err != nil {
		return nil, err
	}
	it, err := connectortracker.NewCalling(c, s.call, spec.Lifecycle, spec.Target, spec.Clock)
	if err != nil {
		// A refusal or guest error leaves the Connector serving the session's
		// other consumers. Only a dead one (the count interval call can kill it)
		// is dropped; live() then reloads without a reload note, since the
		// failure is recorded below (or by the backend, under NotesOperations).
		if c.Err() != nil {
			s.drop(c)
		}
		s.note("compose the tracker", err)
		return nil, err
	}
	return it, nil
}

// ForgeSpec is what a Code Forge needs of its backend beyond the row. Its
// fields are those of connectorforge.Git but Credential, which the runtime
// reads from the row's source, and Note, which the session supplies:
// it already notes every failed guest call by method.
type ForgeSpec struct {
	SessionSpec
	Plumbing func(cloneURL string, cred gitexec.Credential) forge.CodeForge
	Clock    retry.Clock
	WebBase  string
	Base     string
}

// CodeForge is a live Code Forge for row and spec.Target, sharing the
// (row, Target) session with Trackers: one row serving both axes loads one
// Connector, and a dead one reloads before the next call, whichever axis makes
// it.
func (r *Runtime) CodeForge(row backendrows.Row, spec ForgeSpec) (forge.CodeForge, error) {
	s, err := r.session(row, spec.SessionSpec)
	if err != nil {
		return nil, err
	}
	c, err := s.liveCovering(spec.Requires)
	if err != nil {
		return nil, err
	}
	// Dialect is tracker-only: the forge axis keys on API and Repo.
	target := connectorforge.Target{API: spec.Target.API, Repo: spec.Target.Repo}
	git := connectorforge.Git{Credential: gitexec.TokenCredential(gitUsername, r.secret(row)), Plumbing: spec.Plumbing, Clock: spec.Clock, WebBase: spec.WebBase, Base: spec.Base}
	cf, _, err := connectorforge.ComposeCalling(c, s.call, s, target, git)
	if err != nil {
		// Compose reads the loaded manifest and host configuration and makes no
		// guest call, so a failure never means a dead Connector, and this one
		// may be serving the tracker too: do not drop it.
		s.note("compose the Code Forge", err)
		return nil, err
	}
	return cf, nil
}

// ForgeReader is a read-only Code Forge view of row and spec.Target for a host
// that reads through the Connector alone (connectorforge.NewReader). It shares
// the (row, Target) session with Trackers and Code Forges, so it survives a
// reload.
func (r *Runtime) ForgeReader(row backendrows.Row, spec SessionSpec, webHost string) (forge.CodeForge, error) {
	s, err := r.session(row, spec)
	if err != nil {
		return nil, err
	}
	c, err := s.liveCovering(spec.Requires)
	if err != nil {
		return nil, err
	}
	target := connectorforge.Target{API: spec.Target.API, Repo: spec.Target.Repo}
	cf, err := connectorforge.NewReaderCalling(c, s.call, s, target, webHost)
	if err != nil {
		// As with the Code Forge's compose, building makes no guest call and
		// this Connector may be serving the tracker too: do not drop it.
		s.note("compose the Code Forge reader", err)
		return nil, err
	}
	return cf, nil
}

// Connector is the (row, Target) session's live Connector, loaded or reloaded
// as needed. Do not hold it across operations: a dead one is replaced on the
// next request.
func (r *Runtime) Connector(row backendrows.Row, spec SessionSpec) (*connectorhost.Connector, error) {
	s, err := r.session(row, spec)
	if err != nil {
		return nil, err
	}
	c, err := s.liveCovering(spec.Requires)
	if err != nil {
		return nil, err
	}
	return c, nil
}

func (r *Runtime) session(row backendrows.Row, spec SessionSpec) (*session, error) {
	key := sessionKey{row.Name, spec.Target}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return nil, ErrClosed
	}
	s, ok := r.sessions[key]
	if !ok {
		s = &session{rt: r, row: row, requires: spec.Requires, record: cmp.Or(spec.Record, row.Name), opts: spec.Options, backendNotes: spec.NotesOperations}
		s.opts.Getenv = r.getenv(row)
		s.opts.Answers = r.answers
		r.sessions[key] = s
	}
	return s, nil
}

// session keeps one Connector alive. After maxLoadFailures failed loads in a
// row a Connector that cannot load is retried at most once per loadRetryAfter,
// so a broken module is not recompiled on every call.
type session struct {
	rt       *Runtime
	row      backendrows.Row
	requires []string
	record   string
	opts     backendrows.Options
	// backendNotes is SessionSpec.NotesOperations.
	backendNotes bool

	mu  sync.Mutex
	cur *connectorhost.Connector
	// failures counts consecutive failed loads; lastErr and lastFail describe
	// the latest.
	failures int
	lastErr  error
	lastFail time.Time
}

// live is the session's usable Connector, loaded or reloaded as needed.
func (s *session) live() (*connectorhost.Connector, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.cur != nil {
		dead := s.cur.Err()
		if dead == nil {
			return s.cur, nil
		}
		// Forgotten here so a failed load is not noted as a reload on every retry.
		s.cur = nil
		_ = connectorrecord.Note(s.record, "reload the Connector", dead)
	}
	if s.failures >= maxLoadFailures && s.rt.now().Sub(s.lastFail) < loadRetryAfter {
		return nil, fmt.Errorf("connector load failed %d times in a row; next retry allowed %s after the last failure: %w", s.failures, loadRetryAfter, s.lastErr)
	}
	c, err := s.load()
	if err != nil {
		s.failures, s.lastErr, s.lastFail = s.failures+1, err, s.rt.now()
		return nil, err
	}
	s.failures, s.lastErr = 0, nil
	s.cur = c
	return c, nil
}

// liveCovering is live, refusing a Connector that lacks one of requires. A load
// failure is noted as a load, a refusal under the capability check. A refused
// Connector stays open: the call that opened the session may still need it.
func (s *session) liveCovering(requires []string) (*connectorhost.Connector, error) {
	c, err := s.live()
	if err != nil {
		s.note("load the Connector", err)
		return nil, err
	}
	if err := s.covers(c, requires); err != nil {
		s.note("check the Connector capabilities", err)
		return nil, err
	}
	return c, nil
}

// covers is nil when c advertises every capability in requires.
func (s *session) covers(c *connectorhost.Connector, requires []string) error {
	if absent := missing(requires, c.Capabilities); len(absent) > 0 {
		return fmt.Errorf("%s %w: %s", s.record, ErrMissingCapabilities, strings.Join(absent, ", "))
	}
	return nil
}

// sandboxFor is where the named row loads: its own sandbox when the loader
// starts them, else the loader itself; ErrNoConnectorSandbox when the runtime
// has none.
func (r *Runtime) sandboxFor(name string) (connectorsandbox.Loader, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return nil, ErrClosed
	}
	l := r.sandbox
	if l == nil {
		return nil, connectorsandbox.ErrNoConnectorSandbox
	}
	ss, ok := l.(connectorsandbox.OwningLoader)
	if !ok {
		return l, nil
	}
	sb, ok := r.owned[name]
	if !ok {
		sb = ss.Own(name)
		r.owned[name] = sb
	}
	return sb, nil
}

func (s *session) load() (*connectorhost.Connector, error) {
	opts := s.opts
	var err error
	if opts.Sandbox, err = s.rt.sandboxFor(s.row.Name); err != nil {
		return nil, err
	}
	c, err := backendrows.Load(context.Background(), s.row, opts)
	if err != nil {
		return nil, err
	}
	if err := s.covers(c, s.requires); err != nil {
		_ = c.Close(context.Background())
		return nil, err
	}
	return c, nil
}

func missing(required, have []string) []string {
	var out []string
	for _, c := range required {
		if !slices.Contains(have, c) {
			out = append(out, c)
		}
	}
	return out
}

// note records a failed operation unless the backend notes its own.
func (s *session) note(op string, err error) {
	if !s.backendNotes {
		_ = connectorrecord.Note(s.record, op, err)
	}
}

// call passes every failure the Connector causes to the failure note, by
// method (unless the backend notes its own, SessionSpec.NotesOperations): a
// failed reload, a refused retry, or a failed call. Errors core
// raises itself, such as a refused lifecycle transition, never reach it.
func (s *session) call(ctx context.Context, method string, params, result any) error {
	err := s.callOnce(ctx, method, params, result)
	if err != nil {
		s.note(method, err)
	}
	return err
}

func (s *session) callOnce(ctx context.Context, method string, params, result any) error {
	c, err := s.live()
	if err != nil {
		return err
	}
	return c.Call(ctx, method, params, result)
}

// AuditRefusal records a refusal core made itself in the live Connector's
// audit log, so after a reload it lands in the guest now serving. With no live
// Connector the refusal stays in the returned chain.
func (s *session) AuditRefusal(method string, refusal error) error {
	c, err := s.live()
	if err != nil {
		return errors.Join(refusal, err)
	}
	return c.AuditRefusal(method, refusal)
}

// drop closes c, a Connector the caller cannot use, unless the session has
// already moved on to another.
func (s *session) drop(c *connectorhost.Connector) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.cur == c {
		s.cur = nil
		_ = c.Close(context.Background())
	}
}

func (s *session) close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.cur == nil {
		return nil
	}
	return s.cur.Close(context.Background())
}
