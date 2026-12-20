# The Harness core: the Go binaries and their fileset sources that depend on
# nothing a mkHarness caller varies (no revision, no knobs), so one evaluation
# serves every harness over the same toolset. lib/nixpkgs-shared.nix caches it
# per system beside the nixpkgs instances. hostLinuxPkgs is the exception:
# mkHarness skips the cache when hostNixpkgs is set, which keeps it safe.
{
  pkgs,
  hostPkgs,
  # Builds the Linux Connector host the sandbox runs: the Box set unless the
  # harness has a host nixpkgs of its own.
  hostLinuxPkgs ? pkgs,
}:
let
  inherit (pkgs) lib;
  buildConstants = import ./build-constants.nix;

  # Version sourced from the release-please manifest so mkHarness always tracks
  # the bot-maintained source of truth (ADR-0010).
  spindriftVersion = (builtins.fromJSON (builtins.readFile ../.release-please-manifest.json)).".";

  # internal/forge's own Go files without its backend subpackages (github,
  # forgejo, ...): the top level carries the shared verdict vocabulary
  # (promptassembly, issue #4159). The backends only the Box links come in
  # through backendBundleFiles. internal/fakehook and internal/fixturebuild ride
  # along: forge.Fake is non-test code and imports them.
  forgeTopLevelFiles = lib.fileset.unions (
    lib.mapAttrsToList (n: _: ../cmd/launcher/internal/forge + "/${n}") (
      lib.filterAttrs (n: t: t == "regular" && lib.hasSuffix ".go" n && !lib.hasSuffix "_test.go" n) (
        builtins.readDir ../cmd/launcher/internal/forge
      )
    )
    ++ map (dir: lib.fileset.fileFilter (f: f.hasExt "go" && !lib.hasSuffix "_test.go" f.name) dir) [
      ../cmd/launcher/internal/fakehook
      ../cmd/launcher/internal/fixturebuild
    ]
  );

  # internal/driver's non-test Go files, minus the conformance kit, which only
  # _test.go files import: it imports internal/golden, which no in-box fileset
  # carries, and `go mod vendor` loads every package in the tree, not just
  # subPackages. Also minus bundle/runners.go (no Box constructs a runner
  # family), bundle/backends.go (only the Box looks backends up;
  # backendBundleFiles adds it back) and bundle/ecosystems.go (only the Box
  # and driver-exec bind ecosystems, via ecosystemBundleFile).
  driverTreeFiles =
    lib.fileset.difference
      (lib.fileset.fileFilter (
        f: f.hasExt "go" && !lib.hasSuffix "_test.go" f.name
      ) ../cmd/launcher/internal/driver)
      (
        lib.fileset.unions [
          ../cmd/launcher/internal/driver/driverkit/conformance
          ../cmd/launcher/internal/driver/bundle/runners.go
          ../cmd/launcher/internal/driver/bundle/backends.go
          ../cmd/launcher/internal/driver/bundle/ecosystems.go
        ]
      );

  ecosystemBundleFile = ../cmd/launcher/internal/driver/bundle/ecosystems.go;
  # connectorhost reads the capability table to refuse a previous-minor
  # Connector on a broken axis; schema.go embeds the schema.
  connectorProtocolFiles = lib.fileset.unions [
    ../cmd/launcher/internal/connectorprotocol/protocol_gen.go
    ../cmd/launcher/internal/connectorprotocol/schema.go
    ../cmd/launcher/internal/connectorprotocol/protocol.schema.json
  ];

  # internal/backend without backendrows: only the host and the backend
  # adapters load Connector rows, and backendrows imports connectorrecord, which
  # only backendBundleFiles carries (`go mod vendor` loads every package in the
  # tree, imported or not).
  backendRegistryFiles = lib.fileset.difference (lib.fileset.fileFilter (
    f: f.hasExt "go" && !lib.hasSuffix "_test.go" f.name
  ) ../cmd/launcher/internal/backend) ../cmd/launcher/internal/backend/backendrows;

  # Only the Box links backend adapters: it calls backendkit.ByName at runtime
  # for the clone URL, CLI setup and the recovery PR query (ADR 0068 decision
  # 1). backendBundleFiles is bundle/backends.go, which driverTreeFiles drops,
  # plus these adapters and their internal import closure (`go mod vendor`
  # loads every package in the tree). orchestrator and driver-exec use no
  # backend, so a backend edit leaves their drvPaths unchanged (issue #5738).
  backendBundleDirs = [
    "backendkit"
    "connectorcall"
    "connectorforge"
    "connectorrecord"
    "connectorruntime"
    "connectortracker"
    "connectorwire"
    "credsource"
    "dedupmarker"
    "flock"
    "forge/bundlerelay"
    "forge/forgejo"
    "forge/git"
    "forge/github"
    "forge/gitplumbing"
    "forge/jira"
    "forge/local"
    "gitexec"
    "gitremote"
    "hostpaths"
    "seambundle"
    "secretcmd"
  ];
  # connectorforgetest and connectortrackertest are test kits importing
  # forge/forgetest, which the Box does not carry; `go mod vendor` would fail
  # on them.
  backendBundleFiles =
    lib.fileset.difference
      (lib.fileset.unions (
        [
          ../cmd/launcher/internal/driver/bundle/backends.go
          # connectorcall reads the method table; schema.go embeds the schema.
          ../cmd/launcher/internal/connectorprotocol/protocol_gen.go
          ../cmd/launcher/internal/connectorprotocol/schema.go
          ../cmd/launcher/internal/connectorprotocol/protocol.schema.json
        ]
        ++ map (
          d:
          lib.fileset.fileFilter (f: f.hasExt "go" && !lib.hasSuffix "_test.go" f.name) (
            ../cmd/launcher/internal + "/${d}"
          )
        ) backendBundleDirs
      ))
      (
        lib.fileset.unions [
          ../cmd/launcher/internal/connectorforge/connectorforgetest
          ../cmd/launcher/internal/connectortracker/connectortrackertest
        ]
      );

  # In-box Driver runner (issue #626): runs one Driver invocation, direct or
  # inside the Project devShell, tees the stream to a log path, and filters
  # heartbeats in-process through the Driver seam (ADR 0009, issue #620).
  # Built with pkgs, not hostPkgs: it runs in the Linux Box.
  #
  # INVARIANT: the agent image drvPath must not change when host-side launcher
  # code outside this binary's import closure changes, so the fileset is
  # deliberately tight and excludes *_test.go; an import added outside it fails
  # the build loudly with a missing package (issue #474).
  driverExecBin = pkgs.buildGoModule {
    pname = "driver-exec";
    version = spindriftVersion;
    src = lib.fileset.toSource {
      root = ../cmd/launcher;
      fileset = lib.fileset.unions [
        ../cmd/launcher/go.mod
        ../cmd/launcher/go.sum
        (lib.fileset.fileFilter (
          f: f.hasExt "go" && !lib.hasSuffix "_test.go" f.name
        ) ../cmd/launcher/driver-exec)
        driverTreeFiles
        ecosystemBundleFile
        (lib.fileset.fileFilter (
          f: f.hasExt "go" && !lib.hasSuffix "_test.go" f.name
        ) ../cmd/launcher/internal/usage)
        (lib.fileset.fileFilter (
          f: f.hasExt "go" && !lib.hasSuffix "_test.go" f.name
        ) ../cmd/launcher/internal/landdelta)
        (lib.fileset.fileFilter (
          f: f.hasExt "go" && !lib.hasSuffix "_test.go" f.name
        ) ../cmd/launcher/internal/hostop)
        (lib.fileset.fileFilter (
          f: f.hasExt "go" && !lib.hasSuffix "_test.go" f.name
        ) ../cmd/launcher/internal/connectorhost)
        connectorProtocolFiles
        (lib.fileset.fileFilter (
          f: f.hasExt "go" && !lib.hasSuffix "_test.go" f.name
        ) ../cmd/launcher/internal/panicguard)
        (lib.fileset.fileFilter (
          f: f.hasExt "go" && !lib.hasSuffix "_test.go" f.name
        ) ../cmd/launcher/internal/gomaxprocs)
        ../cmd/launcher/internal/connectorsandbox/connectorsandbox.go
        ../cmd/launcher/internal/connectorsandbox/connectorsandboxtest/connectorsandboxtest.go
        (lib.fileset.fileFilter (
          f: f.hasExt "go" && !lib.hasSuffix "_test.go" f.name
        ) ../cmd/launcher/internal/logscan)
        (lib.fileset.fileFilter (
          f: f.hasExt "go" && !lib.hasSuffix "_test.go" f.name
        ) ../cmd/launcher/internal/outcome)
        (lib.fileset.fileFilter (
          f: f.hasExt "go" && !lib.hasSuffix "_test.go" f.name
        ) ../cmd/launcher/internal/dispatchkind)
        (lib.fileset.fileFilter (
          f: f.hasExt "go" && !lib.hasSuffix "_test.go" f.name
        ) ../cmd/launcher/internal/retry)
        (lib.fileset.fileFilter (
          f: f.hasExt "go" && !lib.hasSuffix "_test.go" f.name
        ) ../cmd/launcher/internal/promptassembly)
        (lib.fileset.fileFilter (
          f: f.hasExt "go" && !lib.hasSuffix "_test.go" f.name
        ) ../cmd/launcher/internal/promptfence)
        (lib.fileset.fileFilter (
          f: f.hasExt "go" && !lib.hasSuffix "_test.go" f.name
        ) ../cmd/launcher/internal/passmachine)
        (lib.fileset.fileFilter (
          f: f.hasExt "go" && !lib.hasSuffix "_test.go" f.name
        ) ../cmd/launcher/internal/runstate)
        (lib.fileset.fileFilter (
          f: f.hasExt "go" && !lib.hasSuffix "_test.go" f.name
        ) ../cmd/launcher/internal/seedblock)
        (lib.fileset.fileFilter (
          f: f.hasExt "go" && !lib.hasSuffix "_test.go" f.name
        ) ../cmd/launcher/internal/bindregistry)
        (lib.fileset.fileFilter (
          f: f.hasExt "go" && !lib.hasSuffix "_test.go" f.name
        ) ../cmd/launcher/internal/ecosystem)
        (lib.fileset.fileFilter (
          f: f.hasExt "go" && !lib.hasSuffix "_test.go" f.name
        ) ../cmd/launcher/internal/runtimetrust)
        (lib.fileset.fileFilter (
          f: f.hasExt "go" && !lib.hasSuffix "_test.go" f.name
        ) ../cmd/launcher/internal/npmrcvalue)
        (lib.fileset.fileFilter (
          f: f.hasExt "go" && !lib.hasSuffix "_test.go" f.name
        ) ../cmd/launcher/internal/registrymanifest)
        (lib.fileset.fileFilter (
          f: f.hasExt "go" && !lib.hasSuffix "_test.go" f.name
        ) ../cmd/launcher/internal/signalwire)
        (lib.fileset.fileFilter (
          f: f.hasExt "go" && !lib.hasSuffix "_test.go" f.name
        ) ../cmd/launcher/internal/signalclient)
        (lib.fileset.fileFilter (
          f: f.hasExt "go" && !lib.hasSuffix "_test.go" f.name
        ) ../cmd/launcher/internal/registryvocab)
        (lib.fileset.fileFilter (
          f: f.hasExt "go" && !lib.hasSuffix "_test.go" f.name
        ) ../cmd/launcher/internal/registryprobe)
        forgeTopLevelFiles
        backendRegistryFiles
      ];
    };
    # Same go.mod/go.sum as launcherBin, but not the same vendorHash: `go mod
    # vendor` prunes to the packages the present source tree imports, and
    # driver-exec's fileset is narrower than launcherBin's full cmd/launcher
    # tree, so the two vendor differently (issue #784).
    vendorHash = buildConstants.driverExecVendorHash;
    subPackages = [ "driver-exec" ];
    meta.license = lib.licenses.mit;
  };

  # In-box Driver run and settle sequence (issues #4292, #4293, ADR 0058):
  # the entrypoint.sh shim execs this, so clone, prompt assembly and settle run
  # inside it. Same tight-fileset invariant as driverExecBin: the fileset is
  # exactly box's transitive internal import closure (`go list -deps ./box`),
  # so host-side launcher churn leaves the image drvPath alone. internal/driver
  # is walked recursively and so covers driverkit, claude, opencode and pi.
  boxBin = pkgs.buildGoModule {
    pname = "box";
    version = spindriftVersion;
    src = lib.fileset.toSource {
      root = ../cmd/launcher;
      fileset = lib.fileset.unions [
        ../cmd/launcher/go.mod
        ../cmd/launcher/go.sum
        (lib.fileset.fileFilter (f: f.hasExt "go" && !lib.hasSuffix "_test.go" f.name) ../cmd/launcher/box)
        (lib.fileset.fileFilter (
          f: f.hasExt "go" && !lib.hasSuffix "_test.go" f.name
        ) ../cmd/launcher/internal/homelayout)
        (lib.fileset.fileFilter (
          f: f.hasExt "go" && !lib.hasSuffix "_test.go" f.name
        ) ../cmd/launcher/internal/toolchain)
        (lib.fileset.fileFilter (
          f: f.hasExt "go" && !lib.hasSuffix "_test.go" f.name
        ) ../cmd/launcher/internal/registryvocab)
        (lib.fileset.fileFilter (
          f: f.hasExt "go" && !lib.hasSuffix "_test.go" f.name
        ) ../cmd/launcher/internal/registrymanifest)
        (lib.fileset.fileFilter (
          f: f.hasExt "go" && !lib.hasSuffix "_test.go" f.name
        ) ../cmd/launcher/internal/ecosystem)
        (lib.fileset.fileFilter (
          f: f.hasExt "go" && !lib.hasSuffix "_test.go" f.name
        ) ../cmd/launcher/internal/npmrcvalue)
        (lib.fileset.fileFilter (
          f: f.hasExt "go" && !lib.hasSuffix "_test.go" f.name
        ) ../cmd/launcher/internal/bindregistry)
        (lib.fileset.fileFilter (
          f: f.hasExt "go" && !lib.hasSuffix "_test.go" f.name
        ) ../cmd/launcher/internal/runtimetrust)
        (lib.fileset.fileFilter (
          f: f.hasExt "go" && !lib.hasSuffix "_test.go" f.name
        ) ../cmd/launcher/internal/readonlyguards)
        (lib.fileset.fileFilter (
          f: f.hasExt "go" && !lib.hasSuffix "_test.go" f.name
        ) ../cmd/launcher/internal/dispatchkind)
        (lib.fileset.fileFilter (
          f: f.hasExt "go" && !lib.hasSuffix "_test.go" f.name
        ) ../cmd/launcher/internal/logscan)
        (lib.fileset.fileFilter (
          f: f.hasExt "go" && !lib.hasSuffix "_test.go" f.name
        ) ../cmd/launcher/internal/outcome)
        (lib.fileset.fileFilter (
          f: f.hasExt "go" && !lib.hasSuffix "_test.go" f.name
        ) ../cmd/launcher/internal/seambundle)
        (lib.fileset.fileFilter (
          f: f.hasExt "go" && !lib.hasSuffix "_test.go" f.name
        ) ../cmd/launcher/internal/bundleout)
        (lib.fileset.fileFilter (
          f: f.hasExt "go" && !lib.hasSuffix "_test.go" f.name
        ) ../cmd/launcher/internal/branchrecovery)
        (lib.fileset.fileFilter (
          f: f.hasExt "go" && !lib.hasSuffix "_test.go" f.name
        ) ../cmd/launcher/internal/boxclone)
        driverTreeFiles
        ecosystemBundleFile
        backendBundleFiles
        (lib.fileset.fileFilter (
          f: f.hasExt "go" && !lib.hasSuffix "_test.go" f.name
        ) ../cmd/launcher/internal/landdelta)
        (lib.fileset.fileFilter (
          f: f.hasExt "go" && !lib.hasSuffix "_test.go" f.name
        ) ../cmd/launcher/internal/hostop)
        (lib.fileset.fileFilter (
          f: f.hasExt "go" && !lib.hasSuffix "_test.go" f.name
        ) ../cmd/launcher/internal/connectorhost)
        connectorProtocolFiles
        (lib.fileset.fileFilter (
          f: f.hasExt "go" && !lib.hasSuffix "_test.go" f.name
        ) ../cmd/launcher/internal/panicguard)
        (lib.fileset.fileFilter (
          f: f.hasExt "go" && !lib.hasSuffix "_test.go" f.name
        ) ../cmd/launcher/internal/gomaxprocs)
        ../cmd/launcher/internal/connectorsandbox/connectorsandbox.go
        ../cmd/launcher/internal/connectorsandbox/connectorsandboxtest/connectorsandboxtest.go
        (lib.fileset.fileFilter (
          f: f.hasExt "go" && !lib.hasSuffix "_test.go" f.name
        ) ../cmd/launcher/internal/passmanifest)
        (lib.fileset.fileFilter (
          f: f.hasExt "go" && !lib.hasSuffix "_test.go" f.name
        ) ../cmd/launcher/internal/usage)
        (lib.fileset.fileFilter (
          f: f.hasExt "go" && !lib.hasSuffix "_test.go" f.name
        ) ../cmd/launcher/internal/signalwire)
        (lib.fileset.fileFilter (
          f: f.hasExt "go" && !lib.hasSuffix "_test.go" f.name
        ) ../cmd/launcher/internal/markergate)
        (lib.fileset.fileFilter (
          f: f.hasExt "go" && !lib.hasSuffix "_test.go" f.name
        ) ../cmd/launcher/internal/retry)
        (lib.fileset.fileFilter (
          f: f.hasExt "go" && !lib.hasSuffix "_test.go" f.name
        ) ../cmd/launcher/internal/runstate)
        (lib.fileset.fileFilter (
          f: f.hasExt "go" && !lib.hasSuffix "_test.go" f.name
        ) ../cmd/launcher/internal/outcomebackstop)
        (lib.fileset.fileFilter (
          f: f.hasExt "go" && !lib.hasSuffix "_test.go" f.name
        ) ../cmd/launcher/internal/backend)
        (lib.fileset.fileFilter (
          f: f.hasExt "go" && !lib.hasSuffix "_test.go" f.name
        ) ../cmd/launcher/internal/passmachine)
        (lib.fileset.fileFilter (
          f: f.hasExt "go" && !lib.hasSuffix "_test.go" f.name
        ) ../cmd/launcher/internal/promptfence)
        (lib.fileset.fileFilter (
          f: f.hasExt "go" && !lib.hasSuffix "_test.go" f.name
        ) ../cmd/launcher/internal/conflictresolve)
        (lib.fileset.fileFilter (
          f: f.hasExt "go" && !lib.hasSuffix "_test.go" f.name
        ) ../cmd/launcher/internal/promptassembly)
        (lib.fileset.fileFilter (
          f: f.hasExt "go" && !lib.hasSuffix "_test.go" f.name
        ) ../cmd/launcher/internal/signalclient)
        forgeTopLevelFiles
        (lib.fileset.fileFilter (
          f: f.hasExt "go" && !lib.hasSuffix "_test.go" f.name
        ) ../cmd/launcher/internal/forge/gitplumbing)
        (lib.fileset.fileFilter (
          f: f.hasExt "go" && !lib.hasSuffix "_test.go" f.name
        ) ../cmd/launcher/internal/forge/bundlerelay)
        (lib.fileset.fileFilter (
          f: f.hasExt "go" && !lib.hasSuffix "_test.go" f.name
        ) ../cmd/launcher/internal/gitexec)
      ];
    };
    # Its own hash field: box's fileset vendors independently of the other
    # in-box binaries off the same go.mod/go.sum (issue #784).
    vendorHash = buildConstants.boxVendorHash;
    subPackages = [ "box" ];
    meta.license = lib.licenses.mit;
  };

  # In-box orchestrator (issue #1996, ADR 0007): the Go binary the box program
  # (cmd/launcher/box) hands the implementor pass off to instead of calling
  # driver-exec directly. Its fileset carries the same
  # import closure driverExecBin needs, plus the packages its own multi-pass
  # loop reaches for (issue #1998).
  orchestratorBin = pkgs.buildGoModule {
    pname = "orchestrator";
    version = spindriftVersion;
    src = lib.fileset.toSource {
      root = ../cmd/launcher;
      fileset = lib.fileset.unions [
        ../cmd/launcher/go.mod
        ../cmd/launcher/go.sum
        (lib.fileset.fileFilter (
          f: f.hasExt "go" && !lib.hasSuffix "_test.go" f.name
        ) ../cmd/launcher/orchestrator)
        driverTreeFiles
        (lib.fileset.fileFilter (
          f: f.hasExt "go" && !lib.hasSuffix "_test.go" f.name
        ) ../cmd/launcher/internal/usage)
        (lib.fileset.fileFilter (
          f: f.hasExt "go" && !lib.hasSuffix "_test.go" f.name
        ) ../cmd/launcher/internal/outcome)
        (lib.fileset.fileFilter (
          f: f.hasExt "go" && !lib.hasSuffix "_test.go" f.name
        ) ../cmd/launcher/internal/dispatchkind)
        (lib.fileset.fileFilter (
          f: f.hasExt "go" && !lib.hasSuffix "_test.go" f.name
        ) ../cmd/launcher/internal/logscan)
        (lib.fileset.fileFilter (
          f: f.hasExt "go" && !lib.hasSuffix "_test.go" f.name
        ) ../cmd/launcher/internal/runstate)
        (lib.fileset.fileFilter (
          f: f.hasExt "go" && !lib.hasSuffix "_test.go" f.name
        ) ../cmd/launcher/internal/seedblock)
        (lib.fileset.fileFilter (
          f: f.hasExt "go" && !lib.hasSuffix "_test.go" f.name
        ) ../cmd/launcher/internal/passmachine)
        (lib.fileset.fileFilter (
          f: f.hasExt "go" && !lib.hasSuffix "_test.go" f.name
        ) ../cmd/launcher/internal/markergate)
        (lib.fileset.fileFilter (
          f: f.hasExt "go" && !lib.hasSuffix "_test.go" f.name
        ) ../cmd/launcher/internal/signalwire)
        (lib.fileset.fileFilter (
          f: f.hasExt "go" && !lib.hasSuffix "_test.go" f.name
        ) ../cmd/launcher/internal/promptassembly)
        (lib.fileset.fileFilter (
          f: f.hasExt "go" && !lib.hasSuffix "_test.go" f.name
        ) ../cmd/launcher/internal/promptfence)
        (lib.fileset.fileFilter (
          f: f.hasExt "go" && !lib.hasSuffix "_test.go" f.name
        ) ../cmd/launcher/internal/agentpaths)
        (lib.fileset.fileFilter (
          f: f.hasExt "go" && !lib.hasSuffix "_test.go" f.name
        ) ../cmd/launcher/internal/passmanifest)
        (lib.fileset.fileFilter (
          f: f.hasExt "go" && !lib.hasSuffix "_test.go" f.name
        ) ../cmd/launcher/internal/landdelta)
        (lib.fileset.fileFilter (
          f: f.hasExt "go" && !lib.hasSuffix "_test.go" f.name
        ) ../cmd/launcher/internal/hostop)
        (lib.fileset.fileFilter (
          f: f.hasExt "go" && !lib.hasSuffix "_test.go" f.name
        ) ../cmd/launcher/internal/connectorhost)
        connectorProtocolFiles
        (lib.fileset.fileFilter (
          f: f.hasExt "go" && !lib.hasSuffix "_test.go" f.name
        ) ../cmd/launcher/internal/panicguard)
        (lib.fileset.fileFilter (
          f: f.hasExt "go" && !lib.hasSuffix "_test.go" f.name
        ) ../cmd/launcher/internal/gomaxprocs)
        ../cmd/launcher/internal/connectorsandbox/connectorsandbox.go
        ../cmd/launcher/internal/connectorsandbox/connectorsandboxtest/connectorsandboxtest.go
        (lib.fileset.fileFilter (
          f: f.hasExt "go" && !lib.hasSuffix "_test.go" f.name
        ) ../cmd/launcher/internal/registryvocab)
        (lib.fileset.fileFilter (
          f: f.hasExt "go" && !lib.hasSuffix "_test.go" f.name
        ) ../cmd/launcher/internal/deltareview)
        forgeTopLevelFiles
        backendRegistryFiles
        (lib.fileset.fileFilter (
          f: f.hasExt "go" && !lib.hasSuffix "_test.go" f.name
        ) ../cmd/launcher/internal/retry)
      ];
    };
    # Its own hash, not driverExecBin's: the orchestrator's fileset (above)
    # has no internal/ecosystem, so it vendors none of the third-party
    # parsing dependencies that package's rows reach for.
    vendorHash = buildConstants.orchestratorVendorHash;
    subPackages = [ "orchestrator" ];
    meta.license = lib.licenses.mit;
  };

  # The module minus its prompt-assembly goldens is the src of both
  # launcherBin and daemonBin, not a narrowed fileset like
  # launcherCurrencyFileset below: a narrowed tree can vendor differently
  # and would force a second vendorHash. The excluded goldens are not Go
  # sources, so that rationale still holds. docs/ sits outside the root, so
  # a docs-only commit moves neither src nor daemonBin (which bakes no
  # revision); likewise a golden edit moves neither binary, so it neither
  # halts nor hands off a running daemon.
  launcherModuleSrc = lib.fileset.toSource {
    root = ../cmd/launcher;
    fileset = lib.fileset.difference ../cmd/launcher ../cmd/launcher/internal/promptassembly/testdata/prompt-assembly-golden;
  };

  # daemonBin feeds the wrapper whose $0 (SPINDRIFT_DAEMON_PROGRAM) runSlot
  # compares to Tip.SelfPath at each iteration boundary (issue #3543), so a
  # change halts or hands off a running daemon. Its src is the docs-free module
  # source, so a docs-only commit never does (issue #3621).
  daemonBin = hostPkgs.buildGoModule {
    pname = "spindrift-daemon";
    version = spindriftVersion;
    src = launcherModuleSrc;
    # Same src and vendorHash as launcherBin; only subPackages differs, and
    # subPackages does not change the vendored module set.
    vendorHash = buildConstants.launcherVendorHash;
    subPackages = [ "daemon" ];
    doCheck = false;
    # No ldflags: the binary bakes in no version or revision. But `version`
    # above still reaches the derivation name, so the path moves on a release
    # version bump as well as when the code it is built from moves.
    meta.license = lib.licenses.mit;
  };

  # The out-of-process Connector host (issue #7013), a single static file so a
  # sandbox binds one store path. CGO_ENABLED=0 makes that so: net and os/user
  # would otherwise link the C resolver and libc dynamically. Same src and
  # vendorHash as daemonBin; subPackages does not change the vendored set.
  mkConnectorHost =
    p:
    p.buildGoModule {
      pname = "connector-host";
      version = spindriftVersion;
      src = launcherModuleSrc;
      vendorHash = buildConstants.launcherVendorHash;
      subPackages = [ "connector-host" ];
      env.CGO_ENABLED = 0;
      doCheck = false;
      meta = {
        license = lib.licenses.mit;
        mainProgram = "connector-host";
      };
    };
  connectorHostBin = mkConnectorHost hostPkgs;
  # The Linux build, for the sandbox image: a darwin host's own build would not
  # run in a Linux container.
  connectorHostLinuxBin = mkConnectorHost hostLinuxPkgs;

  # A revision-independent sibling of launcherBin (issue #2677, ADR 0043):
  # launcherBin bakes `-X main.revision`, so its store path moves on every
  # commit. Staleness detection (issue #1364) needs a hash stable across
  # revision-only changes, so this one drops that ldflag. It is never
  # invoked; only its store hash is read.

  # A directory-level approximation of the launcher's import graph, so a
  # docs-only commit cannot move this hash: it subtracts the driver-exec,
  # orchestrator, quickstart, daemon and connector-host subtrees (independent
  # `package main`s). internal/daemon stays in: `spindrift butler` imports it
  # for the awake window's zone (issue #3879). Some included directories sit
  # outside the real graph (internal/testutil, for one), so perturbing those
  # still moves this outPath (issue #2677).
  launcherCurrencyFileset =
    lib.fileset.difference
      (lib.fileset.unions [
        ../cmd/launcher/go.mod
        ../cmd/launcher/go.sum
        (lib.fileset.fileFilter (f: f.hasExt "go" && !lib.hasSuffix "_test.go" f.name) ../cmd/launcher)
        # Embedded by connectorprotocol, which the launcher reaches through
        # connectorcall.
        ../cmd/launcher/internal/connectorprotocol/protocol.schema.json
      ])
      (
        lib.fileset.unions [
          ../cmd/launcher/driver-exec
          ../cmd/launcher/orchestrator
          ../cmd/launcher/quickstart
          ../cmd/launcher/daemon
          ../cmd/launcher/connector-host
        ]
      );

  launcherCurrencySrc = lib.fileset.toSource {
    root = ../cmd/launcher;
    fileset = launcherCurrencyFileset;
  };

  launcherCurrencyBin = hostPkgs.buildGoModule {
    pname = "spindrift-launcher-currency";
    version = spindriftVersion;
    src = launcherCurrencySrc;
    # The narrower fileset vendors differently off the identical
    # go.mod/go.sum (#784), hence its own launcherCurrencyVendorHash rather
    # than launcherVendorHash.
    vendorHash = buildConstants.launcherCurrencyVendorHash;
    subPackages = [ "." ];
    doCheck = false;
    ldflags = [
      "-X main.version=${spindriftVersion}"
      # main.revision is intentionally omitted; see the comment above.
    ];
    meta.license = lib.licenses.mit;
  };
in
{
  # mkHarness compares this to its own cmd/launcher before reusing a cached
  # core: a checkset re-evaluated from a copied source tree must not pick up
  # binaries built from the original tree.
  root = ../cmd/launcher;
  inherit
    spindriftVersion
    backendBundleDirs
    driverExecBin
    boxBin
    orchestratorBin
    daemonBin
    connectorHostBin
    connectorHostLinuxBin
    launcherModuleSrc
    launcherCurrencyFileset
    launcherCurrencyBin
    ;
}
