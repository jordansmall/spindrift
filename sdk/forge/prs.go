package forge

import (
	"encoding/json"

	"spindrift.dev/sdk/connector"
)

// NewPR is the pull request a Connector opens. Base is the branch it merges
// into and Head the branch it merges from.
type NewPR struct {
	Title string `json:"title"`
	Body  string `json:"body"`
	Base  string `json:"base"`
	Head  string `json:"head"`
	Draft bool   `json:"draft"`
}

// PRs is everything a Connector-backed Code Forge needs of the forge itself
// for pull requests; core derives the rest. Reading a PR stays on Reader.
type PRs struct {
	// Open is optional and declares CapDraftPRs. It opens a pull request and
	// returns it. Core only ever opens drafts through it (Draft is always
	// true), and a Connector that sets it lets the host push a branch it built
	// itself and open the PR for it.
	Open func(t Target, p NewPR) (PR, error)

	// Behind returns how many commits the PR's base has that its head lacks.
	Behind func(t Target, number string) (int, error)

	// Files returns every path the PR changes.
	Files func(t Target, number string) ([]string, error)

	// SetDraft marks the PR as a draft or ready for review.
	SetDraft func(t Target, number string, draft bool) error

	// Comment posts body on the PR.
	Comment func(t Target, number, body string) error

	// Merge merges the PR now.
	Merge func(t Target, number string) error

	// AutoMergeAllowed and EnqueueAutoMerge are optional and set together;
	// they declare CapAutoMerge. AutoMergeAllowed reports whether the
	// repository permits auto-merge and EnqueueAutoMerge asks the forge to
	// merge the PR once its requirements are met.
	AutoMergeAllowed func(t Target) (bool, error)
	EnqueueAutoMerge func(t Target, number string) error

	// CIRun is optional and declares CapCIRun. It returns the URL of the CI
	// run for the PR's head commit, "" when there is none yet.
	CIRun func(t Target, number string) (string, error)

	// RerunFailedCI is optional and declares CapCIRerun. It re-runs the failed
	// CI jobs of the PR's head commit; a write, so core never retries it.
	RerunFailedCI func(t Target, number string) error

	// ReviewThreads is optional and declares CapReviewThreads. It returns the
	// PR's review threads, each with its comments oldest first; a read, so
	// core may retry it.
	ReviewThreads func(t Target, number string) ([]ReviewThread, error)

	// Reviews is optional and only valid alongside ReviewThreads: it adds the
	// PR's review summaries, oldest first, to the forge.reviewThreads result.
	// Left nil, that result carries an empty reviews list.
	Reviews func(t Target, number string) ([]Review, error)

	// ThreadReply is optional and declares CapThreadReply. It posts body as a
	// reply in the review thread with the given id; a write, so core never
	// retries it. It never resolves the thread.
	ThreadReply func(t Target, number, thread, body string) error

	// BranchProtected is optional and declares CapBranchProtection. It
	// reports whether branch has protection rules.
	BranchProtected func(t Target, branch string) (bool, error)

	// TokenGrant is optional and declares CapTokenGrant. It reports what the
	// credential the host attached may do on the repository: the token under
	// audit rides as the Connector's credential, so the Connector never sees
	// it. tokenPrefix is the token's non-secret leading part, through its first
	// "_" ("" when it has none), which is all the Connector may dispatch on.
	TokenGrant func(t Target, tokenPrefix string) (Grant, error)

	// ServerVersion is optional and declares CapServerVersion. It reports the
	// forge server's raw version string and the major number parsed from it;
	// a read, so core may retry it.
	ServerVersion func(t Target) (ServerVersion, error)

	// SecurityAlerts is optional and declares CapSecurityAlerts. It returns the
	// forge's security alerts of one kind ("dependency" or "code") as canonical
	// records; a read, so core may retry it. A forge that refuses the read
	// returns connector.PermissionDenied or connector.NotEnabled.
	SecurityAlerts func(t Target, kind string) ([]SecurityAlert, error)
}

// RegisterPRs exports p as the Connector's PR primitives. Call it from
// init(). It panics if a required func is unset or only one of the
// auto-merge pair is, or if Reviews is set without ReviewThreads.
func RegisterPRs(p PRs) {
	caps, methods := prHandlers(p)
	connector.Register(caps...)
	for name, fn := range methods {
		connector.Handle(name, fn)
	}
}

// prHandlers builds the capability list and method table for p.
func prHandlers(p PRs) ([]string, map[string]method) {
	switch {
	case p.Behind == nil:
		panic("forge: PRs.Behind is required")
	case p.Files == nil:
		panic("forge: PRs.Files is required")
	case p.SetDraft == nil:
		panic("forge: PRs.SetDraft is required")
	case p.Comment == nil:
		panic("forge: PRs.Comment is required")
	case p.Merge == nil:
		panic("forge: PRs.Merge is required")
	case (p.AutoMergeAllowed == nil) != (p.EnqueueAutoMerge == nil):
		panic("forge: PRs.AutoMergeAllowed and PRs.EnqueueAutoMerge are set together or not at all")
	case p.Reviews != nil && p.ReviewThreads == nil:
		panic("forge: PRs.Reviews requires PRs.ReviewThreads")
	}

	// done runs a call with no result, answering an empty object, not null.
	done := func(err error) (any, error) {
		if err != nil {
			return nil, err
		}
		return struct{}{}, nil
	}
	m := map[string]method{
		methodBehind: func(params json.RawMessage) (any, error) {
			t, n, err := numbered(params)
			if err != nil {
				return nil, err
			}
			by, err := p.Behind(t, n)
			if err != nil {
				return nil, err
			}
			return struct {
				BehindBy int `json:"behindBy"`
			}{by}, nil
		},
		methodPrFiles: func(params json.RawMessage) (any, error) {
			t, n, err := numbered(params)
			if err != nil {
				return nil, err
			}
			files, err := p.Files(t, n)
			if err != nil {
				return nil, err
			}
			if files == nil {
				files = []string{} // encode [] rather than null
			}
			return struct {
				Files []string `json:"files"`
			}{files}, nil
		},
		methodSetDraft: func(params json.RawMessage) (any, error) {
			var q struct {
				Target Target `json:"target"`
				Number string `json:"number"`
				Draft  bool   `json:"draft"`
			}
			if err := unmarshal(params, &q); err != nil {
				return nil, err
			}
			return done(p.SetDraft(q.Target, q.Number, q.Draft))
		},
		methodComment: func(params json.RawMessage) (any, error) {
			var q struct {
				Target Target `json:"target"`
				Number string `json:"number"`
				Body   string `json:"body"`
			}
			if err := unmarshal(params, &q); err != nil {
				return nil, err
			}
			return done(p.Comment(q.Target, q.Number, q.Body))
		},
		methodMerge: func(params json.RawMessage) (any, error) {
			t, n, err := numbered(params)
			if err != nil {
				return nil, err
			}
			return done(p.Merge(t, n))
		},
	}
	caps := []string{CapPRs}

	if p.Open != nil {
		m[methodOpenPR] = func(params json.RawMessage) (any, error) {
			var q struct {
				Target Target `json:"target"`
				PR     NewPR  `json:"pr"`
			}
			if err := unmarshal(params, &q); err != nil {
				return nil, err
			}
			return p.Open(q.Target, q.PR)
		}
		caps = append(caps, CapDraftPRs)
	}
	if p.AutoMergeAllowed != nil {
		m[methodAutoMergeAllowed] = func(params json.RawMessage) (any, error) {
			t, err := targeted(params)
			if err != nil {
				return nil, err
			}
			allowed, err := p.AutoMergeAllowed(t)
			if err != nil {
				return nil, err
			}
			return struct {
				Allowed bool `json:"allowed"`
			}{allowed}, nil
		}
		m[methodEnqueueAutoMerge] = func(params json.RawMessage) (any, error) {
			t, n, err := numbered(params)
			if err != nil {
				return nil, err
			}
			return done(p.EnqueueAutoMerge(t, n))
		}
		caps = append(caps, CapAutoMerge)
	}
	if p.CIRun != nil {
		m[methodCiRun] = func(params json.RawMessage) (any, error) {
			t, n, err := numbered(params)
			if err != nil {
				return nil, err
			}
			url, err := p.CIRun(t, n)
			if err != nil {
				return nil, err
			}
			return struct {
				URL string `json:"url"`
			}{url}, nil
		}
		caps = append(caps, CapCIRun)
	}
	if p.RerunFailedCI != nil {
		m[methodRerunFailedCI] = func(params json.RawMessage) (any, error) {
			t, n, err := numbered(params)
			if err != nil {
				return nil, err
			}
			return done(p.RerunFailedCI(t, n))
		}
		caps = append(caps, CapCIRerun)
	}
	if p.ReviewThreads != nil {
		m[methodReviewThreads] = func(params json.RawMessage) (any, error) {
			t, n, err := numbered(params)
			if err != nil {
				return nil, err
			}
			threads, err := p.ReviewThreads(t, n)
			if err != nil {
				return nil, err
			}
			// An empty list encodes as [], never null.
			reviews := []Review{}
			if p.Reviews != nil {
				rs, err := p.Reviews(t, n)
				if err != nil {
					return nil, err
				}
				reviews = append(reviews, rs...)
			}
			return struct {
				Threads []ReviewThread `json:"threads"`
				Reviews []Review       `json:"reviews"`
			}{append([]ReviewThread{}, threads...), reviews}, nil
		}
		caps = append(caps, CapReviewThreads)
	}
	if p.ThreadReply != nil {
		m[methodThreadReply] = func(params json.RawMessage) (any, error) {
			var q struct {
				Target Target `json:"target"`
				Number string `json:"number"`
				Thread string `json:"thread"`
				Body   string `json:"body"`
			}
			if err := unmarshal(params, &q); err != nil {
				return nil, err
			}
			return done(p.ThreadReply(q.Target, q.Number, q.Thread, q.Body))
		}
		caps = append(caps, CapThreadReply)
	}
	if p.BranchProtected != nil {
		m[methodBranchProtected] = func(params json.RawMessage) (any, error) {
			var q struct {
				Target Target `json:"target"`
				Branch string `json:"branch"`
			}
			if err := unmarshal(params, &q); err != nil {
				return nil, err
			}
			protected, err := p.BranchProtected(q.Target, q.Branch)
			if err != nil {
				return nil, err
			}
			return struct {
				Protected bool `json:"protected"`
			}{protected}, nil
		}
		caps = append(caps, CapBranchProtection)
	}
	if p.TokenGrant != nil {
		m[methodTokenGrant] = func(params json.RawMessage) (any, error) {
			var q struct {
				Target      Target `json:"target"`
				TokenPrefix string `json:"tokenPrefix"`
			}
			if err := unmarshal(params, &q); err != nil {
				return nil, err
			}
			return p.TokenGrant(q.Target, q.TokenPrefix)
		}
		caps = append(caps, CapTokenGrant)
	}
	if p.ServerVersion != nil {
		m[methodServerVersion] = func(params json.RawMessage) (any, error) {
			var q struct {
				Target Target `json:"target"`
			}
			if err := unmarshal(params, &q); err != nil {
				return nil, err
			}
			return p.ServerVersion(q.Target)
		}
		caps = append(caps, CapServerVersion)
	}
	if p.SecurityAlerts != nil {
		m[methodSecurityAlerts] = func(params json.RawMessage) (any, error) {
			var q struct {
				Target Target `json:"target"`
				Kind   string `json:"kind"`
			}
			if err := unmarshal(params, &q); err != nil {
				return nil, err
			}
			alerts, err := p.SecurityAlerts(q.Target, q.Kind)
			if err != nil {
				return nil, err
			}
			// An empty list encodes as [], never null.
			return struct {
				Alerts []SecurityAlert `json:"alerts"`
			}{append([]SecurityAlert{}, alerts...)}, nil
		}
		caps = append(caps, CapSecurityAlerts)
	}
	return caps, m
}
