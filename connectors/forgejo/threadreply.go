package main

import (
	"fmt"
	"strconv"
	"strings"

	"spindrift.dev/sdk/connector"
	"spindrift.dev/sdk/forge"
)

// minReplyMajor is the oldest Forgejo that joins a base-side reply to its
// thread (ADR 0081; keep it in step with the launcher's forgejoReviewFloor);
// replyEndpointMajor is the first with the replies endpoint.
const (
	minReplyMajor      = 15
	replyEndpointMajor = 18
)

// serverVersions caches each instance's version, so a run reads
// `/api/v1/version` once per instance.
var serverVersions = map[string]forge.ServerVersion{}

// serverVersion reads the instance's version. Forgejo reports
// "11.0.1+gitea-1.22.0"; the number before the first dot is the major.
func serverVersion(t forge.Target) (forge.ServerVersion, error) {
	if v, ok := serverVersions[t.API]; ok {
		return v, nil
	}
	var v struct {
		Version string `json:"version"`
	}
	if err := send("GET", t.API, "/api/v1/version", nil, &v); err != nil {
		return forge.ServerVersion{}, err
	}
	major, _, _ := strings.Cut(strings.TrimPrefix(v.Version, "v"), ".")
	m, err := strconv.Atoi(major)
	if err != nil || major[0] < '0' || major[0] > '9' {
		return forge.ServerVersion{}, connector.Errorf(connector.Permanent, "forge version %q is unreadable (replies need v%d or later)", v.Version, minReplyMajor)
	}
	sv := forge.ServerVersion{Version: v.Version, Major: m}
	serverVersions[t.API] = sv
	return sv, nil
}

// parseThread splits a thread id "<review id>/<root comment id>".
func parseThread(thread string) (review, root int, err error) {
	r, c, ok := strings.Cut(thread, "/")
	if ok {
		if review, err = parseNumber(r); err == nil {
			root, err = parseNumber(c)
		}
	}
	if !ok || err != nil {
		return 0, 0, connector.Errorf(connector.Permanent, "thread id %q is not <review>/<root>", thread)
	}
	return review, root, nil
}

// threadReply posts body as a reply in the thread, never resolving it. The
// endpoint is chosen by server version, not by a 404, which cannot tell a
// missing route from a deleted comment.
func threadReply(t forge.Target, number, thread, body string) error {
	n, err := parseNumber(number)
	if err != nil {
		return err
	}
	review, root, err := parseThread(thread)
	if err != nil {
		return err
	}
	v, err := serverVersion(t)
	if err != nil {
		return err
	}
	switch {
	case v.Major >= replyEndpointMajor:
		return send("POST", t.API, forgePath(t, fmt.Sprintf("/pulls/%d/comments/%d/replies", n, root)), map[string]string{"body": body}, nil)
	case v.Major >= minReplyMajor:
		return replyInReview(t, n, review, root, body)
	}
	return connector.Errorf(connector.Permanent, "forge is v%d: replying in a review thread needs v%d or later", v.Major, minReplyMajor)
}

// replyInReview posts a new comment into the root's review at the root's path
// and line, which the UI groups into the root's thread.
func replyInReview(t forge.Target, number, review, root int, body string) error {
	var cs []rawReviewComment
	base := forgePath(t, fmt.Sprintf("/pulls/%d/reviews/%d/comments", number, review))
	if err := send("GET", t.API, base, nil, &cs); err != nil {
		return err
	}
	for _, c := range cs {
		if c.ID != root {
			continue
		}
		in := map[string]any{"body": body, "path": c.Path}
		switch line := c.signedLine(); {
		case line > 0:
			in["new_position"] = line
		case line < 0:
			in["old_position"] = -line
		default:
			return connector.Errorf(connector.Permanent, "thread root %d has no line", root)
		}
		return send("POST", t.API, base, in, nil)
	}
	return connector.Errorf(connector.Permanent, "thread root %d is not in review %d", root, review)
}
