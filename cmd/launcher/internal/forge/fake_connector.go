package forge

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"

	"spindrift.dev/launcher/internal/connectorhost"
	"spindrift.dev/launcher/internal/fixturebuild"
)

// The Fake crosses a real network Connector (ADR 0073, point 7): every read and
// write is a "fetch" through the Connector host, which checks it against the
// fixture Route table, attaches the credential, and sends it to a scripted
// backend that serves the Fake's own state, so a read observes every write.
// RelayBundle alone stays native: a bundle relay is git in core, not a forge
// HTTP primitive.

const (
	fakeHost  = "fake.invalid"
	fakeToken = "fake-connector-token"
)

// The read paths, one per Route. Every read names one of these, so a call
// cannot drift from the table below; reads answering from the same state share
// one (PathChecks, pathPRsForBranch, pathListIssues), so its audit entry does
// not tell them apart, except where a read adds a query to its path (the kind*
// consts below): CountReads keys on it.
const (
	pathListIssues       = "/tracker/listIssues"
	pathIssue            = "/tracker/issue"
	pathLabeledIssues    = "/tracker/labeledIssues"
	pathForeignIssue     = "/tracker/foreignIssue"
	pathPullRequest      = "/tracker/pullRequest"
	pathComments         = "/tracker/comments"
	pathNativeDeps       = "/tracker/nativeDeps"
	pathLabels           = "/tracker/labels"
	pathBlocks           = "/tracker/blocks"
	pathSubIssues        = "/tracker/subIssues"
	pathAllIssues        = "/tracker/allIssues"
	pathTrackerProbe     = "/tracker/probe"
	pathPriorClaim       = "/tracker/priorClaim"
	pathPRsForBranch     = "/forge/prsForBranch"
	pathPR               = "/forge/pr"
	PathChecks           = "/forge/checks"
	pathBranch           = "/forge/branch"
	pathBranchProtected  = "/forge/branchProtected"
	pathForgeProbe       = "/forge/probe"
	pathLandingRef       = "/forge/landingRef"
	pathIntegrationTip   = "/forge/integrationTip"
	pathLandingContained = "/forge/landingContained"
	pathCommitSubjects   = "/forge/commitSubjects"
	pathMergeable        = "/forge/mergeable"
	pathNeedsUpdate      = "/forge/needsUpdate"
	pathDraft            = "/forge/draft"
	pathFiles            = "/forge/files"
	pathHeadSHA          = "/forge/headSHA"
	pathMergeCommit      = "/forge/mergeCommit"
	pathAutoMerge        = "/forge/autoMerge"
	pathReviewThreads    = "/forge/reviewThreads"
	pathSecurityAlerts   = "/forge/securityAlerts"
)

// The read kinds that add a query to their path, so CountReads counts them
// apart from the other reads on the same Route.
const (
	kindCountReady      = pathListIssues + "?count=ready"
	kindSearchIssues    = pathListIssues + "?search=1"
	kindMatchesRoute    = pathIssue + "?for=route"
	kindOpenPRForBranch = pathPRsForBranch + "?open=1"
)

// kindListIssues is ListIssues's read of state.
func kindListIssues(state DispatchState) string {
	return pathListIssues + "?state=" + state.String()
}

// The write paths. A write has its own Route, so a read and a write on one path
// (pathDraft, pathAutoMerge) are distinct; fakeWriteRoutes lists each method.
const (
	pathMerge        = "/forge/merge"
	pathRebase       = "/forge/rebase"
	pathPRComment    = "/forge/prComment"
	pathThreadReply  = "/forge/threadReply"
	pathOpenPR       = "/forge/openPR"
	pathDeleteBranch = "/forge/deleteBranch"
	pathComment      = "/tracker/comment"
	pathTransition   = "/tracker/transition"
	pathEditLabels   = "/tracker/editLabels"
	pathFileIssue    = "/tracker/fileIssue"
	pathClose        = "/tracker/close"
)

// fakeWriteRoutes are the Routes the Fake's forge and tracker writes cross,
// mirroring the Connector protocol's forge and tracker axes, except that
// RecordLanding and RecordLandingPass borrow the comment Route and
// FlagAbandoned the editLabels Route. The rebase Route is fixture-only (a
// composed forge rebases in core's git); the Fake keeps Rebase crossing so
// its calls stay audited.
var fakeWriteRoutes = []struct{ method, path string }{
	{http.MethodPost, pathMerge},
	{http.MethodPost, pathRebase},
	{http.MethodPost, pathAutoMerge},
	{http.MethodPatch, pathDraft},
	{http.MethodPost, pathPRComment},
	{http.MethodPost, pathThreadReply},
	{http.MethodPost, pathOpenPR},
	{http.MethodDelete, pathDeleteBranch},
	{http.MethodPost, pathComment},
	{http.MethodPost, pathTransition},
	{http.MethodPost, pathEditLabels},
	{http.MethodPost, pathLabels},
	{http.MethodPost, pathFileIssue},
	{http.MethodPost, pathClose},
}

// fakeRoutes is the fixture Route table: one exact method and path per Route (a
// path is a subtree root, ADR 0047), so a misspelt path is refused.
var fakeRoutes = func() []connectorhost.Route {
	var rs []connectorhost.Route
	for _, p := range []string{
		pathListIssues, pathIssue, pathLabeledIssues, pathForeignIssue, pathPullRequest, pathComments, pathNativeDeps, pathLabels,
		pathBlocks, pathSubIssues, pathAllIssues, pathTrackerProbe, pathPriorClaim,
		pathPRsForBranch, pathPR, PathChecks, pathBranch, pathBranchProtected,
		pathForgeProbe, pathLandingRef, pathIntegrationTip, pathLandingContained,
		pathCommitSubjects, pathMergeable, pathNeedsUpdate, pathDraft, pathFiles,
		pathHeadSHA, pathMergeCommit, pathAutoMerge, pathReviewThreads, pathSecurityAlerts,
	} {
		rs = append(rs, connectorhost.Route{Method: http.MethodGet, Host: fakeHost, Path: p})
	}
	for _, w := range fakeWriteRoutes {
		rs = append(rs, connectorhost.Route{Method: w.method, Host: fakeHost, Path: w.path})
	}
	return rs
}()

// popErr is the scripted-error rule shared by the Fake's reads and writes: a
// non-empty queue is consumed one entry per call and wins over fallback, and a
// nil entry means "no error this call".
func popErr(q *[]error, fallback error) error {
	if len(*q) == 0 {
		return fallback
	}
	err := (*q)[0]
	*q = (*q)[1:]
	return err
}

// probe is the Probe read shared by Fake, IssueTrackerFake and CodeForgeFake.
func (c *core) probe(path string) (string, error) {
	var repo string
	err := c.read(path, &repo, func() (any, error) {
		c.mu.Lock()
		defer c.mu.Unlock()
		if c.ProbeErr != nil {
			return nil, c.ProbeErr
		}
		return c.ProbeRepo, nil
	})
	return repo, err
}

// pendingCall is one call in flight: the closure the backend runs against the
// Fake's state, and what came back through the Connector.
type pendingCall struct {
	serve func() (any, error)
	// err is the serve error, kept here because a Go error loses its identity
	// crossing the wasm boundary (a Connector failure wraps ErrCall).
	err   error
	audit connectorhost.AuditEntry
	// audited is set when the host audited the call.
	audited bool
}

var (
	pending    sync.Map // uint64 call id -> *pendingCall
	nextCallID atomic.Uint64
)

// observers are the test hooks watching a Fake's reads, keyed by its core. They
// live outside core because TestCoreFieldShape pins core's fields.
var observers sync.Map // *core -> func(connectorhost.AuditEntry)

// CountReads counts, per read kind, every GET f sends through the Connector
// until stop is called; snapshot returns a copy of the counts. A kind is the
// audited path plus any query other than the call id, so reads that share a
// Route but differ in a query (the kind* consts) count apart. It counts at the
// crossing, whichever caller made it. An observer already watching f keeps
// seeing every crossing, and stop puts it back, so nested watches stop in
// reverse order.
func (f *Fake) CountReads() (snapshot func() map[string]int, stop func()) {
	var mu sync.Mutex
	counts := map[string]int{}
	stop = f.core.observe(func(e connectorhost.AuditEntry) {
		if e.Method != http.MethodGet {
			return
		}
		q, _ := url.ParseQuery(e.Query)
		q.Del("call")
		kind := e.Path
		if len(q) > 0 {
			kind += "?" + q.Encode()
		}
		mu.Lock()
		defer mu.Unlock()
		counts[kind]++
	})
	snapshot = func() map[string]int {
		mu.Lock()
		defer mu.Unlock()
		return maps.Clone(counts)
	}
	return snapshot, stop
}

// observe adds fn to the observers of c's crossings, after any already
// watching, and returns the stop that restores them.
func (c *core) observe(fn func(connectorhost.AuditEntry)) (stop func()) {
	prev, had := observers.Load(c)
	observers.Store(c, func(e connectorhost.AuditEntry) {
		if had {
			prev.(func(connectorhost.AuditEntry))(e)
		}
		fn(e)
	})
	return func() {
		if had {
			observers.Store(c, prev)
		} else {
			observers.Delete(c)
		}
	}
}

// fakeBackend is the scripted backend. It answers 401 without the host-attached
// credential, so a read that skipped Authorize cannot succeed.
var fakeBackend = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("Authorization") != "Bearer "+fakeToken {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	id, err := strconv.ParseUint(r.URL.Query().Get("call"), 10, 64)
	v, ok := pending.Load(id)
	if err != nil || !ok {
		http.Error(w, "unknown call", http.StatusNotFound)
		return
	}
	p := v.(*pendingCall)
	val, err := runServe(p.serve)
	var body []byte
	if err == nil {
		body, err = json.Marshal(val)
	}
	if err != nil {
		p.err = err
		http.Error(w, "scripted error", http.StatusInternalServerError)
		return
	}
	_, _ = w.Write(body)
})

// runServe turns a panic in serve into the call's error, so a bug in a Fake's
// scripted state fails that call instead of killing the shared Connector.
func runServe(serve func() (any, error)) (val any, err error) {
	defer func() {
		if r := recover(); r != nil {
			val, err = nil, fmt.Errorf("fake backend panic: %v", r)
		}
	}()
	return serve()
}

// inProcess serves the backend without a socket.
type inProcess struct{}

func (inProcess) RoundTrip(r *http.Request) (*http.Response, error) {
	w := &bufferedResponse{header: http.Header{}, code: http.StatusOK}
	fakeBackend.ServeHTTP(w, r)
	return &http.Response{
		Status:        fmt.Sprintf("%d %s", w.code, http.StatusText(w.code)),
		StatusCode:    w.code,
		Proto:         "HTTP/1.1",
		ProtoMajor:    1,
		ProtoMinor:    1,
		Header:        w.header,
		Body:          io.NopCloser(&w.body),
		ContentLength: int64(w.body.Len()),
		Request:       r,
	}, nil
}

// bufferedResponse is the minimal http.ResponseWriter inProcess needs.
type bufferedResponse struct {
	header http.Header
	code   int
	body   bytes.Buffer
}

func (w *bufferedResponse) Header() http.Header         { return w.header }
func (w *bufferedResponse) WriteHeader(code int)        { w.code = code }
func (w *bufferedResponse) Write(b []byte) (int, error) { return w.body.Write(b) }

// auditSink attaches each audit line to the pending read its query names.
type auditSink struct{}

func (auditSink) Write(line []byte) (int, error) {
	var e connectorhost.AuditEntry
	if err := json.Unmarshal(bytes.TrimSpace(line), &e); err != nil {
		return 0, err
	}
	q, err := url.ParseQuery(e.Query)
	if err != nil {
		return 0, err
	}
	if id, err := strconv.ParseUint(q.Get("call"), 10, 64); err == nil {
		if v, ok := pending.Load(id); ok {
			p := v.(*pendingCall)
			p.audit, p.audited = e, true
		}
	}
	return len(line), nil
}

var (
	seamMu   sync.Mutex
	seamConn *connectorhost.Connector
	// fakeLoad loads the seam Connector, under seamMu; a test swaps it so a reload
	// after a retired Connector keeps the engine under test.
	fakeLoad = loadInProcess
)

// seam is the one Connector shared by every Fake in the test binary. It panics
// when the Connector cannot load: no core test may skip the seam (ADR 0067).
// A failed call closes a Connector for good, so read retires it and the next
// read loads a fresh one, lest one bad read fail every later test.
func seam() *connectorhost.Connector {
	seamMu.Lock()
	defer seamMu.Unlock()
	if seamConn == nil {
		c, err := loadFakeConnectorVia(fakeLoad)
		if err != nil {
			panic(fmt.Sprintf("forge: fake Connector: %v", err))
		}
		seamConn = c
	}
	return seamConn
}

// retireSeam drops c unless another read already replaced it.
func retireSeam(c *connectorhost.Connector) {
	seamMu.Lock()
	defer seamMu.Unlock()
	if seamConn == c {
		seamConn = nil
	}
}

func loadInProcess(wasm []byte, n connectorhost.Network) (*connectorhost.Connector, error) {
	return connectorhost.LoadNetworkCompiled(context.Background(), wasm, n, fixturebuild.WazeroCacheDir())
}

// loadFakeConnectorVia loads the fake Connector through load, the one point
// that picks the engine: in-process by default, a child host for a test.
func loadFakeConnectorVia(load func(wasm []byte, n connectorhost.Network) (*connectorhost.Connector, error)) (*connectorhost.Connector, error) {
	dir, err := fixturebuild.ConnectorDir()
	if err != nil {
		return nil, err
	}
	wasm, err := os.ReadFile(filepath.Join(dir, "network.wasm"))
	if err != nil {
		return nil, err
	}
	return load(wasm, connectorhost.Network{
		Name:   "fake",
		Routes: fakeRoutes,
		Authorize: func(r *http.Request) error {
			r.Header.Set("Authorization", "Bearer "+fakeToken)
			return nil
		},
		Client: &http.Client{Transport: inProcess{}},
		Audit:  connectorhost.NewAuditLog(auditSink{}),
	})
}

// read sends one GET for target through the Connector; see call.
func (c *core) read(target string, out any, serve func() (any, error)) error {
	return c.call(http.MethodGet, target, out, serve)
}

// call sends one method request for target (a path, plus a query for a kind*
// read) through the Connector, runs serve in the backend, and decodes the answer
// into out (nil for a write with no result). serve takes the Fake's lock itself,
// so the caller must not hold it. The call fails unless the host audited it as
// sent on a declared Route.
func (c *core) call(method, target string, out any, serve func() (any, error)) error {
	id := nextCallID.Add(1)
	p := &pendingCall{serve: serve}
	pending.Store(id, p)
	defer pending.Delete(id)

	var got struct {
		Status int    `json:"status"`
		Body   string `json:"body"`
	}
	sep := "?"
	if strings.Contains(target, "?") {
		sep = "&"
	}
	params := map[string]string{
		"url":    "https://" + fakeHost + target + sep + "call=" + strconv.FormatUint(id, 10),
		"method": method,
	}
	conn := seam()
	if err := conn.Call(context.Background(), "fetch", params, &got); err != nil {
		if conn.Err() != nil || errors.Is(err, connectorhost.ErrUnusable) {
			retireSeam(conn)
		}
		return fmt.Errorf("fake connector %s %s: %w", method, target, err)
	}
	if !p.audited || p.audit.Decision != connectorhost.DecisionSent || p.audit.Route == "" {
		return fmt.Errorf("fake connector %s %s: not sent on a declared route: %+v", method, target, p.audit)
	}
	if o, ok := observers.Load(c); ok {
		o.(func(connectorhost.AuditEntry))(p.audit)
	}
	if p.err != nil {
		return p.err
	}
	if got.Status != http.StatusOK {
		return fmt.Errorf("fake connector %s %s: status %d: %s", method, target, got.Status, strings.TrimSpace(got.Body))
	}
	if out == nil {
		return nil
	}
	return json.Unmarshal([]byte(got.Body), out)
}

// SwapFakeLoader loads the Fake's Connector through load instead of in-process,
// for a test that runs the contracts over another engine. The returned restore
// closes that Connector and puts the previous loader back. load serves every
// reload too, since a failed call retires the Connector. The seam is
// package-global, so no two swaps may overlap.
func SwapFakeLoader(load func(wasm []byte, n connectorhost.Network) (*connectorhost.Connector, error)) (restore func(), err error) {
	c, err := loadFakeConnectorVia(load)
	if err != nil {
		return nil, err
	}
	seamMu.Lock()
	savedConn, savedLoad := seamConn, fakeLoad
	seamConn, fakeLoad = c, load
	seamMu.Unlock()
	return func() {
		seamMu.Lock()
		cur := seamConn
		seamConn, fakeLoad = savedConn, savedLoad
		seamMu.Unlock()
		if cur != nil {
			_ = cur.Close(context.Background())
		}
	}, nil
}
