# The bwrap Box gets in-box nix from an ephemeral overlay store

[ADR 0018](0018-writable-store-self-test-mode.md) closed the in-box
`nix flake check` gap for OCI runners and declared the bwrap runner out of
scope: bwrap "binds the host's `/nix/store` read-only directly into the
sandbox ... there is no writable container layer to isolate a self-test
write into," so "making the bwrap store writable would mean writing into
the *host's* real `/nix/store`." That objection was correct about the
mechanism available at the time and wrong about the conclusion. bubblewrap
0.9+ can stack an overlay whose upper layer is a tmpfs, which yields
exactly the ephemeral writable layer ADR 0018 said bwrap lacked — the host
store stays read-only underneath and untouched.

The gap is also larger than writability. A bwrap Box carries `nix` on PATH
(it is in `agentEnv` whenever `nixInBox` is on) but has no `/etc/nix/nix.conf`,
no `/nix/var`, and therefore no store database at all: those are baked by
`lib/image.nix` into an image the bwrap runner never builds. In-box nix
under bwrap is not merely read-only today, it is non-functional. This ADR
makes it work, and settles the surrounding runtime posture that a
first-class bwrap Box needs.

The decision set:

- **The writable store is a tmpfs overlay, never a host-store write.**
  `--overlay-src /nix/store --tmp-overlay /nix/store` presents the host's
  store as a read-only lower with an ephemeral tmpfs upper. New paths the
  Box substitutes or builds live in that upper and die with the sandbox.
  This preserves both properties ADR 0018 relied on — no shared mutable
  state, ephemeral by construction — so its rejection of a host-store bind
  mount stands unchanged; only its claim that bwrap has no alternative is
  superseded.

- **The store database is a VACUUMed snapshot of the host's, overlaid per
  Box.** `build` copies `/nix/var/nix/db/db.sqlite` to an
  agent-owned, VACUUMed snapshot, once per host-DB version (issue
  #6072); each Box gets a tmpfs `/nix/var` with that snapshot as an
  overlay lower. Overlaying the host's `/nix/var`
  directly does not work and cannot be made to: `big-lock` is root-owned
  mode 0600 and `profiles/per-user` needs a chmod, and in bwrap's user
  namespace host root maps to an unmapped `nobody`, so both are EPERM for
  uid 1000. Seeding only the declared closure roots (the `closureInfo`
  registration `lib/image.nix` uses) was rejected for a different reason:
  the host's paths are physically present on the lower but would be
  DB-invalid, so nix would re-substitute from the network what is already
  on local disk — discarding the reuse that makes bwrap worth having.

- **The knobs mirror the OCI path exactly.** `nixInBox` gates the
  synthesized nix.conf and the DB snapshot over a read-only store —
  enough for `nix develop` and `nix eval` against host-present paths.
  `nixStoreWritable` adds the overlay on top. One mental model across both
  runtimes, and a Consumer's existing configuration means the same thing
  under either.

- **nix.conf, passwd, and group are single-sourced in nix.** The bwrap
  runner binds store paths produced by the nix layer rather than writing
  its own copies. This retires an existing duplication — the passwd/group
  content was spelled out both in `lib/image.nix` and as Go string
  constants in the bwrap adapter — instead of adding a third.

- **A bwrap Box gets its own network namespace by default.** bwrap alone
  shares the host's, so a Box can reach every service on the operator's
  loopback; rootless podman cannot. pasta closes this, but only with
  explicit flags — its defaults still splice guest loopback to the host's.
  The Box therefore runs under pasta with
  `-t none -T none -u none -U none --no-map-gw`, which is podman parity,
  and which finally makes the pre-existing `BWRAP_UNSHARE_NET` knob usable
  (on its own it leaves the Box with no DNS).
  *Amended by issue #5981 (see the amendment below):* the five flags
  alone were not podman parity and leave the namespace unconfigured.

- **Resource containment is layered and best-effort, and never gates
  parallelism.** bwrap imposes no limits of its own, and `MEMORY_LIMIT`
  and the pids limit are silently inert under it today. Three portable
  layers replace that silence: nix.conf bounds `cores` (the dominant
  consumer — a Box's nix defaults to one job across all host cores);
  `prlimit --nproc` caps process count with no cgroup involvement; and
  where a writable delegated cgroup v2 subtree exists, the launcher
  creates a per-Box cgroup by writing the cgroup filesystem directly. That
  last layer deliberately does not shell out to `systemd-run` — the
  delegation is what is required, not the binary — and its absence warns
  rather than refuses. Concurrency is the operator's knob and is never
  reduced to compensate.

- **A bwrap Box is strictly ephemeral; nothing is retained on failure.**
  The OCI path keeps a failed container so a human can recover locally,
  but nothing in the launcher ever reads one — it is a manual affordance
  for a recovery path spindrift no longer depends on. The artifacts that
  matter already leave the Box by design: pass logs are host-side files
  under `.spindrift/logs/`, and under a read-only Box the Driver bundles
  its branch into the host-mounted `/outbox`, which the host-decided
  outcome (ADR 0039) already reads as evidence. Only work from a Box that
  died before bundling is lost, and that is replayable from the logs.

- **Missing prerequisites are tiered by consequence.** No pasta refuses to
  launch, because silently sharing the host's network namespace is the
  exposure this ADR closes. No unprivileged overlayfs refuses only when
  `nixStoreWritable` is set. No cgroup delegation warns and continues.
  `spindrift doctor` reports all three.

## Consequences

A bwrap Box's set of valid store paths is a function of the host's store
at snapshot time, so two operators' Boxes differ and neither matches a
built image. This is a real loss of reproducibility, but a smaller one
than it appears: the bwrap runner already binds the host's whole store
read-only, so the Box could always *read* those paths — the snapshot only
changes which of them nix trusts. Consumers who need the image's
reproducibility guarantee (ADR 0002) should use an OCI runtime, which
remains the default.

The snapshot is a point-in-time copy with no gcroot pinning it, so a host
`nix-store --gc` during a run can remove paths the Box's database still
believes are valid. This is accepted rather than solved (narrowed by the issue #5995
amendment below); pinning would make a Box hold host disk it should be
free to release. The drift runs the other way too: paths the host realises
after the snapshot are physically in the store lower but invalid in the
Box's database (see the issue #6072 amendment below).

Unprivileged bwrap maps exactly one uid, so a Box writes through its
writable mounts as the operator's own uid — rootless podman would use a
subuid range instead. This is intrinsic to the mechanism, not a flag we
declined to set, and the mitigation is to keep writable mounts minimal.

## Amendment (issue #3049): cgroup v2 pids.max is the sole process-containment layer, prlimit --nproc is removed

The "Resource containment is layered and best-effort" decision above named
three layers, one of which was `prlimit --nproc` capping process count "with
no cgroup involvement." That layer is now removed from the bwrap exec chain
entirely. Process containment for bwrap Boxes is cgroup v2 `pids.max` alone,
applied when a writable delegated cgroup v2 subtree exists (via
`provisionCgroup`, unchanged), with the same warn-and-degrade posture as
before when delegation is unavailable — its absence still warns rather than
refuses. nix.conf's `cores` bound is untouched; this amendment concerns only
the process-count layer, not the CPU layer.

The reason is that `RLIMIT_NPROC` — what `prlimit --nproc` sets — is
enforced per-UID across the *entire host*, not scoped to the Box's own
subtree: it counts every task the invoking UID owns anywhere on the host,
including threads, ambient desktop and dev workload included. On a host
with roughly 1200 ambient tasks already open under the invoking user, the
default `PIDS_LIMIT=512` made the very first clone in the wrapped exec chain
fail with EAGAIN ("Failed to clone process with detached namespaces:
Resource temporarily unavailable"), killing every Box launch on that host.
The bug was latent rather than immediately obvious: it only became
reachable once PR #3047 (forward PATH through the prlimit wrapper) made the
wrapper actually functional — before that fix, the wrapper either errored
earlier or was silently skipped whenever `prlimit` wasn't resolvable on
PATH, so this failure mode had never been exercised end-to-end.

An adaptive rlimit — reading the invoking UID's current task count at
launch and setting the rlimit to that count plus `PIDS_LIMIT`, rather than a
fixed value — was considered and rejected. It is racy at launch, since the
ambient task count can shift between the read and the `setrlimit` call, so
it cannot guarantee the Box the headroom it asks for; and, more
fundamentally, `RLIMIT_NPROC` is a per-UID budget, so concurrent Boxes
launched under the same UID would share one adaptive budget rather than
each getting its own — no choice of number can make a per-UID limit deliver
per-Box semantics. cgroup v2 `pids.max`, scoped to the cgroup subtree
itself rather than to the UID, is what makes correct per-Box containment
possible at all. OCI is unaffected by any of this: `--pids-limit` under
podman/docker is already cgroup-backed, was never subject to this bug, and
`PIDS_LIMIT` keeps the same meaning there. `spindrift doctor`'s
`bwrap-cgroup-delegation` row stays Advisory — its tier is unchanged — but
its remedy text now describes cgroup delegation as the sole containment
mechanism for `PIDS_LIMIT` under bwrap, not one of two.

## Amendment (issue #3272): a limit-write failure degrades only that limit, not the whole cgroup

`provisionCgroup` previously treated a failed `pids.max`/`memory.max` write,
or a malformed `MEMORY_LIMIT`, the same as failing to create the cgroup
directory at all: it removed the just-created dir and reported no cgroup,
so the Box lost cgroup identity entirely — `IsRunning`/`ListRunning`/`Reap`
(`Reap` was later removed, issue #4164), the `ErrAlreadyRunning` collision
guard, and Console's orphan detection all stopped seeing it, on top of
running that one limit uncapped. This
conflated two independent failures under one all-or-nothing response.

The real-world trigger is an ordinary systemd user session: the launcher's
own cgroup commonly has no controllers enabled in its
`cgroup.subtree_control`, so a delegated child subtree can still be created
(the directory write succeeds), but the `pids.max`/`memory.max` control
files either don't exist or reject a write with `permission denied` rather
than `no such file`. That is a missing controller, not a missing
delegation, and does not warrant discarding the cgroup itself.

`provisionCgroup` now keys success on directory creation alone. Once the
per-Box cgroup directory exists, it is kept regardless of what happens to
the individual limit writes: a failed `pids.max` write, a failed
`memory.max` write, or a malformed `MEMORY_LIMIT` each warn, name the
specific limit that is going uncapped, and continue — they no longer
remove the directory or short-circuit the other limit's write. `Run` moves
the Box's PID into `cgroup.procs` and later cleans the directory up
whenever the directory itself exists, independent of which limits landed.
Only a failure to find or create the directory in the first place still
degrades the box to no cgroup at all, per the original amendment above.

## Amendment (issue #3273): the per-Box cgroup anchors at the delegation root, not the launcher's own cgroup

`provisionCgroup` created the per-Box cgroup as a direct child of the
launcher's own cgroup. That location can never carry `pids.max`/
`memory.max`, for a structural reason rather than a permissions accident:
those control files only appear in a child once the parent enables the
corresponding controller in its own `cgroup.subtree_control`, and cgroup
v2 forbids enabling a controller on any cgroup that currently holds
processes — which the launcher's own cgroup always does, being the
launcher's own cgroup. So the requirement was unsatisfiable as written on
every host where the launcher runs as an ordinary process, and wrapping
the launcher in a delegated systemd scope does not help: the same
constraint just reappears one level down, at whatever cgroup now holds
the launcher.

This mattered more than it looked, because the #3049 amendment above made
cgroup v2 `pids.max` the *sole* process-containment layer for bwrap Boxes.
On a standard systemd user session, that meant bwrap Boxes ran with no
process containment at all — while `spindrift doctor`'s
`bwrap-cgroup-delegation` row reported the gap only as a permanently-failing
Advisory line, easy to read as a cosmetic warning rather than a total loss
of the containment layer that amendment made load-bearing.

The fix walks up from the launcher's own cgroup toward the cgroup root
and anchors the per-Box cgroup at the outermost ancestor this process can
still create a subdirectory in whose `cgroup.subtree_control` carries the
controllers the *configured* limits need — not both controllers
unconditionally, since the dogfood default disables `MEMORY_LIMIT` on
Linux, and demanding it anyway would reject a host that can enforce
`PIDS_LIMIT` perfectly well. Two explicit guards bound the walk to a
genuinely delegated subtree, rather than leaving it to be stopped
somewhere sane by an incidental permission failure. The root of the
unified hierarchy is never itself a selectable anchor: it is the init
system's tree top, never a delegation target. And if this process *can*
create a directory in that root, there is no delegation boundary anywhere
on the path — we are running as root, or on a hierarchy that is entirely
ours — so every candidate would pass the create probe on permission
alone; the walk resolves no anchor at all rather than picking one
arbitrarily high. An empty controller set resolves no anchor for a
related reason: no configured limit needs a controller, so no limit write
will ask for one and there is nothing to climb for. Neither guard fires
on an ordinary systemd user session, where the walk lands on the per-user
slice — which already enables the controllers and is owned by the
invoking user, while everything above it is root-owned, so no hardcoded
path or allowlist is needed to keep the climb from overshooting. This
reaffirms rather than revisits this ADR's existing choice to read and
write the cgroup filesystem directly instead of shelling out to systemd:
a walk needs no new dependency, and `systemd-run` would not work on a
non-systemd host either.

Where no ancestor qualifies — containers, non-systemd hosts, a
restrictive delegation — the anchor falls back to the launcher's own
cgroup, the pre-#3273 location, so the Box still gets cgroup identity and
tracking and only the individual limit writes degrade, per the #3272
amendment above. Warn-and-proceed is unchanged; nothing ever refuses to
launch over this.

Box discovery needed no change: `findCgroupDir` already walks the whole
cgroup filesystem for spindrift-owned directories instead of deriving a
path from the launcher's own cgroup, so a Box anchored above the
launcher's own session scope stays just as discoverable, and a leftover
cgroup from a crashed launcher stays just as reapable, without either
helper knowing where a given Box's anchor landed. This is also strictly
better than before: such a cgroup no longer disappears when the
launcher's own session scope goes away, since it now typically lives
above it.

`spindrift doctor`'s `bwrap-cgroup-delegation` probe asks the same
question a real launch asks, not a stronger one. It resolves *both* the
anchor and the controller files it checks for from the configured
controller set the runner itself resolves —
`CgroupControllers(memoryLimit, pidsLimit)`, handed to the same
`cgroupParentDir` seam `provisionCgroup` anchors through — instead of
probing a hardcoded memory-plus-pids pair. So the row it reports and the
containment a real launch gets can never disagree in either direction: on
a pids-only delegated host with `MEMORY_LIMIT` unset, doctor now reports
the row green exactly where the runner enforces `PIDS_LIMIT`, rather than
failing it over a `memory.max` no configured limit would ever write.

## Amendment (issue #2960): Reap no longer races a Box's own provisioning

`Run`'s cgroup provisioning is not one atomic step: `provisionCgroup`
creates the per-Box directory well before the PID that makes it "running"
is written. Between those two points sit a syscall-filter build, argument
assembly, and a blocking `flock` on the snapshot lock — not a short
window. For the whole span, the directory exists with an empty
`cgroup.procs`, which is exactly what `IsRunning` and `Reap` see for a
genuinely leftover, already-exited Box. Reap could not tell the two apart:
it read the directory, saw nothing running, and deleted it.

Deleting a mid-launch Box's cgroup directory out from under it is not
cosmetic. The Box keeps running with no `pids.max`/`memory.max`
enforcement for the rest of its life — the containment layer the #3049
amendment made load-bearing — and `IsRunning`/`ListRunning` report it as
never having run at all, for as long as it runs, since the directory they
would have found is gone.

The fix is an in-process provisioning guard on the adapter, not a change
to the directory or its contents. `bwrapAdapter` now refcounts box names
currently between `provisionCgroup` and the `cgroup.procs` write, in a
`provisioning map[string]int` guarded by the same `a.mu` that already
guards `running` — a refcount rather than a plain set so two concurrent
`Run` calls for the same name don't let the first's release unblock
`Reap` while the second is still provisioning. `Run` marks a name
provisioning immediately before `provisionCgroup` and clears it
immediately after the `cgroup.procs` write, via a deferred, idempotent
release so every early-return path in between — including a failed
`cmd.Start()` — still clears it. `Reap` checks this guard before its
`IsRunning` check and returns nil early for a name still provisioning,
leaving the directory untouched until the launch either completes or
fails on its own. `Reap` holds `a.mu` across this whole check-and-remove
— the provisioning check, `IsRunning`, `findCgroupDir`, and
`removeCgroupDir` — rather than releasing it after just the map read,
since dropping the lock in between would leave the same race open at a
narrower width; neither `IsRunning` nor `removeCgroupDir` takes `a.mu`
itself, so holding it here cannot deadlock.

Three alternatives were considered and rejected. Holding `a.mu` across
`provisionCgroup`, `cmd.Start()`, and the PID write would close the race
by serializing it away, but at the cost of serializing every concurrent
`Run` against a blocking `flock` and a fork/exec, and `Kill` also takes
`a.mu` and would stall behind it for the same span. A filesystem marker
was considered next, but not rejected as outright impossible: real
cgroupfs rejects creation of arbitrary regular files inside a cgroup
directory (only `mkdir` of sub-cgroups is supported), so the obvious
plain-file marker only works against the plain-directory fake the test
suite substitutes for real cgroupfs. Two variants that *are*
implementable on real cgroupfs were still not worth it here: a marker
sub-cgroup created with `mkdir` inside the per-Box directory adds a
second cgroup lifecycle to create, clean up, and reap-filter —
`findCgroupDir` and `IsRunning` would both have to learn to ignore it —
and an out-of-band state directory outside cgroupfs adds a second
source of truth that itself needs staleness handling after a launcher
crash, which is the very failure mode `Reap` exists to clean up. An
mtime-based grace window in `Reap` was also rejected: it would trade one
race for a time-fuzzed heuristic, and a window wide enough to cover a
slow launch would just as happily let a genuinely orphaned directory
survive a reap sweep.

This guard is in-process only, and that limitation is deliberate rather
than an oversight: a `Reap` issued from a *different* launcher process —
the cross-process case `findCgroupDir`'s whole-tree walk exists to serve
— cannot see this process's in-memory provisioning map, so a Box launched
by one launcher process could in principle still be reaped mid-launch by
a `Reap` call from another. In practice every in-tree `Reap` call today
is same-process: the only non-test caller in the tree is the OCI
adapter's own `Reap` call from `ociAdapter.Run`, and the `Runner.Reap`
interface method itself has no cross-process caller at all. The
in-process guard therefore covers every caller that exists today; the
cross-process case remains a latent gap that `findCgroupDir`'s
whole-tree walk makes reachable in principle, should a future caller
ever `Reap` a Box from a different process than the one that ran it.

Superseded in part by the issue #4164 amendment below: `Reap` is gone, and
the guard now protects `provisionCgroup`'s own leftover reclaim instead.

## Amendment (issue #4164): provisionCgroup reclaims a leftover cgroup dir; Reap is removed

`bwrapAdapter.Reap` never had a production caller, so the leftover it was
written to clean up — an empty `spindrift-<box name>` directory from a
launcher that died before `Run`'s deferred `removeCgroupDir` — was never
cleaned up at all. Box names are deterministic per issue, so the next
dispatch of that issue hit `EEXIST` at `provisionCgroup`'s `mkdir`, took
the no-delegation path, and ran with no `pids.max`/`memory.max`, on every
retry.

`provisionCgroup` now handles `EEXIST` itself, at the exact path
`cgroupDirForName` resolved. It removes the existing directory and retries
the `mkdir` once only when nothing can own it: `cgroup.procs` reads empty,
this `Run`'s own entry is the only one in the provisioning refcount, and no
sibling `Run` for the name is still tracked in `running` (whether its Box is
still live or has exited with its deferred removal not yet run). The check
and the removal happen under `a.mu`; the retried `mkdir` does not need it.
Any other case keeps the warn-and-degrade path. On real cgroupfs a resident
process also makes the `rmdir` fail with `EBUSY`, so a live Box's directory
is never removed even if the read races a PID write.

The provisioning guard from the #2960 amendment stays, with a new job: it
keeps this reclaim off a sibling in-process `Run`'s mid-launch directory,
which has the same empty `cgroup.procs` a leftover has. `Run` now releases
it in the same critical section that records the `running` entry rather
than immediately after the `cgroup.procs` write, as the #2960 amendment
describes, so a sibling's name is never left with neither a provisioning
count nor a `running` entry — a gap that matters once a failed write
can leave a live sibling's directory reading empty. Its cross-process gap
carries over unchanged: a second launcher process's mid-launch directory
is still reclaimable here, and the label claim is what keeps two launchers
off the same issue.

Calling `Reap` from `Run` was rejected. `Reap` returns early for a name
still provisioning, so it would have to run before `beginProvisioning`; it
resolves through `findCgroupDir`'s whole-tree walk, whose first match is not
necessarily the directory `provisionCgroup` is about to create; and it holds
`a.mu` across two such walks, a cost that would then sit on every launch.
With the reclaim local to `provisionCgroup`, nothing called `Runner.Reap`
through the interface, so the method is removed. The OCI adapter keeps its
exited-container removal as a private helper called from `ociAdapter.Run`,
and the bwrap and bwrap-build implementations are deleted.

## Amendment (issue #4815): the Box is cloned straight into its cgroup

`Run` used to write the Box's PID into `cgroup.procs` only after
`cmd.Start()` returned. By then pasta and bwrap may already have forked
their own children (the netns command and the sandbox's PID 1), and a
migration moves one process, never its existing descendants. A launcher
that lost that race left the whole sandbox in its own cgroup with no
`pids.max` or `memory.max`. The write still succeeded, so nothing warned.

`Run` now opens the per-Box cgroup directory before `Start` and starts the
child with `SysProcAttr.UseCgroupFD` (`CLONE_INTO_CGROUP`, Linux 5.7+), so
the Box is created inside its cgroup and every fork inherits the limits.
The setting merges into the `Pdeathsig` attribute rather than replacing it.
Where the kernel refuses the clone, `Start` fails, and because an
`exec.Cmd` starts only once, `Run` builds a fresh command without the flag
and starts that. The post-`Start` `cgroup.procs` write stays. It is a
same-cgroup no-op after a successful clone, and on the fallback path it is
the old best-effort migration, race included. A failed open of the
directory also degrades straight to that path. Both ways onto the
fallback print a warning, so a host that always refuses the clone is
visible rather than silently racy.

## Amendment (issue #5981): pasta configures the namespace only under --config-net

The "podman parity" claim above was wrong. The five hardening flags
(`-t none -T none -u none -U none --no-map-gw`) only close ports and the
gateway mapping. They do not make pasta set up the namespace it creates,
and the pinned passt release (2026_07_16) configures it only when asked
with `--config-net`. Without that flag the tap interface stays DOWN with no
address and no route. The Box had no egress, DNS through the
`--dns-forward 169.254.2.2` forwarder failed, and a Driver never reached
its Provider. Podman passes `--config-net` to pasta; the bwrap wrapper did
not.

`pastaFlags()` now passes `--config-net` alongside the hardened flags. It
stays out of `pastaHardenedFlags` on purpose, because it is namespace
configuration and not hardening, and that list still names exactly the five
flags. On NixOS 26.11 with bubblewrap 0.12.0, bare `pasta -f -- sh` showed
only `lo` configured. With `--config-net`, DNS resolves and HTTPS egress
returns 200, while host loopback and the host's own address stay
unreachable, so the isolation this ADR set out to keep is unchanged.

## Amendment (issue #5995): each closure generation's store artifacts are GC-rooted until the generation is reclaimed

The body's "accepted rather than solved" stance on garbage collection was
too broad. It holds for the paths the snapshot database merely references,
but not for the artifacts the Box mounts and executes from. The bwrap build
realizes the agent files, agent env, passwd, group, in-box `nix.conf` and
syscall filter with `--no-link`, so nothing roots them. The launcher input
document names them as plain strings, so the daemon's own GC root does not
reach them, and Nix's runtime-root scan of each process's `environ` under
`/proc` finds only the agent env (it is on the Box's `PATH`), never mapping
the bind-mounted `/agent` back to its store path. On a dogfood host with a
nightly `nix-collect-garbage --delete-older-than 30d`,
`nix-store --gc --print-dead` listed the live revision's agent files,
`nix.conf`, passwd and group while a Box ran from them. The OCI runner never
had this exposure, because images live in the runtime's own storage.

Each closure generation, the generation that scopes the nix-var snapshot
(issue #2680), now has GC roots over those artifacts: one
`nix build --out-link` per artifact path, at
`.spindrift/nix-gcroots/<generation>/artifact-<i>`, so a path that fails to
build leaves the others rooted. The directory is a sibling of
`.spindrift/nix-var-snapshot`, not inside it, because reclaim treats every
entry there as a generation and the run adapter binds the generation
directory into the Box. (Amended by issue #6072: the run adapter now mounts
only the generation's `db-<V>` child, never the generation directory itself,
so reclaim is the only reason left.)
`launcher build` registers the roots under the generation's shared snapshot
lock. The Box-only staleness hot-swap (ADR 0043) registers them too, for the
agent closure plus the passwd, group and syscall filter the daemon booted
with, even when the snapshot already exists.

Stale-generation reclaim drops the roots together with the snapshot, under the
same exclusive-flock liveness probe: never while a Box holds the generation's
shared lock, and never for the current generation. A root directory with no
snapshot, left by a crashed build or a nixInBox-off one, is reclaimed the same
way. Removing an out-link drops its indirect root. A failure to register
warns and degrades, like snapshot-lock degradation, and never fails the build.

Only the mounted artifacts are rooted. Store paths the snapshot database
references but the Box does not mount stay unrooted, so the point-in-time
race in the paragraph above still applies to them. A per-Box root added at
launch and removed at exit was rejected: it leaves the build-to-launch
window unrooted and needs its own crash cleanup.

The lock and the roots cover every bwrap Box, `nixInBox` on or off (issue
#5996). With it off there is no snapshot dir and no `/nix/var` overlay, only
the `<generation>.lock` file under `.spindrift/nix-var-snapshot` and the roots
dir. `launcher build` takes the lock and registers the roots either way, and
only the store-DB snapshot stays `nixInBox`-only. Run holds the shared lock for
the Box's whole life whatever the setting; only the snapshot-dir stat guard is
`nixInBox`-only. With it off, Run re-registers the generation's roots under its
held lock when a concurrent build's reclaim dropped them before Run locked
(there is no snapshot dir to stat-guard). Reclaim drops a lock-only
generation's roots and its lock file in the same pass. A `nixInBox`-off Box on
the flat path, with no generation, takes no lock: it has no root to protect.
The hot-swap hook (ADR 0069) now runs for `nixInBox`-off Consumers too,
skipping only the `VACUUM`.

## Amendment (issue #6004): the bwrap root's /bin matches the OCI image

The "knobs mirror the OCI path" parity extends to the root filesystem's
`/bin`. The OCI image links `agentEnv`'s `/bin` into the image root
(`buildEnv` `pathsToLink` in `lib/image.nix`) and sets `PATH=/bin`. The bwrap
root had no `/bin` at all, so anything that hard-codes `/bin` failed there:
`#!/bin/sh` shebangs such as the read-only `gh` shim and the push-guard hook,
libc `system()`, and the `/bin/bash` login shell in passwd.

The bwrap runner now read-only binds `agentEnv`'s `/bin` at `/bin`. It uses
the same per-Box `agentEnv` value that supplies the Box's `PATH`, so a
closure-generation swap moves both together and they cannot disagree.

## Amendment (issue #6008): a bwrap run prepares its own closure generation

The bwrap run adapter's `EnsureReady` realized nothing and only checked the
snapshot, so a run needed a prior `launcher build`. A Daemon that fetched a
tip with a new agent closure started its children on a generation nobody had
built: each failed in its first second and the failures tripped the breaker.
A build at Daemon restart cannot cover this, because the fetched tip moves
the closure between restarts.

`EnsureReady` now prepares the generation the way the OCI adapter loads an
image only when it is absent. It is warm, doing nothing and sending no
`image_build` records, when every realized store path and, with `nixInBox`
on, the snapshot's `db.sqlite` exist. Otherwise it realizes the closures and
writes the snapshot only if absent, under the `image_build` pair. Concurrent
cold starts serialize the snapshot write on a dedicated realize lock beside
the snapshot root, then re-check, so a loser skips the VACUUM. It is not the
per-generation lock a running Box holds shared for its lifetime, so a running
Box never blocks a sibling's readiness. `launcher build` takes neither the
realize lock nor the write-if-absent path: it still replaces the snapshot.
(Amended by issue #6101: `launcher build` now takes the same realize lock and
the same write-if-absent path, so it never renames over a snapshot a running
Box may mount.) (Amended by issue #8468: the run launcher also holds the
per-generation lock shared, for its own life.) (Amended by issue #8511: a
store-closure hot-swap moves that hold to the swapped-in generation.)

After a cold prepare the run path reclaims stale generations under the same
exclusive-flock liveness probe as `launcher build`. That departs from OCI,
which never deletes images: snapshots are about 100 MB each, share nothing,
and live in spindrift's own state directory, so without a reclaim on the run
path nothing would remove them. The warm path does not reclaim.

Reclaim can still remove the snapshot between readiness and launch. When
`Run` takes the generation's shared lock and finds `db.sqlite` gone, it
re-registers the GC roots and recreates the snapshot write-if-absent while
holding that lock, so reclaim cannot remove it again before the Box starts.
`--no-build` is unchanged: `IsReady` still fails when the snapshot is
missing and prepares nothing.

## Amendment (issue #6072): the snapshot is keyed on the host DB's version

A generation's snapshot was written once and reused for as long as its
closure stayed the same. The store, though, is a live `--overlay-src
/nix/store` lower, so every path the host realised after the snapshot was
physically in the Box but invalid in its database. One research Box counted
1985 of them. When in-box nix needed such a path (`nix store add-path` of a
content-addressed source, or a fixed-output derivation whose output already
sat there), it first tried to delete the "invalid" copy. That directory is
owned by host root, which is unmapped in bwrap's user namespace (it shows as
`UNKNOWN`, mode 555), so the chmod that makes it accessible for deletion
fails with EPERM (`error: fchmodat2 "/nix/store/...-source": Operation not
permitted`). Nix raises that as a fatal store error rather than a build
failure, so it aborts the whole `nix build` invocation even under
`--keep-going`, and independent derivations in the same invocation never
build. A path the host itself holds invalid is out of scope: no database sync
fixes it.

The snapshot is now keyed on the host database's version, `max(ValidPaths.id)`.
(Amended by issue #6101: the version is `(max(ValidPaths.id), count(*))`,
named `db-<max>-<count>`, so a host GC that deletes rows below the max also
gets a fresh snapshot; a legacy bare `db-<N>` is swept as superseded.)
Each version is its own directory,
`<root>/<generation>/db-<V>/nix/db/db.sqlite`, with its own shared lock,
`<generation>/db-<V>.lock`. A newer host database lands in a new directory, so
the lower a running Box mounts is never touched.

- `Run` resolves the host's current version at Box start and writes that
  version's snapshot if it is absent, with the same write-if-absent link that
  never replaces a file. It mounts the result as `/nix/var`'s lower and holds
  the version's lock for the Box's life, next to the generation lock.
- `EnsureReady`'s warm check requires the snapshot for the current version. A
  host database that has moved on is cold, so the cold path writes the new
  version and then reclaims. The hot-swap's `SnapshotGeneration` and
  `launcher build` write into the current version as well. (Amended by issue
  #6101: `launcher build` now installs only if absent, like `Run` and the
  hot-swap, so it never touches a snapshot a running Box mounts.)
- `--no-build`'s `IsReady` accepts any existing version, or a pre-#6072 flat
  `<generation>/nix/db/db.sqlite`, and prepares nothing. `Run` refreshes.
- A failed host version probe degrades to the newest existing `db-<V>`
  snapshot rather than failing the launch. A flat snapshot is never mounted
  (issue #6100): an older launcher's Box may mount it, so the build and `Run`
  remove it only once no Box holds the generation's lock, and refuse to write
  a version beside one that is still held. Three limits are accepted. An older
  launcher's build holding the generation's lock shared can create a flat
  `nix/` after the check, beside the `db-<V>` written next. While any
  current Box holds that lock, a flat `nix/` an older build writes cannot be
  retired, so every `Run` on the generation fails until those Boxes exit. And
  once a flat snapshot is retired, a host probe or VACUUM that then fails in
  the same build or `Run` leaves the generation with no snapshot, so
  `--no-build` fails until `launcher build` writes a `db-<V>`.
- Reclaim also sweeps superseded versions of every surviving generation, kept
  or held by a Box. It keeps the host DB's current version (the newest
  complete one when the probe fails) and removes the rest only under an
  exclusive non-blocking probe on each version's own lock. `Run` runs the same
  sweep once it holds its version, so a long-lived daemon, which reclaims only
  at bootstrap, does not keep one copy per host DB change.

The issue #6008 amendment's "write the snapshot only if absent" still holds,
now per version.

Rejected: topping up the missing registrations inside the Box with
`nix-store --load-db`. The per-Box upper is a tmpfs bwrap creates at start, so
the host cannot pre-seed it. The top-up would need a new in-Box startup hook
and a host-side diff of the store against the snapshot on every launch.

The cost is a VACUUM of a roughly 100 MB database, a few seconds, once per
host-database change rather than once per Box start.

## Amendment (issue #6095): paths the host realises while a Box runs

The #6072 snapshot is keyed on the host database's version as resolved once,
at Box start. A path the host realises afterwards is physically in the live
`/nix/store` lower but invalid in the Box's database again, with the same
unmapped-owner EPERM when in-box nix tries to replace it. The common case is
the daemon realising a fetched tip (#6008) that the Box then rebases onto: the
gate's eval-time flake source copies hit it, failing 63 gate jobs in one run.

The gate handles this in the Box, in two parts. Before evaluating, and only
when the store database is writable, it finds top-level `*-source` store
entries that are invalid in the database, hashes each as a NAR, and registers
it with `nix-store --load-db` only if `nix-store --print-fixed-path
--recursive sha256` of that hash and the path's name reproduces the path. That
proves the entry is content-addressed with no references, so the NAR hash and
size are all a registration needs. A full scan was rejected as too costly (346
invalid paths, 3.7 GB in one Box); `-source` entries are what eval fails on,
and a rerun costs under a second. After the run, any `fchmodat2 ... Operation
not permitted` in an eval error or build log makes the gate print one line
naming the paths and saying the host realised them after the Box started.

This differs from the rejected top-up above in what it needs. There is no
startup hook and no host-side diff of the store against the snapshot: the gate
registers lazily, in the Box, only the paths whose content it can verify
itself. `nix-store --register-validity` was rejected because it canonicalises
metadata, so it would try to chmod and lchown the host-owned directory and hit
the same EPERM; `--load-db` records the hash and size without touching the
path.

Input-addressed outputs and flat-hash fetches stay out of scope. Their
references and content cannot be verified from inside the Box, so registering
them blindly could poison the database. The gate diagnoses them instead, and
the remedy is a fresh Box (whose snapshot is taken at its own start) or
leaving the check to CI.

### Serialised against host GC (issue #6163)

The writable-database guard does not mean "this is a Box": a single-user host
whose operator owns `/nix/var/nix/db` passes it too, and there an invalid
`-source` path is most likely one a running `nix-collect-garbage` has just
invalidated and is about to delete. `--load-db` takes no temp root and no GC
lock, so registering it would leave a valid row with no path behind it. The
registration therefore holds a shared `flock` on Nix's own
`$NIX_STATE_DIR/gc.lock`, which the collector holds exclusively for its whole
run, across the listing, hashing and `--load-db` calls, and releases it before
eval. It waits at most `GATE_GC_LOCK_WAIT` seconds (default 30), then skips
registration with one `gate:` line. In a Box the lock lives in the Box's own
`/nix/var` and is uncontended, so the #6095 behaviour is unchanged.
Restricting the step to a Box was rejected: no reliable in-Box signal exists
(`NIX_STORE_WRITABLE` is not forwarded into bwrap Boxes, issue #6103), and a
new one would need launcher plumbing for a dev tool.

## Amendment (issue #5851): the host pre-builds an opt-in attribute before the snapshot

The first `nix run .#gate` in a fresh bwrap Box took 624 s, with 1190 builds
and 52 fetches; an immediate second gate took 35 s. About 94% of a first gate
is building outputs the base commit already defines, once per Box, and under
six concurrent Boxes that stretched to 17-19 minutes.

The `BWRAP_HOST_PREBUILD` knob (`infra.nix.hostPrebuild`, off by default;
dogfood sets `checks-inbox`) names a flake attribute that the host builds while
preparing a cold generation with nix in the Box. Because the #6072 snapshot is
keyed on the host DB's version, outputs the host realises before the snapshot
is written are valid paths in every Box of that generation.

What is built:

- **Rev.** The launcher's own baked build revision (`main.revision`, from the
  flake's `shortRev` or `dirtyShortRev`, carried in `runner.Config.Revision`),
  resolved to a full rev in the checkout with `git rev-parse --verify`. For a
  Daemon child that is the rev the Daemon pinned in its `nix run` flakeref.
  It is never HEAD, which a Daemon's fetch may have moved. An `unknown`
  revision skips the build with a warning. The attribute is addressed through
  the same hermetic `git+file` ref the freshness realize uses.
- **Rooting.** `checks-inbox` is a stamp with no runtime references, so
  building it realises nothing worth keeping. The launcher takes its
  derivation (`nix path-info --derivation`), lists the derivation's input
  `.drv` files (`nix-store --query --references`), and builds the derivation's
  outputs and each input's outputs in one `nix build --keep-going --out-link`
  into the generation's GC-root directory. Those inputs are the checks
  themselves. Without the out-links the store, which runs with
  `keep-outputs = false`, would let GC reclaim them, and the Box would rebuild
  them. The roots are reclaimed with the generation (#5995).
- **Marker.** A `prebuild.rev` file in that directory records the rev built
  for the generation; a later cold preparation of the same rev and generation
  returns before any eval.
- **Failure.** A failure warns and the Box still dispatches, without the head
  start.

Ordering against #6095, the hazard that a path the host realises under a live
Box is in that Box's lower store but not its database (EPERM):

- The build runs in `publishSnapshot`, under the generation's shared lock,
  after root registration and before `prepareSnapshotVersion` writes the
  snapshot, so a Box of this launcher never sees these paths as newly realised.
- A per-checkout lock, `.spindrift/nix-host-prebuild.lock`, covers Boxes that
  are already live. Every nix-in-box `Run` takes it shared, blocking, before it
  resolves the DB version, and holds it for the Box's life. The build takes it
  exclusive and non-blocking, and skips when any Box on the checkout holds it
  or a sibling build does. A Box that starts while a build runs waits for the
  build and then resolves its DB version after it.

Accepted limits:

- It runs only on the cold path (bootstrap, `launcher build`, or a moved host
  DB), never at hot-swap (`PrepareHotSwap`). A hot-swap runs while Boxes are
  live, and an input-addressed check output the host realises under a live Box
  is exactly the #6095 hazard the gate cannot repair.
- The lock is per checkout. A launcher on another checkout of the same host
  store, with live Boxes, is not covered and is exposed to the same hazard as
  it already is to a Daemon's tip realise.
- Under a busy pool the build mostly skips, because it runs only when no Box on
  the checkout is live. The outputs of an earlier rev's build still serve every
  check whose derivation is unchanged, so a long-lived Daemon's pre-built rev
  lagging the base tip costs only the checks that changed since.
- A cold start the marker does not cover pays a host eval of `checks-inbox`,
  measured at about 65 s single-threaded, before the Box is ready. It is paid
  once per generation and rev, not per Box.

Measurement: the first-gate time with the pre-build on was not measured, and
the acceptance criterion (about 10 minutes down to roughly the eval-only 35 s)
is expected, not confirmed, because measuring it needs a host-side Daemon run
and this change was built inside a Box. The expectation follows from
construction. The research's second gate, with every inbox output already
present, ran in 35 s with 0 builds. The gate evaluates
`legacyPackages.<system>.checks-inbox-set` (`nix/gate.nix:20`), which is
`checksInboxSet` (`nix/checks/default.nix:1181`), the same set `checks-inbox`
aggregates (`nix/checks/default.nix:1175`), and the pre-build roots those
members' outputs. What can still differ is a rev mismatch between the
pre-built rev and the Box's checkout, which rebuilds the changed checks.

Trust: the host builds the same trusted checkout it already evaluates the
harness from. Nothing flows from a Box to the host, so ADR 0018's
no-shared-mutable-state property holds.

Rejected or out of scope:

- Podman: its store is baked into the image, and baking check outputs through
  `extraClosures` would change the image hash on almost every merge (ADR
  0043). A host binary cache would need an ADR 0018 amendment.
- Sharing a Box-written store: that is the durable-poisoning channel ADR 0018
  closes.
- Rendering the attribute's drv into the run document: it would add the
  checkset eval to every run-document render and risk a cycle where checks
  depend on the harness.

## Amendment (issue #7935): a Connector sandbox anchors on its own fixed caps

`provisionCgroup` now resolves its anchor from the controllers its caller
writes, not from the adapter's Box limits. A Connector sandbox always
writes `runner.SandboxPidsLimit` and `runner.SandboxMemoryLimit`, so it
anchors on memory and pids even from an adapter built with no Box
limits, which previously fell back to the launcher's own cgroup and left
every sandbox unenforced. A Box still passes its own limits, so Box
placement is unchanged, and a host where no ancestor qualifies keeps the
degrade path above.

The doctor's `bwrap-cgroup-delegation` row now probes that memory and
pids pair, which covers any Box's set too, and names the Connector
sandbox caps on failure. The #3273 amendment's pids-only host therefore
reports the row red: its Boxes are contained, but its Connector sandboxes
are not.

## Amendment (issue #8468): a run launcher holds its generation's lock for its life

A generation was protected from reclaim only while a Box ran on it. Between
Boxes, a sibling launcher's `build` or cold readiness could remove the
snapshot, GC roots and closure artifacts an idle launcher's next Box needed,
so that Box started on a generation it had to rebuild.

The run adapter (`New`, not `NewBuild`) now takes the generation's shared lock
at construction, or after a cold readiness on a fresh checkout whose snapshot
root did not exist, and holds it until the launcher's bootstrap cleanup
releases it. The per-Box and per-prepare takes stay. Reclaim's exclusive probe
therefore skips any generation a live launcher holds, and removes it at the
first `build` or cold readiness after its last launcher exits; flock releases
on process death, so a killed launcher frees it. The flat generation-less path
still takes no lock. Retiring a legacy flat snapshot needs that lock
exclusively, so the launcher retires its own generation's flat snapshot just
before taking the lifetime lock, the same retire-then-lock order a Box uses.
If a sibling Box holds the generation, the retire fails and the hold waits
until a later `Run` retires the flat snapshot.
