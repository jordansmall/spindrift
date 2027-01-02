# Security Policy

## Reporting a vulnerability

Please report security issues privately through GitHub's **[Report a
vulnerability](https://github.com/jordansmall/spindrift/security/advisories/new)**
(Security → Advisories) rather than opening a public issue. We aim to acknowledge
a report within a few days and will coordinate a fix and disclosure timeline with
you.

Because spindrift dispatches agents in response to GitHub labels and pushes
their output with a repo-write token, please flag anything that could let an
unprivileged party trigger a dispatch, widen the token's blast radius, or reach
the host from inside a Box.

## Supported versions

spindrift is pre-1.0; security fixes land on `main` and in the next tagged
release. Consumers pin the harness by flake input, so **the operator upgrades by
moving that input to the new tag** — run the latest release.

## Threat model

spindrift's job is to run a headless agent with `--dangerously-skip-permissions`
over issue text **anyone can write**, so it treats the issue body and every
comment as untrusted, adversarial prompt input. The design doesn't try to filter
that input — it bounds what the agent can do with it. The first three ideas
below carry that isolation; the fourth guards against a separate risk (the
Driver leaking its own secrets, not an adversarial issue). The full
rationale is in [`docs/reference.md`](docs/reference.md#threat-model).

- **The Box is the isolation boundary.** Each issue runs in a disposable
  container with a fresh clone, no forge token, and no host access. That is what
  makes `--dangerously-skip-permissions` safe: the agent can do anything it
  likes, but only inside the box, and holding no forge credential. Prompt
  injection is therefore inherent to the design, not a bug to patch — reading the
  issue *is* the job.
- **Under Intercept Binding the Box CA is narrow and short-lived.** A routes
  file whose `binding` is `intercept` makes the launcher create one certificate
  authority per Box, so the toolchain can keep each registry route host's real
  name while the Registry proxy terminates TLS for it. Config Binding Boxes get
  no CA. The CA's private key lives only in launcher memory: it is never
  written to disk, passed in env or argv, or handed to the Box, which receives
  the public root certificate alone. The CA is name-constrained to the route
  hosts and their subdomains, so a certificate it issues is rejected for any
  other site: the unconstrained root's key is dropped as soon as it signs the
  name-constrained intermediate, and only that intermediate signs leaf
  certificates. It is valid for at most 24 hours and is discarded at Box exit,
  when the Box's Registry proxy closes, after which it can issue nothing. Only
  the route hosts are intercepted; all other traffic leaves the Box directly,
  unseen by the launcher. See
  [`docs/reference.md`](docs/reference.md#intercept-binding).
- **The label is the launch button.** Applying the dispatch label (`agent-trigger`
  / `ready-for-agent`) is the authorization step, and GitHub gates it behind the
  triage role. The trust boundary is the label, not the issue or comment author —
  once labeled, the body and **every comment from any GitHub user** feed the agent
  as prompt input. Treat every label-applier as a trusted operator. Third-party
  comments reach the agent only as listed, attributed comments (the github
  and forgejo adapters' and the jira Connector's comment listers); no adapter folds a third-party
  comment into the issue body (the local adapter's body-inlined thread is
  written only by the launcher and the Box). The launcher drops comments a
  maintainer has minimized on GitHub from the transcript it renders, but
  that is a mitigation for that transcript only: the agent still fetches
  parent and linked issues itself, through the host-answered issue verb,
  minimized comments included. A vetted-transcript filter
  (#382, not yet active) will keep only comments from a GitHub `OWNER`,
  `MEMBER`, or `COLLABORATOR`; Forgejo and Jira cannot attest a commenter's
  standing, so their comments will count as untrusted (fail closed). Under
  [ADR 0080](docs/adr/0080-a-re-dispatch-reads-the-open-prs-review-threads-and-answers-them-in-thread.md),
  when a Consumer opts in (`PR_REVIEW_FEEDBACK`), a re-dispatch of an
  issue with an open agent PR also feeds that PR's unresolved review threads
  and review summaries to the agent, from **any reviewer**, as quoted,
  untrusted input. The label vouches for them as it does for issue comments,
  and #382's filter will cover both. An inline thread arrives pinned to a
  code line and phrased as a change request, a sharper injection vector than
  an issue comment. The hidden `<!-- spindrift-thread-reply -->` marker that
  tells spindrift it already answered a thread is spoofable: a human comment
  that copies it makes its thread read as awaiting reviewer until someone
  comments again. By default, threads only automated reviewers have
  commented on are dropped. Turning on `PR_REVIEW_BOT_FEEDBACK`
  ([ADR 0082](docs/adr/0082-automated-reviewers-are-read-only-on-opt-in-as-claims-to-verify.md))
  is the Consumer's trust grant for the reviewer Apps installed on the repo:
  those bot-only threads reach the agent as untrusted input, vouched for by
  that grant. `github-actions` stays excluded even then, because it relays
  whatever a workflow posts. See the [Threat
  model](docs/reference.md#threat-model).
- **Secrets can be sourced from a vault instead of left in plaintext, and
  the Box is hardened against self-inflicted reads.** `<SECRET>_CMD` (e.g.
  `GH_TOKEN_CMD="rbw get spindrift-pat"`) is the preferred way to supply
  every secret — it fetches from an operator-controlled command
  at launch and holds the value only in Launcher memory, so `harness.env` is
  expected to hold fetch recipes rather than live credentials. Under
  the claude Driver, two always-on `PreToolUse` hooks then close the loop
  inside the Box, not operator configuration: one rewrites every Bash call
  to `unset` every Driver credential variable (`ANTHROPIC_API_KEY`,
  `CLAUDE_CODE_OAUTH_TOKEN`, and the rest of `agent/credential-vars`)
  before it runs, so a spawned subprocess never inherits a credential
  in the first place, and the other denies any
  `Read`/`Bash`/`Edit`/`Write` call targeting a known credential path
  (`~/.claude/.credentials.json`, `**/.env`, `~/.config/gh/hosts.yml`) —
  both enforced independently of `--dangerously-skip-permissions`. The
  opencode Driver never reads Claude Code's hooks; a baked plugin runs the
  path deny on its `bash`, `read`, `edit` and `write` calls and the scrub on
  `bash`, with an opencode permission config denying the same paths as a
  floor. A Target repo's own opencode config can widen parts of that floor
  but not the plugin's refusal; a Target repo's own opencode plugin runs in the Driver
  process and could still rewrite a call after the guards ran, and if
  opencode cannot import the baked plugin it runs without it. The Driver
  also pins opencode's formatters and LSP servers off, so a Target repo
  cannot start them with the full environment; a local MCP server the repo
  defines still inherits it, credentials included. See [Secret exposure
  model](docs/reference.md#secret-exposure-model).

The secrets bullet above targets a different threat than the first three:
**self-inflicted context contamination**, not adversarial exfiltration. The
Driver has, in observed practice, read secret-bearing files into its own
context despite being told not to — and once a secret is in the transcript
it is effectively leaked, because there is no output redaction. These
controls stop the Driver from putting a secret in its own context in the
first place; they make no claim about a compromised Box exfiltrating data
over the network. No forge token reaches the Box (issues #6900 and #6901
removed the `read-write` Box that held one), so `GH_TOKEN` is no longer a
residual there. See [Secret exposure
model](docs/reference.md#secret-exposure-model) for the full story.

The jira Connector performs four writes, each under `/rest/api/2`: a workflow
transition (`POST /issue/{key}/transitions`), a label edit (`PUT
/issue/{key}`), a comment (`POST /issue/{key}/comment`), and an issue create
(`POST /issue`). Its credential needs Jira's Transition Issues, Edit Issues,
Add Comments, and Create Issues project permissions, plus Browse Projects for
its reads. Its Route table admits those writes as subtree Routes (`PUT` and
`POST /rest/api/2/issue`), which also admit `POST` to other issue paths
(`/issue/bulk`, and `notify`, `attachments`, `worklog`, `remotelink`, and
`watchers` under `/issue/{key}`); `PUT` to `/issue/{key}/assignee`,
`/issue/{key}/comment/{id}`, `/issue/{key}/properties/{prop}`, and, on Jira
Cloud, `/issue/archive` and `/issue/unarchive`; edits to any field through
`PUT /issue/{key}`, since Jira has no label-only endpoint; and writes to issues
in any project the credential reaches. No Route can bound the project: a `*`
matches a whole segment, so it cannot pin a key's `PROJ-` prefix; an issue path
also accepts a numeric issue ID; and an issue create names its project in the
request body. Exact Routes could close the `/issue/{key}/...` subresource
surplus, but not the archive siblings, the any-field edit, or the
cross-project reach.

Spindrift never resolves a PR review thread ([ADR
0080](docs/adr/0080-a-re-dispatch-reads-the-open-prs-review-threads-and-answers-them-in-thread.md)
point 7), but that is Connector code policy, not a Route bound. The forgejo
Connector's `/pulls` and `/issues` write Routes are exact, so the host refuses
resolving a thread and submitting an approving review. So are the github
Connector's REST write Routes, except `DELETE /git/refs/heads`, which stays a
subtree root: its `/pulls` Routes refuse REST review creation, and
`POST /graphql` admits only declared documents, none of which resolves a
thread or submits a review. Exact Routes are ADR 0073's issue #8180
amendment.

Deploying safely rests on a few operator-side prerequisites the harness cannot
enforce for you — `spindrift doctor` preflights connectivity, token validity, and
labels, but these are on you:

- **Branch protection is required, not a nicety.** The token needs Contents RW to
  push its `agent/issue-N` branch, and that same scope permits pushing straight to
  the base branch. Without branch protection **the harness is not safe to
  deploy**: block direct pushes, require CI status checks, and **do not** require
  an external approving review — a bot can't approve its own PR, so that rule
  deadlocks self-merge. Branch protection needs a public repo or a paid plan; do
  not point the harness at a private repo on GitHub Free.
- **Use a fine-grained single-repo PAT.** The token is host-only (the Launcher
  and the github Connector use it; the Box never holds it). A broadly-scoped or
  multi-repo token lets a stolen host token, or a misbehaving Connector, write
  to every repo it reaches. Restrict it to the one Target repo with the
  permissions in the
  [token permission table](docs/reference.md#github-token-permissions).
- **Workflows:RW is off by default and is escalated trust.** Agent PR branches
  live in-repo, so `pull_request` events run with repository secrets; with
  Workflows:RW the Launcher pushes an injected agent's `.github/workflows/*`
  commits, which can rewrite CI to auto-pass checks or exfiltrate those
  secrets. Grant it only for an issue that edits `.github/workflows/*`.
- **The launcher owns the merge, the Box never does — by contract, not by
  default enforcement.** A Box implements and returns a bundle; the host
  launcher pushes it, makes the CI-green decision and applies `MERGE_MODE`.
  The Box holds no forge token at all (`BOX_FORGE_AND_ISSUE_ACCESS=read-only`
  is the only mode, issue #6901, and the Box token knobs are removed, issue
  #6902), and its image ships no forge CLI (`gh`, `fj`), so it cannot push,
  open a PR, merge, comment, or make an authenticated forge read, regardless
  of what a repository ruleset does or doesn't enforce. Two-actor separation, which
  used to cap the blast radius of a token a `read-write` Box held, is retired
  (see [its note](docs/reference.md#two-actor-separation-retired)). It clones
  a mirror the launcher fetched host-side and reads issues through
  host-answered verbs; the launcher performs every write host-side with its
  own token, the same host-mediated model
  `CODE_FORGE=local`/`ISSUE_TRACKER=local` already use. See [Read-only
  Box](docs/reference.md#read-only-box-box_forge_and_issue_accessread-only).
- **The macOS build fallback is pinned by digest.** When there's no Linux builder,
  `spindrift build` builds the image in an ephemeral Nix container with the working
  tree bind-mounted read-write; that container image is pinned by SHA-256 digest,
  not a floating tag, as a supply-chain measure. Keep it pinned if you override it.

## Out of scope

- **Prompt injection into the agent is inherent, not a vulnerability.** The
  mitigation is container isolation and a Box that holds no forge token (see
  [GitHub token permissions](docs/reference.md#github-token-permissions)), not
  content sanitization. Reports that the agent "followed instructions in an
  issue" describe the design; reports that it did so *outside* the Box, or that
  the Box reached or wrote forge state *beyond* what the Launcher applies, are
  bugs.
- **Operator secrets and host configuration.** `harness.env` is expected to
  hold fetch recipes (`<SECRET>_CMD`) rather than live credentials — see
  [Secret exposure model](docs/reference.md#secret-exposure-model) — but the
  plaintext direct-value and `--<secret>-file` forms remain fully supported.
  Either way, protecting that file, the host, and the credentials it
  references or contains is the operator's responsibility.
- **Misconfiguration the prerequisites above warn against** — an over-scoped
  token, missing branch protection, or a Workflows:RW grant to an untrusted issue.
  The harness documents and (where it can) preflights these; it cannot override an
  operator who opts out.
- **The Driver's model behavior.** What the agent CLI or its model chooses to do
  with a well-formed prompt inside a correctly-scoped Box is not a spindrift
  boundary.
