# Fails when core code compares a backend-name literal (`== "github"`,
# `"jira" !=`, `builtins.elem x [ "github" ]`, ...) or binds a named list of
# them, ADR 0068 / issue #5645: behavior varies through the row's facts, never
# a name test.
# The two Go modules are scanned by their AST tests
# (cmd/launcher/backend_name_guard_test.go, dashboard/backend_name_guard_test.go);
# the Go outside them (.github/scripts) is line-scanned here, with _test.go and
# generated files skipped.
# A `==`/`!=` is caught there on one line or split across two, while
# `case "github":` and `slices.Contains(xs, "github")` pass in a `.go` file.
# A build step over the files it scans, so no source text is read at eval time
# (ADR 0085). It matches regexes, so it is a tripwire, not a proof: the fixture
# cases marked "a known miss" pin what it lets through.
# A named list is an identifier bound to two or more name literals, so a
# quoted-key table (lib/fragment-paths.nix's `shipped`) is not one.
# It errs closed on `if elem x xs then [ "github" ]`,
# a hit though no list holds the needle. Lines starting with `#` (Nix) or `//`
# (Go) are skipped; inside a Go `/* */` block they are still scanned, so a hit
# there errs closed.
{ pkgs, ... }:
let
  inherit (pkgs) lib;
  names = map (row: row.name) (import ../../lib/backends/default.nix);

  scanned = f: f.hasExt "nix" || (f.hasExt "go" && !lib.hasSuffix "_test.go" f.name);
  # lib/backends holds the names themselves; this file spells them in its fixtures.
  src = lib.fileset.toSource {
    root = ../..;
    fileset =
      lib.fileset.difference
        (lib.fileset.unions [
          (lib.fileset.fileFilter scanned ../../lib)
          (lib.fileset.fileFilter scanned ../../nix)
          (lib.fileset.fileFilter scanned ../../.github/scripts)
          ../../flake.nix
          ../../templates/default/flake.nix
        ])
        (
          lib.fileset.unions [
            ../../lib/backends
            ./backend-name-guard.nix
          ]
        );
  };

  # The patterns are POSIX ERE ported to Python: `[^[;()]` is `[^\[;()]` and
  # `[^]]` is `[^\]]`; `^` without re.M matches only at the text's start, as it
  # did under Nix's builtins.split.
  scanner = pkgs.writeText "backend-name-scan.py" ''
    import re
    import sys

    # argv: names file, a file each scanned path is appended to, then the paths.
    names = [n for n in open(sys.argv[1]).read().split("\n") if n]
    alt = "|".join(re.escape(n) for n in names)
    literal = re.compile(r"\"(" + alt + r")\"")
    comparison = re.compile(r"(==|!=) *\"(" + alt + r")\"|\"(" + alt + r")\" *(==|!=)")
    # `elem x [ "github" ... ]` (builtins., lib.): a name-literal membership test.
    # Matched across lines, since nixfmt puts each item of a longer list on its own.
    # The gap before `[` steps over an unnested paren group, so `elem (x or "github") [`
    # is a hit, but not a lone paren, so `optionals (elem x xs) [ ... ]` is no hit.
    membership = re.compile(r"(^|[^a-zA-Z0-9_])(elem[ \t\n]+(\([^()]*\)|[^\[;()])*\[[^\]]*\])")
    # `==`/`!=` ending a line with the name literal opening the next, or the mirror.
    # An `== [` list on the next lines is no hit: the operator is not at line end.
    split_comparison = re.compile(
        r"((==|!=)[ \t]*\n[ \t\n]*\"(" + alt + r")\"|\"(" + alt + r")\"[ \t]*\n[ \t\n]*(==|!=))"
    )
    # `name = [ "git" "local" ]`: a bare identifier bound to two or more name literals
    # and nothing else. A quoted key is a table entry (data), so it never matches.
    # `'`, `.`, `"`, `-` before the identifier mean it ends a longer name, an
    # attribute path, or a quoted key, not a fresh binding.
    named_list = re.compile(
        r"(^|[^a-zA-Z0-9_'.\"-])([a-zA-Z_][a-zA-Z0-9_'.-]*[ \t\n]*=[ \t\n]*\[([ \t\n]*\"(" + alt + r")\"){2,}[ \t\n]*\])"
    )
    generated = re.compile(r"// Code generated .* DO NOT EDIT\.")

    def spans(code):
        for rx, group in ((membership, 2), (split_comparison, 1), (named_list, 2)):
            for m in rx.finditer(code):
                yield " ".join(w for w in re.split(r"[ \t\n]+", m.group(group)) if w)

    hits = 0
    scanned = open(sys.argv[2], "a")
    for path in sys.argv[3:]:
        is_go = path.endswith(".go")
        lines = open(path).read().split("\n")
        # A line-leading `//` is Nix's attrset update, not a comment: only Go skips it.
        comment = re.compile(r"[ \t]*//.*" if is_go else r"[ \t]*#.*")
        if is_go and any(generated.fullmatch(l) for l in lines):
            continue
        print(path, file=scanned)
        code = [l for l in lines if not comment.fullmatch(l)]
        found = [l for l in code if comparison.search(l)]
        found += [s for s in spans("\n".join(code)) if literal.search(s)]
        for h in found:
            print(path + ": " + h.strip())
            hits += 1
    sys.exit(1 if hits else 0)
  '';

  # Files that must be in the walk: if the tree moves, the guard goes blind
  # unless one of these notices.
  mustScan = [
    "lib/mkHarness.nix"
    "nix/checks/go.nix"
    ".github/scripts/ci-go-tokens.go"
  ];

  # Each case is scanned alone; `hit` is the verdict the scanner must reach.
  fixtureCases = {
    a = {
      hit = true;
      text = ''
        a = if tracker == "github" then 1 else 2;
      '';
    };
    b = {
      hit = true;
      text = ''
        b = "jira" != tracker;
      '';
    };
    c = {
      hit = true;
      text = ''
        c = if kind == "local" then 1 else 2;
      '';
    };
    d = {
      hit = false; # a comment line
      text = ''
        # d = tracker == "git"
      '';
    };
    e = {
      hit = false; # no name beside the ==
      text = ''
        e = if signal == "GH" then "github" else "x";
      '';
    };
    f = {
      hit = false; # an assignment, not a comparison
      text = ''
        f = default = "forgejo";
      '';
    };
    g = {
      hit = true; # a list split across lines
      text = ''
        g = builtins.elem name [
          "local"
          "forgejo"
        ];
      '';
    };
    h = {
      hit = false; # a list with no backend name
      text = ''
        h = lib.elem x [ "other" ];
      '';
    };
    i = {
      hit = false; # a literal needle, a known miss
      text = ''
        i = builtins.elem "github" names;
      '';
    };
    j = {
      hit = false; # a lone paren group is not the elem's subject
      text = ''
        j = lib.optionals (lib.elem x xs) [
          "github"
        ];
      '';
    };
    k = {
      hit = true; # a paren group in the subject
      text = ''
        k = builtins.elem (mergedDefaults.issueTracker or "github") [
          "github"
          "forgejo"
        ];
      '';
    };
    l = {
      hit = true; # a line-leading `//` is Nix's update, not a comment
      text = ''
        // lib.optionalAttrs (tracker == "github") { }
      '';
    };
    m = {
      hit = true; # a comparison split after the operator
      text = ''
        m = tracker ==
          "github";
      '';
    };
    n = {
      hit = true; # a comparison split before the operator
      text = ''
        n = "jira"
          != tracker;
      '';
    };
    o = {
      hit = false; # a list compared on the following lines
      text = ''
        o = choices ==
          [
            "github"
            "git"
          ];
      '';
    };
    p = {
      hit = false; # the same list, opened on the operator's line
      text = ''
        p = xs == [
          "github"
          "git"
        ];
      '';
    };
    q = {
      hit = true; # a named list of backend names
      text = ''
        gitBackedBackends = [ "git" "local" ];
      '';
    };
    r = {
      hit = true; # the same list split across lines
      text = ''
        gitBackedBackends = [
          "git"
          "local"
        ];
      '';
    };
    s = {
      hit = false; # a mixed domain list
      text = ''
        groupOrder = [ "agents" "git" "issues" ];
      '';
    };
    t = {
      hit = false; # a one-name list
      text = ''
        t = [ "github" ];
      '';
    };
    u = {
      hit = false; # a quoted-key table entry is data, not a named set
      text = ''
        "filer-direct-label.md" = [ "github" "forgejo" ];
      '';
    };
    v = {
      hit = false; # a comparison to a list is not a binding
      text = ''
        v = xs == [ "github" "forgejo" ];
      '';
    };
    w = {
      hit = false; # a concatenated list, a known miss
      text = ''
        w = builtins.elem t ([ "github" ] ++ xs);
      '';
    };
    x = {
      hit = false; # a subject that nests parens, a known miss
      text = ''
        x = builtins.elem (f (y)) [ "github" ];
      '';
    };
    y = {
      hit = false; # a named list with an inline comment between items, a known miss
      text = ''
        gitBackedBackends = [
          "git" # first
          "local"
        ];
      '';
    };
    z = {
      hit = false; # a function-argument default, a known miss
      text = ''
        { gitBacked ? [ "git" "local" ] }: gitBacked
      '';
    };
    aa = {
      hit = false; # a comment after the operator splits the comparison, a known miss
      text = ''
        aa = tracker == # why
          "github";
      '';
    };
  };

  # The Go scan must see a comparison and skip a `//` comment.
  goFixture = ''
    // if tracker == "github" {
    if tracker == "jira" {
  '';
  # A generated file is skipped whole, comparison and all.
  generatedGoFixture = ''
    // Code generated by tool. DO NOT EDIT.
    if tracker == "jira" {
  '';

  fixtureScript =
    dir: cases:
    lib.concatStringsSep "\n" (
      lib.mapAttrsToList (n: c: "printf '%s' ${lib.escapeShellArg c.text} > ${dir}/${n}.nix") cases
    );
  byVerdict = v: lib.filterAttrs (_: c: c.hit == v) fixtureCases;
in
{
  backend-name-guard =
    pkgs.runCommand "backend-name-guard" { nativeBuildInputs = [ pkgs.python3 ]; }
      ''
        # The fixture scans discard the scanned-path list; the real walk keeps it.
        scan() { python3 -I ${scanner} "$1" /dev/null "''${@:2}"; }

        printf '%s\n' ${lib.concatStringsSep " " (map lib.escapeShellArg names)} > names
        # Failures are build failures, not eval throws, so a regression fails this
        # check alone instead of the whole `checks` evaluation. `printf` with no
        # names still writes a newline, so test for a non-empty line.
        grep -q . names || {
          echo "lib/backends/default.nix yields no backend names: the backend-name-guard scan would pass vacuously." >&2
          exit 1
        }
        mkdir reject accept go
        ${fixtureScript "reject" (byVerdict true)}
        ${fixtureScript "accept" (byVerdict false)}
        printf '%s' ${lib.escapeShellArg goFixture} > go/fixture.go
        printf '%s' ${lib.escapeShellArg generatedGoFixture} > go/generated.go

        # An always-reject or always-accept scanner would pass the real tree
        # silently, so name every fixture it gets wrong at once.
        wrong=""
        for f in reject/*.nix; do
          if scan names "$f" > /dev/null; then wrong="$wrong accepted:$(basename "$f" .nix)"; fi
        done
        for f in accept/*.nix; do
          if ! scan names "$f" > /dev/null; then wrong="$wrong rejected:$(basename "$f" .nix)"; fi
        done
        scan names go/fixture.go > go.out || true
        [ "$(wc -l < go.out)" -eq 1 ] || wrong="$wrong go-scan-hits:$(wc -l < go.out)"
        scan names go/generated.go > /dev/null || wrong="$wrong rejected:generated-go"
        [ -z "$wrong" ] || { echo "scanner misjudges fixture(s):$wrong" >&2; exit 1; }

        work=$PWD
        cd ${src}
        touch "$work/scanned"
        rc=0
        find . -type f -printf '%P\0' | sort -z \
          | xargs -0 python3 -I ${scanner} "$work/names" "$work/scanned" > "$work/real.out" || rc=1
        ${lib.concatMapStringsSep "\n" (f: ''
          grep -qxF ${lib.escapeShellArg f} "$work/scanned" || { echo ${lib.escapeShellArg "${f} is not scanned: the walk is matching the wrong tree"} >&2; exit 1; }
        '') mustScan}
        [ "$rc" -eq 0 ] || {
          sed 's/^/core code tests or lists a backend name: /' "$work/real.out" >&2
          exit 1
        }
        touch $out
      '';
}
