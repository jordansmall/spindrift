package main

import (
	"encoding/json"
	"fmt"
	"net/url"
	"strings"
	"unicode"

	"spindrift.dev/sdk/connector"
	"spindrift.dev/sdk/forge"
)

// wipPrefix is the one marker the write side produces; the read side accepts
// every default Forgejo spelling.
const wipPrefix = "WIP:"

var wipPrefixes = []string{wipPrefix, "[WIP]"}

// matchWIPPrefix reports a leading, case-insensitive WIP marker and the title
// after it with colons and spaces trimmed. isDraftTitle and stripWIPPrefix
// share it so their notions of a marker cannot drift apart.
func matchWIPPrefix(title string) (rest string, ok bool) {
	trimmed := strings.TrimSpace(title)
	upper := strings.ToUpper(trimmed)
	for _, prefix := range wipPrefixes {
		if strings.HasPrefix(upper, strings.ToUpper(prefix)) {
			return strings.TrimLeft(trimmed[len(prefix):], ": "), true
		}
	}
	return title, false
}

func isDraftTitle(title string) bool {
	_, ok := matchWIPPrefix(title)
	return ok
}

// stripWIPPrefix removes every stacked marker, so the result is never a draft
// title; a marker-only title yields "".
func stripWIPPrefix(title string) string {
	for {
		rest, ok := matchWIPPrefix(title)
		if !ok {
			return title
		}
		title = rest
	}
}

// open creates the PR. Forgejo has no create-time draft field, so a draft is
// a WIP title prefix. A 409 (a PR for this head exists) surfaces as an error:
// core adopts the branch's open PR itself.
func open(t forge.Target, p forge.NewPR) (forge.PR, error) {
	title := p.Title
	if p.Draft {
		title = wipPrefix + " " + title
	}
	var raw rawPR
	body := map[string]string{"title": title, "head": p.Head, "base": p.Base, "body": p.Body}
	if err := send("POST", t.API, forgePath(t, "/pulls"), body, &raw); err != nil {
		return forge.PR{}, err
	}
	return raw.pr(), nil
}

// behind counts the commits the PR's base has that its head lacks. Forgejo's
// compare counts only what its head side adds, so the PR's head goes on the
// base side of head...base.
func behind(t forge.Target, number string) (int, error) {
	raw, err := readPR(t, number)
	if err != nil {
		return 0, err
	}
	head, err := branchPath(raw.Head.Ref)
	if err != nil {
		return 0, err
	}
	base, err := branchPath(raw.Base.Ref)
	if err != nil {
		return 0, err
	}
	var cmp struct {
		TotalCommits int `json:"total_commits"`
	}
	if err := send("GET", t.API, forgePath(t, "/compare/"+head+"..."+base), nil, &cmp); err != nil {
		return 0, err
	}
	return cmp.TotalCommits, nil
}

func prFiles(t forge.Target, number string) ([]string, error) {
	if _, err := parseNumber(number); err != nil {
		return nil, err
	}
	type file struct {
		Filename string `json:"filename"`
	}
	// The files list has no id to detect a repeated page by; the filename of
	// its first entry stands in, and an empty one cannot repeat falsely.
	files, err := pageUntilEmpty(t.API, forgePath(t, "/pulls/"+number+"/files"), url.Values{},
		func(f file) string { return f.Filename })
	if err != nil {
		return nil, err
	}
	var out []string
	for _, f := range files {
		if f.Filename != "" {
			out = append(out, f.Filename)
		}
	}
	return out, nil
}

// setDraft flips the draft state through the title, as Forgejo has no other
// handle. A PR already in the requested state is left untouched. A title that
// strips to empty is refused: Forgejo silently ignores an empty-title PATCH,
// which would leave the PR a draft.
func setDraft(t forge.Target, number string, draft bool) error {
	raw, err := readPR(t, number)
	if err != nil {
		return err
	}
	if (raw.Draft || isDraftTitle(raw.Title)) == draft {
		return nil
	}
	title := wipPrefix + " " + raw.Title
	if !draft {
		if title = stripWIPPrefix(raw.Title); title == "" {
			return fmt.Errorf("PR %s title %q is empty once WIP markers are stripped; refusing to PATCH an empty title", number, raw.Title)
		}
	}
	return send("PATCH", t.API, forgePath(t, "/pulls/"+number), map[string]string{"title": title}, nil)
}

func comment(t forge.Target, number, body string) error {
	if _, err := parseNumber(number); err != nil {
		return err
	}
	return send("POST", t.API, forgePath(t, "/issues/"+number+"/comments"), map[string]string{"body": body}, nil)
}

// postMerge always rebases: the protocol carries no method (core refuses any
// other MERGE_METHOD, forgejo.ErrMergeMethod). A 405 or 409 is the forge
// refusing an unmergeable PR, reported as NotMergeable: core re-reads the PR to
// tell why only for that class, and retries only a Transient failure.
// enqueueAutoMerge shares it, so a refused enqueue reports NotMergeable too;
// core branches on it only for merge.
func postMerge(t forge.Target, number string, extra map[string]any) error {
	if _, err := parseNumber(number); err != nil {
		return err
	}
	body := map[string]any{"Do": "rebase", "delete_branch_after_merge": true}
	for k, v := range extra {
		body[k] = v
	}
	path := forgePath(t, "/pulls/"+number+"/merge")
	resp, err := connector.SendJSON(connector.Request{Method: "POST", URL: t.API + path}, body, nil)
	if err == nil {
		return nil
	}
	switch {
	case resp.Status == 405 || resp.Status == 409:
		var m struct {
			Message string `json:"message"`
		}
		if json.Unmarshal(resp.Body, &m) == nil && m.Message != "" {
			return connector.Errorf(connector.NotMergeable, "POST %s: status %d: %s", path, resp.Status, m.Message)
		}
		return connector.Errorf(connector.NotMergeable, "POST %s: status %d", path, resp.Status)
	}
	return err
}

func merge(t forge.Target, number string) error { return postMerge(t, number, nil) }

// enqueueAutoMerge makes the merge endpoint queue the merge, not run it now.
func enqueueAutoMerge(t forge.Target, number string) error {
	return postMerge(t, number, map[string]any{"merge_when_checks_succeed": true})
}

// autoMergeAllowed reports whether the repository allows rebase merges, the
// style postMerge uses: Forgejo has no autoMergeAllowed flag like GitHub's.
func autoMergeAllowed(t forge.Target) (bool, error) {
	var repo struct {
		AllowRebase bool `json:"allow_rebase"`
	}
	err := send("GET", t.API, forgePath(t, ""), nil, &repo)
	return repo.AllowRebase, err
}

// branchProtected reads the branch's server-computed flag rather than
// re-matching rule names: it needs only repo read, where listing the rules
// needs admin.
func branchProtected(t forge.Target, branch string) (bool, error) {
	p, err := branchPath(branch)
	if err != nil {
		return false, err
	}
	var b struct {
		Protected bool `json:"protected"`
	}
	err = send("GET", t.API, forgePath(t, "/branches/"+p), nil, &b)
	return b.Protected, err
}

// probe reads the repository. A renamed or transferred repo answers a redirect
// the host never follows, so a Location holding the repo's new API path is
// turned into the slug to configure instead of a bare status.
func probe(t forge.Target) (string, error) {
	var repo struct {
		FullName string `json:"full_name"`
	}
	resp, err := connector.SendJSON(connector.Request{Method: "GET", URL: t.API + forgePath(t, "")}, nil, &repo)
	if resp.Status >= 300 && resp.Status < 400 {
		if loc, ok := responseHeader("Location"); ok {
			if moved, ok := movedTo(loc, t.Repo); ok {
				return "", connector.Errorf(connector.Permanent,
					"repository %s moved to %s: update REPO_SLUG / --repo-slug / forge.repoSlug to %s", t.Repo, moved, moved)
			}
		}
	}
	return repo.FullName, err
}

// movedTo extracts owner/name from a redirect to the repository API, behind
// any sub-path prefix; Location may be absolute or path-only. A slug equal to
// current is no rename (a host-level redirect), nor is one with a control,
// format, or line-separator character.
func movedTo(location, current string) (string, bool) {
	u, err := url.Parse(location)
	if err != nil {
		return "", false
	}
	_, rest, ok := strings.Cut(u.Path, "/api/v1/repos/")
	if !ok {
		return "", false
	}
	parts := strings.Split(rest, "/")
	if len(parts) < 2 || parts[0] == "" || parts[1] == "" {
		return "", false
	}
	slug := parts[0] + "/" + parts[1]
	if strings.EqualFold(slug, current) || strings.IndexFunc(slug, unsafeRune) >= 0 {
		return "", false
	}
	return slug, true
}

// unsafeRune flags control (Cc), format (Cf), and line/paragraph separator
// (Zl, Zp) characters: bidi overrides such as U+202E disguise a slug in the
// error text, and U+2028/U+2029 render as line breaks on some terminals.
func unsafeRune(r rune) bool {
	return unicode.In(r, unicode.Cc, unicode.Cf, unicode.Zl, unicode.Zp)
}
