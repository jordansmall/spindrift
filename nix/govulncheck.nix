# Scans the launcher module's dependencies (wazero included) against the Go
# vulnerability database; docs/reference.md#pinned-wazero says why it is an app
# and not a sandboxed check. govulncheck loads packages through `go`.
{ pkgs }:
pkgs.writeShellApplication {
  name = "govulncheck";
  runtimeInputs = [
    pkgs.git
    pkgs.go
    pkgs.govulncheck
  ];
  text = ''
    root=$(git rev-parse --show-toplevel) || {
      echo "govulncheck: run this from inside the spindrift checkout" >&2
      exit 2
    }
    cd "$root/cmd/launcher"
    exec govulncheck "$@" ./...
  '';
}
