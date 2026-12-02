# "regen is clean": renders every row of nix/regen-artifacts.nix with the shell
# functions and row script `nix run .#regen` runs, into a scratch tree, and
# compares each result to the committed file. A new generated artifact is one
# row there and needs no guard of its own.
{ pkgs, ... }:
let
  inherit (pkgs) lib;
  artifacts = import ../regen-artifacts.nix { inherit lib; };
  regen = import ../regen.nix { inherit pkgs; };

  tools = lib.makeBinPath [
    pkgs.bash
    pkgs.coreutils
    pkgs.diffutils
    pkgs.gawk
    pkgs.go
    pkgs.gnused
  ];

  # `files` maps a row path to the committed file, or null when the tree has
  # none. Each row renders into a scratch root of its own, so rows sharing a
  # spliced file are judged separately and a failure names the right path.
  mkClean =
    { rows, files }:
    let
      checked = artifacts.validateRows rows;
      indexed = lib.imap0 (i: row: { inherit i row; }) checked;
      mode =
        row:
        if row ? absent then
          "absent"
        else if row ? beginMarker then
          "splice"
        else
          "whole";
      # A function per row, run in a bash of its own so the script's `set -e`
      # and write_between's EXIT trap cannot end this one.
      rowFns = pkgs.writeText "regen-clean-rows.sh" ''
        ${regen.writeShellFn}
        ${regen.spliceShellFn}
        ${regen.writeBetweenShellFn}
        ${lib.concatMapStrings (
          { i, row }: "row_${toString i}() {\n${artifacts.renderScript [ row ]}}\n"
        ) indexed}
      '';
      runLines = lib.concatMapStrings (
        { i, row }:
        "run_row ${toString i} ${lib.escapeShellArg row.path} ${mode row} ${
          lib.escapeShellArg (if files.${row.path} == null then "" else "${files.${row.path}}")
        }\n"
      ) indexed;
    in
    pkgs.writeShellScript "regen-clean" ''
      set -u
      export PATH=${tools}
      declare -A stale=()
      run_row() {
        local i="$1" path="$2" mode="$3" committed="$4" root reason
        root="$PWD/scratch/$i"
        mkdir -p "$root"
        # A spliced row keeps the committed file's prose, so only the text
        # between its markers is compared.
        if [ "$mode" = splice ] && [ -n "$committed" ]; then
          mkdir -p "$root/$(dirname "$path")"
          cp "$committed" "$root/$path"
          chmod u+w "$root/$path"
        fi
        if [ "$mode" = splice ] && [ -z "$committed" ]; then
          reason="missing from the tree, but regen splices into it"
        elif ! root="$root" bash -euo pipefail -c 'source "$1"; "$2"' _ ${rowFns} "row_$i" >"$root.log" 2>&1; then
          if [ "$mode" = splice ]; then
            reason="its markers are missing or malformed, or its post-splice gofmt failed; see the log below"
          else
            reason="regen could not render it"
          fi
          sed 's/^/    /' "$root.log"
        elif [ "$mode" = absent ]; then
          [ -z "$committed" ] || reason="committed, but regen deletes it"
        elif [ -z "$committed" ]; then
          reason="missing from the tree, but regen writes it"
        elif ! cmp -s "$root/$path" "$committed"; then
          reason="differs from what regen writes"
        fi
        if [ -n "''${reason:-}" ]; then
          echo "stale: $path ($reason)"
          if [ -n "$committed" ] && [ -f "$root/$path" ]; then
            diff -u "$committed" "$root/$path" | sed -n '3,22p' | sed 's/^/    /'
          fi
          stale[$path]=1
        fi
      }
      ${runLines}
      if [ "''${#stale[@]}" -gt 0 ]; then
        echo 'regen is clean: '"''${#stale[@]}"' stale path(s); run `nix run .#regen` and commit the result'
        exit 1
      fi
    '';

  committed =
    path:
    let
      p = ../../. + "/${path}";
    in
    if builtins.pathExists p then p else null;

  realRows = artifacts.rows;
  realFiles = lib.listToAttrs (map (r: lib.nameValuePair r.path (committed r.path)) realRows);

  # Fixtures: tiny rows against tiny committed files, run through the same
  # script as the real tree.
  file = name: text: pkgs.writeText name text;
  whole = {
    path = "gen.txt";
    content = "generated\n";
  };
  spliced = {
    path = "doc.md";
    content = "generated\n";
    beginMarker = "<!-- BEGIN X -->";
    endMarker = "<!-- END X -->";
  };
  gone = {
    path = "old.txt";
    absent = true;
  };
  doc = body: file "doc.md" "free prose\n<!-- BEGIN X -->\n${body}<!-- END X -->\nmore prose\n";

  fact = {
    name = "x";
    docPath = "x.go";
    blockName = "X";
    sourceDesc = "x";
    beginMarker = "<!-- BEGIN -->\n";
    endMarker = "<!-- END -->";
    generated = "package x\n";
  };
  shaped = artifacts.documentedFactRow;

  accepted = {
    rows = [
      whole
      spliced
      gone
    ];
    files = {
      "gen.txt" = file "gen.txt" "generated\n";
      "doc.md" = doc "generated\n";
      "old.txt" = null;
    };
  };

  rejected = [
    {
      name = "stale whole file";
      rows = [ whole ];
      files."gen.txt" = file "gen.txt" "hand edited\n";
      want = [ "stale: gen.txt" ];
    }
    {
      name = "whole file missing from the tree";
      rows = [ whole ];
      files."gen.txt" = null;
      want = [ "stale: gen.txt" ];
    }
    {
      name = "stale marker region";
      rows = [ spliced ];
      files."doc.md" = doc "hand edited\n";
      want = [ "stale: doc.md" ];
    }
    {
      name = "missing marker";
      rows = [ spliced ];
      files."doc.md" = file "doc.md" "free prose\n<!-- BEGIN X -->\ngenerated\n";
      want = [
        "stale: doc.md"
        "markers are missing"
      ];
    }
    {
      name = "missing begin marker";
      rows = [ spliced ];
      files."doc.md" = file "doc.md" "free prose\ngenerated\n<!-- END X -->\nmore prose\n";
      want = [
        "stale: doc.md"
        "markers are missing"
      ];
    }
    # splice must see the begin line exactly once and one end line after it; a
    # gofmt-re-indented BEGIN once made regen a silent no-op (issue #6137).
    {
      name = "begin marker re-indented";
      rows = [ spliced ];
      files."doc.md" =
        file "doc.md" "free prose\n  <!-- BEGIN X -->\ngenerated\n<!-- END X -->\nmore prose\n";
      want = [
        "stale: doc.md"
        "markers are missing"
      ];
    }
    {
      name = "end marker re-indented";
      rows = [ spliced ];
      files."doc.md" =
        file "doc.md" "free prose\n<!-- BEGIN X -->\ngenerated\n  <!-- END X -->\nmore prose\n";
      want = [
        "stale: doc.md"
        "markers are missing"
      ];
    }
    {
      name = "begin marker twice";
      rows = [ spliced ];
      files."doc.md" =
        file "doc.md" "<!-- BEGIN X -->\na\n<!-- END X -->\nprose\n<!-- BEGIN X -->\nb\n<!-- END X -->\n";
      want = [
        "stale: doc.md"
        "markers are missing"
      ];
    }
    {
      name = "end marker twice";
      rows = [ spliced ];
      files."doc.md" =
        file "doc.md" "<!-- BEGIN X -->\ngenerated\n<!-- END X -->\nprose\n<!-- END X -->\n";
      want = [
        "stale: doc.md"
        "markers are missing"
      ];
    }
    {
      name = "end marker before begin marker";
      rows = [ spliced ];
      files."doc.md" =
        file "doc.md" "free prose\n<!-- END X -->\ngenerated\n<!-- BEGIN X -->\nmore prose\n";
      want = [
        "stale: doc.md"
        "markers are missing"
      ];
    }
    {
      name = "deleted path still committed";
      rows = [ gone ];
      files."old.txt" = file "old.txt" "left behind\n";
      want = [ "stale: old.txt" ];
    }
    {
      name = "every stale path is named, not the first";
      rows = [
        whole
        spliced
        gone
      ];
      files = {
        "gen.txt" = file "gen.txt" "hand edited\n";
        "doc.md" = file "doc.md" "no markers\n";
        "old.txt" = file "old.txt" "left behind\n";
      };
      want = [
        "stale: gen.txt"
        "stale: doc.md"
        "stale: old.txt"
        "3 stale path(s)"
        "nix run .#regen"
      ];
    }
    {
      name = "spliced file missing from the tree";
      rows = [ spliced ];
      files."doc.md" = null;
      want = [
        "stale: doc.md"
        "missing from the tree"
      ];
    }

    # A bad row must fail evaluation, never skip gofmt or the compare.
    {
      name = "mistyped key";
      mustThrow = artifacts.validateRows [
        {
          path = "x.go";
          content = "package x\n";
          gofnt = true;
        }
      ];
    }
    {
      name = "gofmt not a bool";
      mustThrow = artifacts.validateRows [
        {
          path = "x.go";
          content = "package x\n";
          gofmt = "yes";
        }
      ];
    }
    {
      name = "begin marker without an end marker";
      mustThrow = artifacts.validateRows [
        {
          path = "x.md";
          content = "x\n";
          beginMarker = "<!-- BEGIN -->";
        }
      ];
    }
    {
      name = "goCopy of a file that does not open with a package clause";
      mustThrow = artifacts.goCopy "sdk/x_gen.go" ".shellcheckrc";
    }
    {
      name = "whole-file path twice";
      mustThrow = artifacts.validateRows [
        whole
        whole
      ];
    }
    {
      name = "path both written and deleted";
      mustThrow = artifacts.validateRows [
        whole
        (gone // { path = whole.path; })
      ];
    }
    {
      name = "whole-file row and spliced row on one path";
      mustThrow = artifacts.validateRows [
        whole
        (spliced // { path = whole.path; })
      ];
    }
    {
      name = "two spliced rows with the same markers";
      mustThrow = artifacts.validateRows [
        spliced
        (spliced // { content = "other\n"; })
      ];
    }
    # The path the real registry rows take: the shape asserts, then the row
    # conversion.
    {
      name = "documented fact with an unknown key";
      mustThrow = shaped (fact // { postSplise = "gofmt"; });
    }
    {
      name = "documented fact with a postSplice outside the vocabulary";
      mustThrow = shaped (fact // { postSplice = "Gofmt"; });
    }
    {
      name = "documented fact whose beginMarker lacks its trailing newline";
      mustThrow = shaped (fact // { beginMarker = "<!-- BEGIN -->"; });
    }
    {
      name = "documented fact whose endMarker has a trailing newline";
      mustThrow = shaped (fact // { endMarker = "<!-- END -->\n"; });
    }
    {
      name = "documented fact whose generated lacks its trailing newline";
      mustThrow = shaped (fact // { generated = "package x"; });
    }
  ];

  buildCases = builtins.filter (c: !(c ? mustThrow)) rejected;
  # tryEval forces only to WHNF, so deepSeq makes a lazy throw fire here.
  letThrough = builtins.filter (
    c: c ? mustThrow && (builtins.tryEval (builtins.deepSeq c.mustThrow null)).success
  ) rejected;

  caseScript = c: ''
    echo "case: ${c.name}"
    mkdir -p "case-${lib.strings.sanitizeDerivationName c.name}"
    cd "case-${lib.strings.sanitizeDerivationName c.name}"
    if output=$(${mkClean { inherit (c) rows files; }} 2>&1); then
      echo "regen-clean accepted a tree it must reject: ${c.name}"
      exit 1
    fi
    ${lib.concatMapStrings (w: ''
      grep -qF -- ${lib.escapeShellArg w} <<<"$output" || {
        echo "regen-clean's output does not say ${lib.escapeShellArg w}:"
        echo "$output"
        exit 1
      }
    '') c.want}
    cd ..
  '';
in
{
  regen-clean =
    assert lib.assertMsg (letThrough == [ ])
      "regen-clean accepted rows it must reject at evaluation: ${
        lib.concatMapStringsSep ", " (c: c.name) letThrough
      }";
    pkgs.runCommand "regen-clean" { nativeBuildInputs = [ pkgs.gnugrep ]; } ''
      ${lib.concatMapStrings caseScript buildCases}
      mkdir accepted
      (cd accepted && ${mkClean accepted})
      mkdir real
      cd real
      ${mkClean {
        rows = realRows;
        files = realFiles;
      }}
      touch $out
    '';
}
