# ecosystemtest corpus layout

`ecosystemtest` is the kit an Ecosystem Strategy's package calls from its own
tests. `Run` replays a corpus of Target-repo trees through the registry
pipeline's stages in order and checks each stage's output against the golden
beside the case. It takes an `ecosystem.Strategy` and a directory, never the
registered list, so a Strategy proves itself over its own corpus, plus the
neighbour Strategies a case names, which the caller resolves.

A corpus directory holds one subdirectory per case. A stage the Strategy does
not take part in has no golden and is skipped; a stale golden for one fails.
Importing the package from non-test code pulls in `testing`; only `_test.go`
files should do so.

## Case inputs

- `repo/`: the Target-repo tree, with its committed registry config.
- `stores/<credresolver key>`: optional operator credential store files (for
  example `stores/netrc`).
- `routes.toml`: optional operator routes file. Route resolution reads it
  instead of discovery's rendered output.
  - One the parser refuses is pinned in `routes.golden.json`, and the stages
    that consume the resolved routes (path-set, binding, bindings summary,
    rewrites, lockfile filter) have no golden. Classification and the lockfile
    scan still run.
  - A top-level `binding = "intercept"` there switches the case to Intercept
    Binding (ADR 0079): the binding golden holds only the inert env-ref
    placeholders, the bindings summary and lockfile filter stages have no
    golden, and the rewrites stage runs the Intercept handler, which passes
    bodies through.
- `env.json`: optional JSON object of string to string, the prior environment
  the binding and bindings summary stages read (default empty).
- `case.json`: optional JSON object, unknown keys refused.
  - `rows`: the names of neighbour Strategies replayed beside the primary
    Strategy. Naming the primary Strategy too fixes its place in the order, as
    registration order does in production; otherwise it comes first.
  - `port`: the Forwarder port the binding and rewrites stages render against
    (default `bindregistry.ForwarderPort`). The lockfile scan and bindings
    summary run production code on the fixed `ForwarderPort`, so `port` does
    not reach them.
  - `probe`: the stubbed discovery probe's response, an object of
    `www-authenticate` and `headers` (string to string) read by the live
    probe's parsing and then filled from a matched Host profile. Absent, the
    probe answers bearer for every host and no profile is consulted.
- `upstream/<match-host>/<path>`: optional upstream response bodies the proxy
  rewrites (stage 8).

## Stage goldens

1. `classification.golden.txt`: the lockfile classification, empty when no
   lockfile matches.
2. `lockfile-scan.golden.txt`: the warnings for a tracked lockfile still naming
   the Forwarder URL, empty when none does.
3. `discovery.golden.toml`: the routes file discovery proposes.
4. `routes.golden.json`: the resolved routes, or `{"refused": <error>}`.
5. `pathset.golden.json`: `{"derived": the in-tree path-sets, "enforced": each
   route's enforced paths and tagged subtrees}`.
6. `binding.golden.json`: the env exports, home config and in-tree rewrite
   (under Intercept, `{"binding":"intercept"}` and the placeholders).
7. `summary.golden.txt`: what bindings mode prints for those routes.
8. `rewrites.golden.json`: the proxy's responses for the upstream bodies.
9. `lockfile-filter.golden.txt`: each tracked identity lockfile smudged to the
   Forwarder and cleaned back. A lockfile naming no Forwarder URL that does not
   round-trip fails the stage.
