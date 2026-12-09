package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"testing"

	"spindrift.dev/sdk/connector"
	"spindrift.dev/sdk/forge"
)

const versionURL = "https://forge.test/api/v1/version"

// replyForge is a Forgejo of one version holding one review's comments; a
// reply posted to either endpoint is stored the way Forgejo stores it, under
// the root's review at the root's path and line, so a read-back sees it.
type replyForge struct {
	t        *testing.T
	version  string
	review   int
	comments []string // the review's comments as served
	requests *[]connector.Request
}

// serveForgejo resets the version cache and serves f; its own requests are
// recorded in f.requests.
func serveForgejo(t *testing.T, version string, review int, comments ...string) *replyForge {
	t.Helper()
	f := &replyForge{t: t, version: version, review: review, comments: comments}
	serverVersions = map[string]forge.ServerVersion{}
	t.Cleanup(func() { serverVersions = map[string]forge.ServerVersion{} })
	f.requests = host.Serve(t, f.answer)
	return f
}

// bad fails the test and answers 500, for a request body the fake cannot read.
func (f *replyForge) bad(err error) (connector.Response, error) {
	f.t.Errorf("fake forgejo: %v", err)
	return connector.Response{Status: 500, Body: []byte("{}")}, nil
}

func (f *replyForge) answer(r connector.Request) (connector.Response, error) {
	const repliesRoot = repoAPI + "/pulls/7/comments/"
	switch {
	case r.Method == "GET" && r.URL == versionURL:
		return ok(fmt.Sprintf(`{"version":%q}`, f.version)), nil
	case r.Method == "GET" && r.URL == reviewCommentsURL(f.review):
		return ok("[" + strings.Join(f.comments, ",") + "]"), nil
	case r.Method == "GET" && r.URL == reviewsURL(1):
		return connector.Response{Status: 200, Body: []byte("[" + review(f.review, "alice", "COMMENT", "") + "]"),
			Header: map[string]string{"X-Total-Count": "1"}}, nil
	case r.Method == "POST" && strings.HasPrefix(r.URL, repliesRoot) && strings.HasSuffix(r.URL, "/replies"):
		id := strings.TrimSuffix(strings.TrimPrefix(r.URL, repliesRoot), "/replies")
		var in struct{ Body string }
		if err := json.Unmarshal([]byte(r.Body), &in); err != nil {
			return f.bad(err)
		}
		for _, c := range f.comments {
			var m struct{ ID int }
			if err := json.Unmarshal([]byte(c), &m); err != nil {
				return f.bad(err)
			}
			if strconv.Itoa(m.ID) != id {
				continue
			}
			reply, err := replyLike(c, in.Body)
			if err != nil {
				return f.bad(err)
			}
			f.comments = append(f.comments, reply)
			return connector.Response{Status: 201, Body: []byte(`{}`)}, nil
		}
	case r.Method == "POST" && r.URL == reviewCommentsURL(f.review):
		var in struct {
			Body string `json:"body"`
			Path string `json:"path"`
			Old  int    `json:"old_position"`
			New  int    `json:"new_position"`
		}
		if err := json.Unmarshal([]byte(r.Body), &in); err != nil {
			return f.bad(err)
		}
		reply, err := replyLike(rc(10, "bot", "", in.Path, in.New, in.Old, ""), in.Body)
		if err != nil {
			return f.bad(err)
		}
		f.comments = append(f.comments, reply)
		return connector.Response{Status: 200, Body: []byte(`{}`)}, nil
	}
	return connector.Response{Status: 404, Body: []byte("{}")}, nil
}

// replyLike is a comment with root's path and position and the given body,
// which is what Forgejo stores for a v18 reply.
func replyLike(root, body string) (string, error) {
	var m map[string]any
	if err := json.Unmarshal([]byte(root), &m); err != nil {
		return "", err
	}
	m["id"], m["body"], m["created_at"] = 99, body, "2026-02-01T00:00:00Z"
	b, err := json.Marshal(m)
	return string(b), err
}

func (f *replyForge) posts() []connector.Request {
	var out []connector.Request
	for _, r := range *f.requests {
		if r.Method == "POST" {
			out = append(out, r)
		}
	}
	return out
}

func (f *replyForge) count(method, url string) int {
	n := 0
	for _, r := range *f.requests {
		if r.Method == method && r.URL == url {
			n++
		}
	}
	return n
}

func (f *replyForge) neverResolves(t *testing.T) {
	t.Helper()
	for _, r := range *f.requests {
		if strings.Contains(r.URL, "/resolve") {
			t.Fatalf("resolve endpoint called: %s %s", r.Method, r.URL)
		}
	}
}

func wantClass(t *testing.T, err error, class connector.Class) {
	t.Helper()
	var ce *connector.Error
	if err == nil || !errors.As(err, &ce) || ce.Class != class {
		t.Fatalf("err = %v, want a %v error", err, class)
	}
}

var (
	newSideRoot  = rc(10, "alice", "2026-01-01T00:00:00Z", "a.go", 5, 0, "")
	baseSideRoot = rc(10, "alice", "2026-01-01T00:00:00Z", "a.go", 0, 8, "")
)

func TestThreadReplyV18PostsToTheRepliesEndpoint(t *testing.T) {
	f := serveForgejo(t, "18.0.0+gitea-1.22.0", 3, newSideRoot)
	if err := threadReply(ftgt, "7", "3/10", "done"); err != nil {
		t.Fatal(err)
	}
	p := f.posts()
	if len(p) != 1 || p[0].URL != repoAPI+"/pulls/7/comments/10/replies" || p[0].Body != `{"body":"done"}` {
		t.Fatalf("posts = %#v", p)
	}
	f.neverResolves(t)
}

func TestThreadReplyV15To17PostsIntoTheRootsReview(t *testing.T) {
	for _, tc := range []struct {
		version, root, want string
	}{
		{"17.0.0", newSideRoot, `{"body":"done","new_position":5,"path":"a.go"}`},
		{"16.2.1", newSideRoot, `{"body":"done","new_position":5,"path":"a.go"}`},
		{"15.0.0+gitea-1.22.0", baseSideRoot, `{"body":"done","old_position":8,"path":"a.go"}`},
	} {
		t.Run(tc.version, func(t *testing.T) {
			f := serveForgejo(t, tc.version, 3, tc.root)
			if err := threadReply(ftgt, "7", "3/10", "done"); err != nil {
				t.Fatal(err)
			}
			p := f.posts()
			if len(p) != 1 || p[0].URL != reviewCommentsURL(3) || p[0].Body != tc.want {
				t.Fatalf("posts = %#v, want body %s", p, tc.want)
			}
			f.neverResolves(t)
		})
	}
}

func TestThreadReplyRefusesBelowTheFloorOrAnUnreadableVersion(t *testing.T) {
	for _, version := range []string{"14.0.0+gitea-1.22.0", "11.0.1+gitea-1.22.0", "1.22.0", "garbage", "", "v", "+18.0.0", "-18.0.0"} {
		t.Run(version, func(t *testing.T) {
			f := serveForgejo(t, version, 3, newSideRoot)
			err := threadReply(ftgt, "7", "3/10", "done")
			wantClass(t, err, connector.Permanent)
			if !strings.Contains(err.Error(), "v15") {
				t.Fatalf("err = %v, want the v15 floor named", err)
			}
			if p := f.posts(); len(p) != 0 {
				t.Fatalf("posts = %#v, want none", p)
			}
		})
	}
}

func TestThreadReplyFailedVersionReadPostsNothing(t *testing.T) {
	serverVersions = map[string]forge.ServerVersion{}
	t.Cleanup(func() { serverVersions = map[string]forge.ServerVersion{} })
	got := stub(t, map[string]connector.Response{versionURL: status(500)})
	err := threadReply(ftgt, "7", "3/10", "done")
	wantClass(t, err, connector.Transient)
	if len(*got) != 1 {
		t.Fatalf("requests = %#v, want the version read only", *got)
	}
	if len(serverVersions) != 0 {
		t.Fatalf("serverVersions = %v, want nothing cached", serverVersions)
	}
}

func TestThreadReplyRootAbsentIsRefusedWithoutPosting(t *testing.T) {
	f := serveForgejo(t, "17.0.0", 3, rc(11, "bob", "2026-01-02T00:00:00Z", "a.go", 5, 0, ""))
	wantClass(t, threadReply(ftgt, "7", "3/10", "done"), connector.Permanent)
	if p := f.posts(); len(p) != 0 {
		t.Fatalf("posts = %#v, want none", p)
	}
}

func TestThreadReplyRefusesAMalformedThreadIdBeforeAnyRequest(t *testing.T) {
	for _, thread := range []string{"", "10", "3/", "/10", "0/10", "3/0", "a/b", "3/10/4", "-3/10", "03/10", " 3/10", "3/+10"} {
		t.Run(thread, func(t *testing.T) {
			f := serveForgejo(t, "18.0.0", 3, newSideRoot)
			wantClass(t, threadReply(ftgt, "7", thread, "done"), connector.Permanent)
			if len(*f.requests) != 0 {
				t.Fatalf("requests = %#v, want none", *f.requests)
			}
		})
	}
}

func TestThreadReplyRefusesABadNumberBeforeAnyRequest(t *testing.T) {
	f := serveForgejo(t, "18.0.0", 3, newSideRoot)
	if err := threadReply(ftgt, "x", "3/10", "done"); err == nil {
		t.Fatal("want an error")
	}
	if len(*f.requests) != 0 {
		t.Fatalf("requests = %#v, want none", *f.requests)
	}
}

func TestThreadReplyReadsTheVersionOncePerInstance(t *testing.T) {
	f := serveForgejo(t, "18.0.0", 3, newSideRoot)
	for range 2 {
		if err := threadReply(ftgt, "7", "3/10", "done"); err != nil {
			t.Fatal(err)
		}
	}
	if n := f.count("GET", versionURL); n != 1 {
		t.Fatalf("version reads = %d, want 1", n)
	}
	if len(f.posts()) != 2 {
		t.Fatalf("posts = %#v", f.posts())
	}
}

// TestThreadReplyLandsInTheRootsThread reads the thread back after a reply on
// each endpoint: the reply joins the root's thread, under the root's review.
func TestThreadReplyLandsInTheRootsThread(t *testing.T) {
	for _, tc := range []struct {
		version, root string
	}{
		{"18.0.0", newSideRoot},
		{"17.0.0", newSideRoot},
		{"15.0.0", baseSideRoot},
	} {
		t.Run(tc.version, func(t *testing.T) {
			f := serveForgejo(t, tc.version, 3, tc.root)
			if err := threadReply(ftgt, "7", "3/10", "reply"); err != nil {
				t.Fatal(err)
			}
			got, err := reviewThreads(ftgt, "7")
			if err != nil {
				t.Fatal(err)
			}
			if len(got) != 1 || got[0].ID != "3/10" || len(got[0].Comments) != 2 {
				t.Fatalf("threads = %#v, want one thread 3/10 holding the reply", got)
			}
			if c := got[0].Comments[1]; c.Body != "reply" {
				t.Fatalf("reply = %#v", c)
			}
			f.neverResolves(t)
		})
	}
}
