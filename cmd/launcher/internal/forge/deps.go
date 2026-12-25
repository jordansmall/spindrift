package forge

import (
	"fmt"
	"os"
	"sync"
)

// NativeDepsReader is the optional IssueTracker capability for a tracker with
// native dependency relationships, which DepsOf prefers over the issue body.
type NativeDepsReader interface {
	NativeDepsOf(num string) ([]string, error)
}

// ForeignIssueReader is the optional IssueTracker capability for reading an
// issue in another repo on the tracker's own host, so a cross-repo blocker's
// state can be checked. repo is "owner/repo" and num the issue number, as
// ForeignRef splits a Dependency ID.
type ForeignIssueReader interface {
	ForeignIssue(repo, num string) (Issue, error)
}

// PullRequestReader is the optional IssueTracker capability for reading the
// state of a pull request served under an issue number, so a blocker ref that
// names a pull request resolves to its standing rather than failing
// tracker.issue.
type PullRequestReader interface {
	PullRequestState(num string) (PRState, error)
}

// TargetRepoNamer is the optional IssueTracker capability naming the owner/repo
// its issue numbers belong to. DepsOf uses it to tell a body ref into the Target
// repo from one into another repo; a tracker without it names none, so every
// qualified ref counts as foreign.
type TargetRepoNamer interface {
	TargetRepo() string
}

// TrackerHostNamer is the optional IssueTracker capability naming the web host
// (host[:port]) its issue URLs live on. DepsOf passes it to the body parser so
// an issue URL on that host reads like "owner/repo#N"; a tracker without it
// names none, so every issue URL counts as on another host and holds (doubt
// holds, ADR 0078 decision 3).
type TrackerHostNamer interface {
	TrackerHost() string
}

// BodyGrammar names how a tracker's raw issue body declares dependencies and
// touched paths. Backends only declare it; core parses.
type BodyGrammar int

const (
	// BodyGrammarIssueRefs reads the whole body for "#N" refs.
	BodyGrammarIssueRefs BodyGrammar = iota
	// BodyGrammarLocal reads only the description above "## Comments", and
	// blockers are filename slugs.
	BodyGrammarLocal
	// BodyGrammarNativeDepsOnly declares touches only: native links are
	// authoritative, so DepsOf never falls back to the body and returns a native
	// error as-is.
	BodyGrammarNativeDepsOnly
)

// BodyGrammarer is the optional capability a tracker implements to declare a
// non-default BodyGrammar.
type BodyGrammarer interface {
	BodyGrammar() BodyGrammar
}

// grammarRules is what core does differently per BodyGrammar.
type grammarRules struct {
	nativeOnly bool                                                   // native links are the only dependency source; a native error passes through
	descOnly   bool                                                   // only the description above "## Comments" counts for touches
	parseDeps  func(body, repo, host string) (deps, foreign []string) // body dependency parser; nil when nativeOnly
}

var grammars = map[BodyGrammar]grammarRules{
	BodyGrammarIssueRefs:      {parseDeps: ParseBlockerRefs},
	BodyGrammarLocal:          {descOnly: true, parseDeps: slugDeps},
	BodyGrammarNativeDepsOnly: {nativeOnly: true},
}

func rulesOf(it IssueTracker) grammarRules {
	if g, ok := As[BodyGrammarer](it); ok {
		return grammars[g.BodyGrammar()]
	}
	return grammars[BodyGrammarIssueRefs]
}

// DepsOf is DepsOfListed with no listed body, so it always reads the issue.
func DepsOf(it IssueTracker, num string) ([]Dependency, error) {
	return DepsOfListed(it, num, "")
}

// DepsOfListed returns issue num's dependencies, each tagged with its source:
// the tracker's native relationships (NativeDepsReader) when it has any,
// otherwise those parsed from the Issue body. The two are never merged. A native
// lookup failure warns and falls back to the body, except under
// BodyGrammarNativeDepsOnly, which returns the error unchanged and never reads
// the body. A body ref into another repo comes back as a Dependency whose ID is
// the qualified "owner/repo#N", or "https://host/owner/repo#N" on another host
// (see ForeignRef).
//
// A caller whose issue listing already returned num's body passes it as
// listedBody, and it stands in for the issue read. An empty listedBody still
// reads the issue, because "" cannot tell an empty body from a listing that
// omits bodies (the protocol allows that).
//
// It looks up NativeDepsReader and BodyGrammarer on the bare tracker rather than
// reading Capabilities: its callers (waves) hold no Capabilities.
func DepsOfListed(it IssueTracker, num, listedBody string) ([]Dependency, error) {
	rules := rulesOf(it)
	if nr, ok := As[NativeDepsReader](it); ok {
		deps, err := nr.NativeDepsOf(num)
		if rules.nativeOnly {
			if err != nil {
				return nil, err
			}
			return WithSource(deps, DepSourceNative), nil
		}
		if err == nil && len(deps) > 0 {
			return WithSource(deps, DepSourceNative), nil
		}
		if err != nil {
			fmt.Fprintf(os.Stderr, "WARNING: native dependency lookup for issue %s failed (%v); falling back to body parsing\n", num, err)
		}
	}
	if rules.nativeOnly {
		return nil, nil
	}
	body := listedBody
	if body == "" {
		iss, err := it.Issue(num)
		if err != nil {
			return nil, err
		}
		body = iss.Body
	}
	repo := ""
	if rn, ok := As[TargetRepoNamer](it); ok {
		repo = rn.TargetRepo()
	}
	host := ""
	if hn, ok := As[TrackerHostNamer](it); ok {
		host = hn.TrackerHost()
	}
	deps, foreign := rules.parseDeps(body, repo, host)
	return WithSource(append(deps, foreign...), DepSourceBody), nil
}

// warnedCrossRepo remembers the (num, ref) pairs already warned about, so a
// wave loop re-reading the same dependent does not repeat the warning.
var warnedCrossRepo sync.Map

// WarnCrossRepo reports that issue num's issue ref names another repo's
// issue, which is skipped for the `blocks` direction: only the Target repo's
// issues are tracked there. It warns once per (num, ref) per process.
func WarnCrossRepo(num, ref string) {
	if _, seen := warnedCrossRepo.LoadOrStore(num+"\x00"+ref, true); seen {
		return
	}
	fmt.Fprintf(os.Stderr, "WARNING: issue %s: skipping cross-repo issue ref %s; only the Target repo's issues are tracked\n", num, ref)
}

// TouchesOf returns the path globs issue num's body names as the files its
// work will touch (a "## Touches" section), which the wave engine's overlap
// gate consumes; an issue with none returns nil, nil. Under the local grammar
// only the description counts, so host-written comments never add touches.
func TouchesOf(it IssueTracker, num string) ([]string, error) {
	iss, err := it.Issue(num)
	if err != nil {
		return nil, err
	}
	body := iss.Body
	if rulesOf(it).descOnly {
		body = Description(body)
	}
	return ParseTouchPaths(body), nil
}

// slugDeps adapts ParseBlockerSlugs, which has no notion of a foreign repo.
func slugDeps(body, _, _ string) ([]string, []string) { return ParseBlockerSlugs(body), nil }
