package forge

import (
	"net/http"
	"net/url"
	"path"
)

// HostMediationFake holds every field the optional BundleRelay, DraftPRCreator,
// HostPostedIssueFiler, LandingRef, LandingRepair, and LandingContainmentQuery
// interfaces read or write. Its backing methods stay unexported so a bare *Fake
// used as a CodeForge or IssueTracker cannot satisfy those gated interfaces by
// accident; only the wrappers AsLocal, AsGithub, AsIssueFiler, and
// AsLocalIssueFiler return reach them, through promotion.
type HostMediationFake struct {
	*core

	// RelayBundleErrs, if non-empty, scripts the first len(RelayBundleErrs)
	// RelayBundle calls one error each (nil succeeds); later calls fall back to
	// RelayBundleErr. It lets a test fail a relay N times then succeed.
	RelayBundleErrs []error
	// RelayBundleErr, if non-nil, fails every RelayBundle call, scripting
	// CODE_FORGE=local's missing or malformed bundle failure (ADR 0033).
	// Only AsLocal() and AsGithub() reach it.
	RelayBundleErr   error
	RelayBundleCalls []RelayBundleCall

	// CreateDraftPRURL is the URL a successful CreateDraftPR returns (issue
	// #1919). Only AsGithub() reaches it.
	CreateDraftPRURL string
	CreateDraftPRErr error
	// CreateDraftPRErrs, if non-empty, scripts the first len(CreateDraftPRErrs)
	// CreateDraftPR calls one error each (nil succeeds); later calls fall back
	// to CreateDraftPRErr. It lets a test fail a create N times then succeed.
	// A nil entry succeeds at once with CreateDraftPRURL, bypassing
	// CreateDraftPRAdoptHead, so the two knobs do not compose.
	CreateDraftPRErrs []error
	// CreateDraftPRAdoptHead, if non-empty, is the head a CreateDraftPR call
	// adopts rather than failing (issue #2407 slice 3), returning
	// CreateDraftPRAdoptedURL with no error. Checked before
	// CreateDraftPRErr, because the real adapters only adopt a branch's
	// existing open PR after the create call itself fails with a 409.
	CreateDraftPRAdoptHead  string
	CreateDraftPRAdoptedURL string
	CreateDraftPRCalls      []CreateDraftPRCall

	// CommitSubjectsResult scripts the subjects settle's PR-intent fallback
	// (issue #2447) rebuilds a draft PR's title and body from. Only
	// AsGithub() reaches it.
	CommitSubjectsResult []string
	CommitSubjectsErr    error
	CommitSubjectsCalls  []CommitSubjectsCall

	// PostIssueURL is the URL a successful PostIssue returns (issue #2018).
	// Only AsIssueFiler() and AsLocalIssueFiler() reach it.
	PostIssueURL   string
	PostIssueErr   error
	PostIssueCalls []PostIssueCall
	// PostIssueErrForTitle fails only the PostIssue call whose title is a key
	// here, checked before the blanket PostIssueErr, so one intent among
	// several can fail while its siblings succeed (issue #3875).
	PostIssueErrForTitle map[string]error
	// PostIssueURLForTitle overrides PostIssueURL for the PostIssue call
	// whose title is a key here, checked after the error fields: a sweep
	// filing several findings needs each its own URL to tell which one a
	// Ledger's Patched/Promoted entry names (issue #4074).
	PostIssueURLForTitle map[string]string
	LandingRefValue      string
	LandingRefErr        error
	LandingRefCallCount  int

	// landingContainedResults scripts LandingContained per (landing, parent)
	// pair. Only AsLocal() reaches it.
	landingContainedResults map[landingParentKey]landingContainedResult
	LandingContainedCalls   []LandingContainedCall

	// integrationTipResults scripts IntegrationTip's success result per
	// parent. Only AsLocal() reaches it.
	integrationTipResults map[string]string
	IntegrationTipErr     error
	IntegrationTipCalls   []string
}

// RelayBundleCall records a single RelayBundle invocation.
type RelayBundleCall struct {
	OutboxDir, Ref string
}

// CreateDraftPRCall records a single CreateDraftPR invocation.
type CreateDraftPRCall struct {
	Title, Body, Base, Head string
}

// CommitSubjectsCall records a single CommitSubjects invocation.
type CommitSubjectsCall struct {
	OutboxDir, Base, Ref string
}

// PostIssueCall records a single PostIssue invocation.
type PostIssueCall struct {
	Title, Body string
	Labels      []string
}

// relayBundle backs the optional BundleRelay interface (ADR 0033).
func (hm *HostMediationFake) relayBundle(outboxDir, ref string) error {
	hm.Fire("RelayBundle")
	hm.mu.Lock()
	hm.RelayBundleCalls = append(hm.RelayBundleCalls, RelayBundleCall{OutboxDir: outboxDir, Ref: ref})
	err := hm.RelayBundleErr
	if len(hm.RelayBundleErrs) > 0 {
		err = hm.RelayBundleErrs[0]
		hm.RelayBundleErrs = hm.RelayBundleErrs[1:]
	}
	hm.mu.Unlock()
	return err
}

// openPRResult is what the backend answers an openPR write with.
type openPRResult struct {
	URL     string
	Created bool
}

// createDraftPR backs the optional DraftPRCreator interface (issue #1919).
func (hm *HostMediationFake) createDraftPR(title, body, base, head string) (string, bool, error) {
	hm.Fire("CreateDraftPR")
	var out openPRResult
	err := hm.call(http.MethodPost, pathOpenPR, &out, func() (any, error) {
		hm.mu.Lock()
		defer hm.mu.Unlock()
		hm.CreateDraftPRCalls = append(hm.CreateDraftPRCalls, CreateDraftPRCall{Title: title, Body: body, Base: base, Head: head})
		if q := hm.CreateDraftPRErrs; len(q) > 0 {
			// A queued nil is a scripted success that skips the adopt-head path.
			hm.CreateDraftPRErrs = q[1:]
			if err := q[0]; err != nil {
				return nil, err
			}
			return openPRResult{hm.CreateDraftPRURL, true}, nil
		}
		if hm.CreateDraftPRAdoptHead != "" && head == hm.CreateDraftPRAdoptHead {
			return openPRResult{hm.CreateDraftPRAdoptedURL, false}, nil
		}
		if hm.CreateDraftPRErr != nil {
			return nil, hm.CreateDraftPRErr
		}
		return openPRResult{hm.CreateDraftPRURL, true}, nil
	})
	return out.URL, out.Created, err
}

// commitSubjects backs the optional BundleCommitSubjects interface (issue #2447).
func (hm *HostMediationFake) commitSubjects(outboxDir, base, ref string) ([]string, error) {
	var out []string
	err := hm.read(pathCommitSubjects, &out, func() (any, error) {
		hm.mu.Lock()
		defer hm.mu.Unlock()
		hm.CommitSubjectsCalls = append(hm.CommitSubjectsCalls, CommitSubjectsCall{OutboxDir: outboxDir, Base: base, Ref: ref})
		if hm.CommitSubjectsErr != nil {
			return nil, hm.CommitSubjectsErr
		}
		return hm.CommitSubjectsResult, nil
	})
	return out, err
}

// landingRef backs the optional LandingRef interface (ADR 0033).
func (hm *HostMediationFake) landingRef() (string, error) {
	var out string
	err := hm.read(pathLandingRef, &out, func() (any, error) {
		hm.mu.Lock()
		defer hm.mu.Unlock()
		hm.LandingRefCallCount++
		if hm.LandingRefErr != nil {
			return nil, hm.LandingRefErr
		}
		return hm.LandingRefValue, nil
	})
	return out, err
}

type landingParentKey struct{ landing, parent string }

type landingContainedResult struct {
	contained bool
	err       error
}

// LandingContainedCall records a single LandingContained invocation.
type LandingContainedCall struct {
	Landing, Parent string
}

// SetLandingContained scripts LandingContained's result for landing's stored
// string form paired with scope's parent. Pass an error only for a genuine
// failure; a malformed landing or a conflicting or unlanded merge is scripted
// as contained=false, err=nil.
func (hm *HostMediationFake) SetLandingContained(landing, parent string, contained bool, err error) {
	hm.mu.Lock()
	defer hm.mu.Unlock()
	if hm.landingContainedResults == nil {
		hm.landingContainedResults = map[landingParentKey]landingContainedResult{}
	}
	hm.landingContainedResults[landingParentKey{landing, parent}] = landingContainedResult{contained: contained, err: err}
}

// landingContained backs the optional LandingContainmentQuery interface (ADR
// 0029, ADR 0033, issue #1809, issue #2129, issue #2151). An unscripted pair
// defaults to contained=false, nil, the same posture as a malformed or
// not-yet-merged landing in production.
func (hm *HostMediationFake) landingContained(landing Landing, scope SeedScope) (bool, error) {
	var out bool
	err := hm.read(pathLandingContained, &out, func() (any, error) {
		hm.mu.Lock()
		defer hm.mu.Unlock()
		key := landingParentKey{landing.String(), scope.Parent()}
		hm.LandingContainedCalls = append(hm.LandingContainedCalls, LandingContainedCall{Landing: key.landing, Parent: key.parent})
		res := hm.landingContainedResults[key]
		if res.err != nil {
			return nil, res.err
		}
		return res.contained, nil
	})
	return out, err
}

// SetIntegrationTip scripts the "<branch>@<sha>" reference IntegrationTip
// returns for parent. IntegrationTipErr still overrides it on every call, the
// same precedence LandingRefErr has over LandingRefValue.
func (hm *HostMediationFake) SetIntegrationTip(parent, ref string) {
	hm.mu.Lock()
	defer hm.mu.Unlock()
	if hm.integrationTipResults == nil {
		hm.integrationTipResults = map[string]string{}
	}
	hm.integrationTipResults[parent] = ref
}

// integrationTip backs the optional LandingRepair interface (ADR 0029, ADR
// 0033, issue #1809).
func (hm *HostMediationFake) integrationTip(parent string) (string, error) {
	var out string
	err := hm.read(pathIntegrationTip, &out, func() (any, error) {
		hm.mu.Lock()
		defer hm.mu.Unlock()
		hm.IntegrationTipCalls = append(hm.IntegrationTipCalls, parent)
		if hm.IntegrationTipErr != nil {
			return nil, hm.IntegrationTipErr
		}
		return hm.integrationTipResults[parent], nil
	})
	return out, err
}

// postIssue backs the optional HostPostedIssueFiler interface (issue #2018).
// refuse, when set, runs under core.mu, the lock HostMediationFake and
// IssueTrackerFake share and missingLabels requires, after the call is
// recorded; its error is the backend refusing the filing.
func (hm *HostMediationFake) postIssue(title, body string, labels []string, refuse func() error) (IssueRef, error) {
	var out string
	err := hm.call(http.MethodPost, pathFileIssue, &out, func() (any, error) {
		hm.mu.Lock()
		defer hm.mu.Unlock()
		hm.PostIssueCalls = append(hm.PostIssueCalls, PostIssueCall{Title: title, Body: body, Labels: labels})
		if refuse != nil {
			if err := refuse(); err != nil {
				return nil, err
			}
		}
		if err, ok := hm.PostIssueErrForTitle[title]; ok {
			return nil, err
		}
		if hm.PostIssueErr != nil {
			return nil, hm.PostIssueErr
		}
		if url, ok := hm.PostIssueURLForTitle[title]; ok {
			return url, nil
		}
		return hm.PostIssueURL, nil
	})
	return fakeIssueRef(out), err
}

// fakeIssueRef reads the ID the way connectortracker does, as the last path
// segment of an https URL, because the fake bypasses that URL check. A URL with
// no host, such as "" or "local:slug", has no ID.
func fakeIssueRef(raw string) IssueRef {
	ref := IssueRef{URL: raw}
	if u, err := url.Parse(raw); err == nil && u.Scheme == "https" && u.Host != "" {
		ref.ID = path.Base(u.Path)
	}
	return ref
}
