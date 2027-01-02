# Go env shared by every check that builds the vendored launcher tree; go.nix's
# `go-check-env` check tests it. CGO_ENABLED=0 avoids needing a C toolchain.
# GOMAXPROCS follows NIX_BUILD_CORES because the Box's pids limit counts Go's
# threads. HOME moves because Go writes telemetry there and /homeless-shelter
# must stay absent. NIX_CONF_DIR keeps Box and CI builds reading one nix.conf.
''
  export GOPROXY=off
  export GOFLAGS=-mod=vendor
  export GONOSUMCHECK='*'
  export GOMODCACHE="$TMPDIR/gomodcache"
  export GOCACHE="$TMPDIR/gocache"
  export HOME="$TMPDIR/home"
  mkdir -p "$TMPDIR/nix-conf"
  echo "experimental-features = nix-command flakes" >"$TMPDIR/nix-conf/nix.conf"
  export NIX_CONF_DIR="$TMPDIR/nix-conf"
  export NIX_USER_CONF_FILES=
  export CGO_ENABLED=0
  export GOMAXPROCS="''${NIX_BUILD_CORES:-0}"
  [ "$GOMAXPROCS" != 0 ] || GOMAXPROCS=4
''
