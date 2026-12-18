package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"reflect"
	"strconv"
	"strings"
	"time"

	"spindrift.dev/launcher/internal/signalclient"
	"spindrift.dev/launcher/internal/signalwire"
)

// signalUsageReportTimeout bounds a usage report. The invocation has already
// failed, so a wedged socket must not hold it for the full
// signalclient.Timeout before the caller sees its rejected line.
const signalUsageReportTimeout = 5 * time.Second

// signalKinds is the verb list both usage failures name.
const signalKinds = "comment, pr-intent, issue-intent, thread-reply, issue, issue-search, status"

// runSignal posts one signal to the Box's Signal socket (ADR 0052, issue
// #3724), or reads with `signal issue <ref>` / `signal issue-search <text...>`.
// The kind is the route, and no flag names a destination: an issue number,
// branch or target is unrepresentable here, not merely ignored. The reads name
// what to read, never where to write; the host refuses any ref outside the
// Dispatch's tracker and any search label outside its fixed finding set.
//
// Bodies arrive on stdin or via -body-file, never on argv: a 64 KiB body would
// blow the argv cap, and argv is world-readable through /proc. -title and
// -type are short closed-vocabulary fields, so they stay flags.
func runSignal(args []string, stdin io.Reader, stdout io.Writer) int {
	if len(args) == 0 {
		return signalUsageFailure(stdout, "", "want one of "+signalKinds)
	}
	kind, rest := args[0], args[1:]

	switch kind {
	case "comment":
		fs := signalFlagSet(kind, stdout)
		bodyFile := fs.String("body-file", "", "file holding the body; empty or - reads stdin")
		if !parseSignalFlags(fs, rest, kind, stdout) {
			return 1
		}
		client, base, secret, err := signalclient.Target()
		if err != nil {
			return signalFail(stdout, err)
		}
		body, err := readSignalBody(*bodyFile, stdin)
		if err != nil {
			return signalFail(stdout, err)
		}
		return postSignal(stdout, client, base, secret, kind, rawFields(signalwire.Comment{Body: body}))

	case "pr-intent":
		fs := signalFlagSet(kind, stdout)
		title := fs.String("title", "", "pull-request title (required)")
		bodyFile := fs.String("body-file", "", "file holding the body; empty or - reads stdin")
		if !parseSignalFlags(fs, rest, kind, stdout) {
			return 1
		}
		if *title == "" {
			return signalUsageFailure(stdout, kind, "-title is required")
		}
		client, base, secret, err := signalclient.Target()
		if err != nil {
			return signalFail(stdout, err)
		}
		body, err := readSignalBody(*bodyFile, stdin)
		if err != nil {
			return signalFail(stdout, err)
		}
		return postSignal(stdout, client, base, secret, kind, rawFields(signalwire.PRIntent{Title: *title, Body: body}))

	case "issue-intent":
		fs := signalFlagSet(kind, stdout)
		title := fs.String("title", "", "issue title (required)")
		issueType := fs.String("type", "", "issue type: bug, enhancement or chore (required)")
		bodyFile := fs.String("body-file", "", "file holding the body; empty or - reads stdin")
		var dedup stringSliceFlag
		fs.Var(&dedup, "dedup", "site key for dedup, e.g. path/to/file.go:Symbol; repeat for more than one")
		class := fs.String("class", "", "the finding's class (every butler finding carries one); must be on CHORE_CLASS_LIST when that is set")
		var cites stringSliceFlag
		fs.Var(&cites, "cite", "a Tuning digest anchor the finding argues from; repeat for more than one; required when the Chore has a CHORE_INPUT digest")
		metric := fs.String("metric", "", "the metric slug the finding concerns; required when the Chore has a CHORE_INPUT digest")
		concurrence := fs.String("concurrence", "", "the reviewer subagent's one-line agreement (issue #3880); omit on dissent or if it never ran")
		patchFile := fs.String("patch-file", "", "file holding a unified diff (ADR 0057, issue #4072); omit unless the finding's class is on the host's CHORE_PATCH_CLASSES")
		if !parseSignalFlags(fs, rest, kind, stdout) {
			return 1
		}
		if *title == "" {
			return signalUsageFailure(stdout, kind, "-title is required")
		}
		if *issueType == "" {
			return signalUsageFailure(stdout, kind, "-type is required")
		}
		// Box-side only: the host never checks a finding's class against this
		// list at settle (its promotion/patch allow-lists stay the trust
		// gate), so this check exists to let the Box pick again in the same run.
		if classes := strings.Fields(os.Getenv("CHORE_CLASS_LIST")); len(classes) > 0 {
			if msg := classListViolation(*class, classes); msg != "" {
				return signalUsageFailure(stdout, kind, msg)
			}
		}
		// Box-side only, like the class check: a host-rendered CHORE_INPUT digest
		// reaches only a records- or alerts-scoped Chore, never a code Chore, so
		// its presence makes cites mandatory (issue #4952). Only the host knows
		// whether the Chore's findings carry a metric (a tuning finding does, an
		// alert finding has none), so CHORE_REQUIRE_METRIC makes that mandatory.
		if os.Getenv("CHORE_INPUT") != "" {
			if len(cites) == 0 {
				return signalUsageFailure(stdout, kind, "-cite is required: name at least one digest anchor the finding argues from")
			}
			if *metric == "" && os.Getenv("CHORE_REQUIRE_METRIC") != "" {
				return signalUsageFailure(stdout, kind, "-metric is required: name the metric slug the finding concerns")
			}
		}
		client, base, secret, err := signalclient.Target()
		if err != nil {
			return signalFail(stdout, err)
		}
		body, err := readSignalBody(*bodyFile, stdin)
		if err != nil {
			return signalFail(stdout, err)
		}
		var patch string
		if *patchFile != "" {
			if patch, err = readLimitedFile(*patchFile, "patch file"); err != nil {
				return signalFail(stdout, err)
			}
		}
		// dedupTerms/cites/metric/class/concurrence/patch stay omitempty so a
		// call without them keeps the wire body byte-identical to what it was
		// before these fields existed.
		return postSignal(stdout, client, base, secret, kind, rawFields(signalwire.IssueIntent{
			Title:       *title,
			Body:        body,
			Type:        *issueType,
			DedupTerms:  dedup,
			Cites:       cites,
			Metric:      *metric,
			Class:       *class,
			Concurrence: *concurrence,
			Patch:       patch,
		}))

	case string(signalwire.KindThreadReply):
		fs := signalFlagSet(kind, stdout)
		target := fs.String("target", "", "id of the review thread or summary being answered (required)")
		targetKind := fs.String("kind", "", "target kind: thread or summary (required)")
		disposition := fs.String("disposition", "", "addressed, declined or no-response-needed (required)")
		bodyFile := fs.String("body-file", "", "file holding the reply; empty or - reads stdin; required for declined, where it is the reason, and for addressed on a bot-only thread, where it is the evidence")
		if !parseSignalFlags(fs, rest, kind, stdout) {
			return 1
		}
		for _, f := range []struct{ flag, value string }{{"-target", *target}, {"-kind", *targetKind}, {"-disposition", *disposition}} {
			if f.value == "" {
				return signalUsageFailure(stdout, kind, f.flag+" is required")
			}
		}
		client, base, secret, err := signalclient.Target()
		if err != nil {
			return signalFail(stdout, err)
		}
		body, err := readSignalBody(*bodyFile, stdin)
		if err != nil {
			return signalFail(stdout, err)
		}
		return postSignal(stdout, client, base, secret, kind, rawFields(signalwire.ThreadReply{
			TargetID:    *target,
			TargetKind:  signalwire.TargetKind(*targetKind),
			Disposition: signalwire.Disposition(*disposition),
			Body:        body,
		}))

	case signalwire.IssueRoute:
		fs := signalFlagSet(kind, stdout)
		if !parseSignalFlagValues(fs, rest, kind, stdout) {
			return 1
		}
		if fs.NArg() != 1 {
			return signalUsageFailure(stdout, kind, "want exactly one issue ref: signal issue <ref>")
		}
		client, base, secret, err := signalclient.Target()
		if err != nil {
			return signalFail(stdout, err)
		}
		return getSignalIssue(stdout, client, base, secret, fs.Arg(0))

	case signalwire.IssueSearchRoute:
		fs := signalFlagSet(kind, stdout)
		state := fs.String("state", "open", "open or closed; the host refuses anything else")
		label := fs.String("label", "", "restrict to one finding label; the host refuses any outside its fixed set")
		if !parseSignalFlagValues(fs, rest, kind, stdout) {
			return 1
		}
		text := strings.Join(fs.Args(), " ")
		if strings.TrimSpace(text) == "" {
			return signalUsageFailure(stdout, kind, "want search text: signal issue-search [-state open|closed] [-label <finding label>] <text...>")
		}
		client, base, secret, err := signalclient.Target()
		if err != nil {
			return signalFail(stdout, err)
		}
		return getSignalIssueSearch(stdout, client, base, secret, text, *state, *label)

	case "status":
		fs := signalFlagSet(kind, stdout)
		if !parseSignalFlags(fs, rest, kind, stdout) {
			return 1
		}
		client, base, secret, err := signalclient.Target()
		if err != nil {
			return signalFail(stdout, err)
		}
		return getSignalStatus(stdout, client, base, secret)
	}

	return signalUsageFailure(stdout, "", "unknown signal kind; want one of "+signalKinds)
}

// classListViolation returns why class is not acceptable against the Chore's
// closed class list, or "" when it is on the list.
func classListViolation(class string, classes []string) string {
	valid := strings.Join(classes, " ")
	if class == "" {
		return "-class is required; pick one of: " + valid
	}
	for _, c := range classes {
		if c == class {
			return ""
		}
	}
	return fmt.Sprintf("-class %q is not on this Chore's class list; pick one of: %s", class, valid)
}

// parseSignalFlags parses rest with fs and routes a parse failure through the
// usage-failure path (report + final rejected line), except an explicit
// -h/-help, a request rather than a failure, which keeps the plain dump and
// exit 1 with no report. A leftover positional is a usage failure too: flag
// stops at the first non-flag, silently dropping every flag after it. On
// ok=false the caller must return 1 immediately.
func parseSignalFlags(fs *flag.FlagSet, rest []string, kind string, stdout io.Writer) (ok bool) {
	if !parseSignalFlagValues(fs, rest, kind, stdout) {
		return false
	}
	if fs.NArg() > 0 {
		reason := fmt.Sprintf("unexpected argument %q: this verb takes no positional arguments", fs.Arg(0))
		hasFlags := false
		fs.VisitAll(func(*flag.Flag) { hasFlags = true })
		if hasFlags {
			reason += "; quote a multi-word flag value"
		}
		signalUsageFailure(stdout, kind, reason)
		return false
	}
	return true
}

// parseSignalFlagValues is the parse half of parseSignalFlags, for a verb that
// takes positional arguments and checks their count itself.
func parseSignalFlagValues(fs *flag.FlagSet, rest []string, kind string, stdout io.Writer) (ok bool) {
	if err := fs.Parse(rest); err != nil {
		if !errors.Is(err, flag.ErrHelp) {
			signalUsageFailure(stdout, kind, err.Error())
		}
		return false
	}
	return true
}

func signalFlagSet(kind string, stdout io.Writer) *flag.FlagSet {
	fs := flag.NewFlagSet("signal "+kind, flag.ContinueOnError)
	fs.SetOutput(stdout)
	return fs
}

// signalUsageFailure reports a client-side usage failure (issue #3867) over
// the socket's diagnostics-only route, best-effort, and only then prints the
// final "signal ... rejected (usage): reason" line, so the report always lands
// before the line a caller may be tailing.
//
// kind is both the socket path and what the line names: "" means kindless
// (route /usage). An unrecognised kind word always passes "", so it is never
// sent over the wire or echoed in the line.
func signalUsageFailure(stdout io.Writer, kind, reason string) int {
	reportSignalUsage(kind, reason)
	if kind == "" {
		fmt.Fprintf(stdout, "signal rejected (usage): %s\n", reason)
		return 1
	}
	return printReject(stdout, kind, signalwire.Reject{Status: "usage", Reason: reason})
}

// reportSignalUsage posts a client-side usage failure to the socket's
// diagnostics-only route. It is best-effort and silent on every failure: a
// report must never mask the original usage error or change its exit code.
func reportSignalUsage(kind, reason string) {
	client, base, secret, err := signalclient.Target()
	if err != nil {
		return
	}
	reportClient := *client
	reportClient.Timeout = signalUsageReportTimeout

	// The host refuses an over-limit or invalid-UTF-8 reason outright, so the
	// wire copy is cut to fit; the printed line keeps the reason in full.
	if len(reason) > signalwire.MaxUsageReasonBytes {
		reason = reason[:signalwire.MaxUsageReasonBytes]
	}
	body, err := json.Marshal(signalwire.UsageReport{Reason: strings.ToValidUTF8(reason, "")})
	if err != nil {
		return
	}
	req, err := http.NewRequest(http.MethodPost, base+signalwire.UsagePath(kind), bytes.NewReader(body))
	if err != nil {
		return
	}
	req.Header.Set("Content-Type", "application/json")
	_, _, _ = signalclient.Do(&reportClient, req, secret)
}

func signalFail(stdout io.Writer, err error) int {
	fmt.Fprintln(stdout, "driver-exec signal:", err)
	return 1
}

// readSignalBody reads the body from bodyFile, or from stdin when it is empty
// or "-". Both sources are bounded the same way (readLimited), so a
// 1 GiB body-file errors exactly like over-limit stdin instead of landing in
// Box memory.
func readSignalBody(bodyFile string, stdin io.Reader) (string, error) {
	if bodyFile == "" || bodyFile == "-" {
		return readLimited(stdin, "stdin")
	}
	return readLimitedFile(bodyFile, "body file")
}

// readLimitedFile reads path through readLimited, so every file-sourced
// field (body or patch) is bounded before it reaches the socket.
func readLimitedFile(path, source string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", fmt.Errorf("read %s: %w", source, err)
	}
	defer f.Close()
	return readLimited(f, source)
}

// readLimited reads at most one byte past signalwire.MaxRequestBytes so
// an over-limit source is caught by length, not by silently truncating to
// the cap and letting the reject reason describe bytes the agent never sent.
func readLimited(r io.Reader, source string) (string, error) {
	b, err := io.ReadAll(io.LimitReader(r, signalwire.MaxRequestBytes+1))
	if err != nil {
		return "", fmt.Errorf("read %s: %w", source, err)
	}
	if len(b) > signalwire.MaxRequestBytes {
		return "", fmt.Errorf("%s: %d-byte request limit exceeded", source, signalwire.MaxRequestBytes)
	}
	return string(b), nil
}

// signalBody is one request's content fields under their wire names. The
// socket validates the bytes on receipt (ADR 0052), so the verb passes them
// unaltered. The value type is json.Marshaler so an array field like
// dedupTerms can share the map.
type signalBody map[string]json.Marshaler

// rawFields builds a signalBody from a signalwire wire struct, keyed by its
// json tags with encoding/json's omitempty rule, so the verb posts the same
// shape the socket and settle decode rather than a hand-built copy of it.
// Wire structs carry only string-kinded (named string types included) and
// []string fields; anything else panics.
func rawFields(v any) signalBody {
	rv := reflect.ValueOf(v)
	rt := rv.Type()
	out := make(signalBody, rt.NumField())
	for i := 0; i < rt.NumField(); i++ {
		name, opts, _ := strings.Cut(rt.Field(i).Tag.Get("json"), ",")
		fv := rv.Field(i)
		// Length checks live inside the cases so an unsupported kind reaches
		// the panic below, not reflect's own Len() panic.
		iv := fv.Interface()
		if fv.Kind() == reflect.String {
			iv = fv.String() // named string types (TargetKind) marshal as their text
		}
		switch x := iv.(type) {
		case string:
			if opts == "omitempty" && len(x) == 0 {
				continue
			}
			out[name] = rawString(x)
		case []string:
			if opts == "omitempty" && len(x) == 0 {
				continue
			}
			out[name] = rawStringSlice(x)
		default:
			panic(fmt.Sprintf("rawFields: %s.%s is %T, not string or []string", rt.Name(), rt.Field(i).Name, x))
		}
	}
	return out
}

// rawString marshals byte for byte, where encoding/json's own string encoder
// substitutes U+FFFD for invalid UTF-8. Laundering the bytes here would hand
// the socket a request the agent never wrote -- and one it would accept.
type rawString string

func (s rawString) MarshalJSON() ([]byte, error) {
	out := make([]byte, 0, len(s)+2)
	out = append(out, '"')
	// Byte-wise on purpose: ranging over a string yields U+FFFD for an
	// invalid byte, laundering exactly what this type must transmit.
	for i := 0; i < len(s); i++ {
		switch c := s[i]; {
		case c == '"' || c == '\\':
			out = append(out, '\\', c)
		case c < 0x20:
			out = append(out, fmt.Sprintf(`\u%04x`, c)...)
		default:
			out = append(out, c)
		}
	}
	return append(out, '"'), nil
}

// rawStringSlice marshals as a JSON array of rawString elements, so
// dedupTerms preserves each term's bytes the same way a single rawString
// field does.
type rawStringSlice []string

func (s rawStringSlice) MarshalJSON() ([]byte, error) {
	elems := make([]rawString, len(s))
	for i, v := range s {
		elems[i] = rawString(v)
	}
	return json.Marshal(elems)
}

// stringSliceFlag is a repeatable flag.Value: each -flag occurrence appends
// rather than replacing the previous one.
type stringSliceFlag []string

func (f *stringSliceFlag) String() string {
	if f == nil {
		return ""
	}
	return strings.Join(*f, ",")
}

func (f *stringSliceFlag) Set(v string) error {
	*f = append(*f, v)
	return nil
}

func printReject(stdout io.Writer, kind string, rej signalwire.Reject) int {
	fmt.Fprintf(stdout, "signal %s rejected (%s): %s\n", kind, rej.Status, rej.Reason)
	return 1
}

func postSignal(stdout io.Writer, client *http.Client, base, secret, kind string, payload any) int {
	body, err := json.Marshal(payload)
	if err != nil {
		return signalFail(stdout, fmt.Errorf("encode %s signal: %w", kind, err))
	}
	req, err := http.NewRequest(http.MethodPost, base+"/"+kind, bytes.NewReader(body))
	if err != nil {
		return signalFail(stdout, err)
	}
	req.Header.Set("Content-Type", "application/json")

	code, reply, err := signalclient.Do(client, req, secret)
	if err != nil {
		return signalFail(stdout, err)
	}
	if code < 200 || code > 299 {
		return printReject(stdout, kind, signalclient.DecodeReject(code, reply))
	}

	var rec signalwire.Receipt
	if err := json.Unmarshal(reply, &rec); err != nil {
		return signalFail(stdout, fmt.Errorf("decode %s receipt: %w", kind, err))
	}
	fmt.Fprintf(stdout, "signal %s accepted: %d bytes, %s, sequence %d\n", rec.Kind, rec.Bytes, rec.Hash, rec.Sequence)
	return 0
}

func getSignalStatus(stdout io.Writer, client *http.Client, base, secret string) int {
	st, rej, err := signalclient.FetchStatus(client, base, secret)
	if err != nil {
		return signalFail(stdout, err)
	}
	if rej != nil {
		return printReject(stdout, "status", *rej)
	}
	// Declaration order, not accept order: a stable listing lets an agent
	// diff two status calls.
	receipts := make([]signalwire.Receipt, 0, 2+len(st.IssueIntents)+len(st.ThreadReplies))
	if st.Comment != nil {
		receipts = append(receipts, *st.Comment)
	}
	if st.PRIntent != nil {
		receipts = append(receipts, *st.PRIntent)
	}
	receipts = append(receipts, st.IssueIntents...)
	receipts = append(receipts, st.ThreadReplies...)
	if len(receipts) == 0 {
		fmt.Fprintln(stdout, "no signals accepted")
		return 0
	}
	for _, r := range receipts {
		fmt.Fprintf(stdout, "%s %d bytes, %s, sequence %d\n", r.Kind, r.Bytes, r.Hash, r.Sequence)
	}
	return 0
}

// getSignalIssue prints the snapshot in the shape of the subject issue's ISSUE
// TEXT, so an agent reads a referenced issue the way it reads its own.
func getSignalIssue(stdout io.Writer, client *http.Client, base, secret, ref string) int {
	snap, rej, err := signalclient.FetchIssue(client, base, secret, ref)
	if err != nil {
		return signalFail(stdout, err)
	}
	if rej != nil {
		return printReject(stdout, signalwire.IssueRoute, *rej)
	}
	// A bare number reads as #N; a Jira key is already its own display form.
	head := snap.Ref
	if _, err := strconv.Atoi(head); err == nil {
		head = "#" + head
	}
	fmt.Fprintf(stdout, "%s %s\nstate: %s\n", head, snap.Title, snap.State)
	if len(snap.Labels) > 0 {
		fmt.Fprintf(stdout, "labels: %s\n", strings.Join(snap.Labels, ", "))
	}
	fmt.Fprintf(stdout, "\n%s\n", snap.Body)
	if len(snap.Comments) > 0 {
		fmt.Fprint(stdout, "\n## Comments\n")
		for _, c := range snap.Comments {
			fmt.Fprintf(stdout, "\n%s (%s): %s\n", c.Author, c.CreatedAt, c.Body)
		}
	}
	if snap.Truncated {
		fmt.Fprintf(stdout, "\n[truncated: issue exceeded %dKB or its comments could not be read]\n", signalwire.MaxIssueReplyBytes/1024)
	}
	return 0
}

// getSignalIssueSearch prints one line per hit, or a single "no matching
// issues" line.
func getSignalIssueSearch(stdout io.Writer, client *http.Client, base, secret, text, state, label string) int {
	reply, rej, err := signalclient.FetchIssueSearch(client, base, secret, text, state, label)
	if err != nil {
		return signalFail(stdout, err)
	}
	if rej != nil {
		return printReject(stdout, signalwire.IssueSearchRoute, *rej)
	}
	if len(reply.Issues) == 0 {
		fmt.Fprintln(stdout, "no matching issues")
	}
	for _, i := range reply.Issues {
		fmt.Fprintf(stdout, "#%s [%s] %s", i.Number, i.State, i.Title)
		if len(i.Labels) > 0 {
			fmt.Fprintf(stdout, " (labels: %s)", strings.Join(i.Labels, ", "))
		}
		fmt.Fprintln(stdout)
	}
	if reply.Truncated {
		fmt.Fprintf(stdout, "[results capped at %d hits or truncated titles; narrow the search to see more]\n", signalwire.MaxIssueSearchResults)
	}
	return 0
}
