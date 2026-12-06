# Fixture Connectors for the Connector host's tests (ADR 0073), built as wasip1
# reactors. The source lives under nix/fixtures/, not connectors/, which is for
# shipped Connectors.
{ pkgs }:
let
  fs = pkgs.lib.fileset;
  # The fixture module replaces spindrift.dev/sdk with ../../../sdk, so both
  # trees keep their repo-relative layout.
  src = fs.toSource {
    root = ../.;
    fileset = fs.unions [
      ../sdk
      ./fixtures/connector-wasm
      ./fixtures/connector
    ];
  };
  # The fixture Driver, network Connector, the push-only and PR-capable forge
  # Connectors and the tracker Connector are built by the fixture Connector
  # itself, the one source of their wasm; they keep their place here for the
  # tests that read driver.wasm, network.wasm, forge.wasm, forge-tracker.wasm,
  # forge-pr.wasm, tracker.wasm, tracker-writes.wasm and tracker-dialect.wasm.
  connectorWasm = import ./fixtures/connector/package.nix {
    inherit pkgs;
    core = import ../core;
  };
  versionSymbol = "spindrift.dev/sdk/connector.protocolVersion";
in
pkgs.runCommand "connector-wasm-fixtures" { nativeBuildInputs = [ pkgs.go ]; } ''
  export HOME=$TMPDIR GOCACHE=$TMPDIR/gocache
  export GOOS=wasip1 GOARCH=wasm CGO_ENABLED=0 GOFLAGS=-mod=mod GOPROXY=off
  cp -r ${src} src
  chmod -R +w src
  cd src/nix/fixtures/connector-wasm
  mkdir $out
  build() { go build -buildmode=c-shared -o "$out/$1" "''${@:2}"; }
  build current.wasm ./handshake
  build previous.wasm -ldflags=-X=${versionSymbol}=0.3.1 ./handshake
  build future.wasm -ldflags=-X=${versionSymbol}=0.5.0 ./handshake
  # A previous-minor Connector on each axis: core refuses the forge and the
  # Driver one (the 0.4 breaks) and accepts the tracker one.
  build previous-forge.wasm "-ldflags=-X=${versionSymbol}=0.3.1 -X=main.caps=forge,forge.branches" ./handshake
  build previous-driver.wasm "-ldflags=-X=${versionSymbol}=0.3.1 -X=main.caps=driver" ./handshake
  build previous-tracker.wasm "-ldflags=-X=${versionSymbol}=0.3.1 -X=main.caps=tracker" ./handshake
  build probe.wasm ./probe
  build call.wasm ./call
  build escape.wasm ./escape
  build seamtest-driver.wasm ./seamtest-driver
  cp ${connectorWasm}/driver.wasm ${connectorWasm}/network.wasm \
    ${connectorWasm}/forge.wasm ${connectorWasm}/forge-tracker.wasm \
    ${connectorWasm}/forge-pr.wasm \
    ${connectorWasm}/tracker.wasm ${connectorWasm}/tracker-writes.wasm \
    ${connectorWasm}/tracker-dialect.wasm ${connectorWasm}/tracker-hostile.wasm $out/
  for mode in trap loop memory oversize malformed invalid; do
    build hostile-$mode.wasm -ldflags=-X=main.mode=$mode ./hostile
  done
  cd ../connector
  for mode in host method path malformed write-path write-oversize flood; do
    build network-$mode.wasm -ldflags=-X=main.mode=$mode ./network
  done
  for mode in minimal undeclared-merge broken-branches push-only; do
    build forge-pr-$mode.wasm -ldflags=-X=main.mode=$mode ./forgepr
  done
  build tracker-violate.wasm -ldflags=-X=main.mode=violate ./tracker
  build tracker-writes-full.wasm -ldflags=-X=main.mode=writes-full ./tracker
  build tracker-writes-violate.wasm -ldflags=-X=main.mode=writes-violate ./tracker
  build tracker-undeclared.wasm -ldflags=-X=main.mode=undeclared ./tracker
''
