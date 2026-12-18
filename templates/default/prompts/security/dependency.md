Triage the open dependency alerts in the "# CHORE INPUT" section below. Each
`## Alert <id>` section gives the alert's package, ecosystem, manifest path,
vulnerable range, patched version (or none), and severity, read from the
forge's structured fields. A severity or a patched version is the forge's;
use it as given and never second-guess it.

Group the alerts one change would fix into one finding: several alerts on the
same package, or on packages that move together in one bump, are one finding.
Alerts that need different changes are different findings. For each finding
name, in its body:

- the package and its ecosystem;
- the manifest path the alert is raised on;
- the vulnerable range and the patched version, or that there is none;
- every alert id the finding covers, each cited as the filer's `cites`.

Classify each finding with exactly one class from the list above:

- `dependency-bump`: a patched version exists, so a bump fixes it. It fits only
  when the digest shows a patched version; never stretch it to reach a
  promotion class. Check the vulnerable package is actually used. Describe
  the bump: the package, the version to move to, and every file it must edit,
  including any lockfile and any vendor hash the bump needs (a Nix
  `vendorHash`, a `go.sum`, a `package-lock.json`, a `Cargo.lock`, and so
  on), reading the repo to find them. Name a dependent that blocks the bump,
  such as a version constraint another dependency imposes, when you find one.
- `no-patch`: the digest gives no patched version, so no fixed release exists.
  Lay out the choices for a human: replace the package, remove it, or accept
  the risk. Say what in the repo uses it, from reading the code, so the human
  can weigh the choices. Never recommend a choice as already made, and never
  suggest dismissing the alert yourself; accepting it is the human's call.
- `other`: anything that fits neither, such as a patched version that needs a
  major bump the repo's code cannot take without a larger change. Say what
  makes it different.

A transitive dependency is a finding like any other: name the manifest the
alert is raised on and, from the lockfile, the direct dependency that pulls it
in when you can tell which.
