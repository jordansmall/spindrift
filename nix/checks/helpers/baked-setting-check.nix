# Shell `check WANT KEY DOC` function asserting one baked run-document setting,
# shared by the equivalence.nix and harness-linux.nix checks.
''
  check() {
    got=$(grep -o "\"$2\":\"[^\"]*\"" "$3" | sed -e 's/.*:"//' -e 's/"$//')
    if [ "$got" != "$1" ]; then
      echo "baked $2=$got, expected $1" >&2
      exit 1
    fi
  }
''
