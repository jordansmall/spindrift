# The single source of truth for spindrift's subcommands (issue #1575).
# lib/renderers.nix renders it into cmd/launcher/subcommands_gen.go and
# nix/checks/schema-drift.nix guards that against drift. Each name must
# match a verbHandlers key (cmd/launcher/main.go); the hidden
# __complete-issues verb is undocumented and absent from both tables.
[
  # List order is display order.
  {
    name = "dispatch";
    usage = "[--no-build] [--yes] [--continuous] [issue...]";
    doc = "dispatch agents in waves; an issue list dispatches exactly those (bypasses label/barrier gates)";
    # Issue #556 scopes positional issue-number completion to dispatch,
    # preview, and recover. lib/renderers.nix derives the renderer and
    # schema-drift gate list from this field (issue #1603).
    dynamicIssueCompletion = true;
  }
  {
    # research shows an issue list in its usage but has no
    # dynamicIssueCompletion: it drains agent-research, a different queue
    # (issue #556).
    name = "research";
    usage = "[--no-build] [--yes] [--continuous] [--self-contained] [issue...]";
    doc = "advise-only research dispatch: drains agent-research (or an issue list) and posts a verdict comment; never merges, never promotes";
  }
  {
    # butler shows no issue list at all: --chore names one Chore, never an
    # issue selection (ADR 0056, issue #3875); omitted, it picks the first
    # due BUTLER_CHORES entry itself (issue #3877).
    name = "butler";
    usage = "[--chore <name>] [--no-build]";
    doc = "one-shot butler sweep of the first due opted-in Chore (BUTLER_CHORES order), or only the one named by --chore, else no work: claims its Ledger, runs one read-only Box, and files findings; promotes a finding or opens a patch PR for it only through opt-in host-side gates (both off by default)";
  }
  {
    # security mirrors butler: --source names one Security source, never an
    # issue selection (ADR 0083); omitted, it picks the first due
    # SECURITY_SOURCES entry itself.
    name = "security";
    usage = "[--source <name>] [--no-build]";
    doc = "one-shot security sweep of the first due opted-in source (SECURITY_SOURCES order), or only the one named by --source, else no work: claims its Ledger, runs one read-only Box that triages the source's forge alerts, and files findings; refuses when SECURITY_SOURCES is empty";
  }
  {
    name = "preview";
    usage = "[issue...]";
    doc = "dry-run: show what dispatch would pick up, in order";
    dynamicIssueCompletion = true;
  }
  {
    name = "demand";
    usage = "[--include-stranded] [--answer-cache]";
    doc = "print one JSON record of how many issues each kind would take now, then exit; --include-stranded also counts stranded agent-in-progress issues in the recover count; --answer-cache replays answers the tracker or forge says are unchanged, and Security sources not yet due, from .spindrift/demand-answer-cache.json";
  }
  {
    name = "build";
    usage = "";
    doc = "realize the agent image without running any agent";
  }
  {
    name = "recover";
    usage = "[issue | --include-stranded]";
    doc = "run the merge gate for one issue; with none, recover one eligible agent-failed issue; --include-stranded (no issue) also adopts stranded agent-in-progress issues";
    dynamicIssueCompletion = true;
  }
  {
    name = "doctor";
    usage = "[--verbose|-v] [--butler] [--research] [--security] [--require-runtime] [--require-cgroup-delegation] [--runtime-only]";
    doc = "check configuration validity, forge credentials, repository connectivity, and label presence; distinct exit code per failure class (see docs/reference.md); also stops orphaned Connector sandboxes";
  }
  {
    name = "reconcile";
    usage = "";
    doc = "bookkeeping sweep: record PRs merged after settle for stats; on a local tracker, also close issues whose recorded landing PR merged";
  }
  {
    name = "late-merges";
    usage = "";
    doc = "record PRs merged after settle for stats, at most once per 15 minutes across processes sharing the directory; exits non-zero only when the sweep could not run";
  }
  {
    name = "stats";
    usage = "[--json] [--reingest] [--root <dir>]... [--since <time>] [--kind <kind>] [--include-inferred=false] [--by <dimension>[,<dimension>...]]";
    doc = "summarise Dispatch cost per pass role from the logs under .spindrift (notional API-equivalent USD), across one or more --root checkouts; --json emits one Dispatch Record per line";
  }
  {
    name = "registry";
    usage = "discover <repo-dir> <routes-file> [--force]";
    doc = "discover registry routes from a Target repo checkout and write the routes file (ADR 0045)";
  }
  {
    name = "connectors";
    usage = "accept [<baseline-file>]";
    doc = "write every Connector's current grant (Routes, credential, scheme, base, Git remote, axes) into the Route baseline file, default ./spindrift-connector-routes.json (ADR 0073)";
  }
]
