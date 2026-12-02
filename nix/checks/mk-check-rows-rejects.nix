# Proof that helpers/mk-check-rows.nix can fail (issue #7781): one accept case
# and one reject table, never the real Check row table. A check helper is
# proven able to fail once, so no row of the real table carries a self-test.
{ pkgs, ... }:
let
  inherit (pkgs) lib;
  mkCheckRows = import ./helpers/mk-check-rows.nix { inherit lib; };

  row = attrs: {
    guards = "the fixture stays green.";
    dependsOn = "CI";
    inherit attrs;
  };

  rows = {
    a = row 2;
    b = row 1;
  };
  files = [
    "a"
    "b"
  ];
  good = {
    a = {
      one = "1";
      two = "2";
    };
    b.three = "3";
  };

  mk = args: mkCheckRows ({ inherit rows files; } // args);
  mergeNames = args: byKey: builtins.attrNames ((mk args).merge byKey);

  accepted =
    mergeNames { } good == [
      "one"
      "three"
      "two"
    ];

  cases = [
    {
      name = "budget below the attr count";
      run = mergeNames {
        rows = rows // {
          a = row 1;
        };
      } good;
    }
    {
      name = "file with no row";
      run = mergeNames { rows = removeAttrs rows [ "b" ]; } good;
    }
    {
      name = "row for a file that is not on disk";
      run = mergeNames {
        rows = rows // {
          gone = row 1;
        };
      } good;
    }
    {
      name = "row missing guards";
      run = mergeNames {
        rows = rows // {
          b = removeAttrs rows.b [ "guards" ];
        };
      } good;
    }
    {
      name = "dependsOn outside Consumer, Box, CI";
      run = mergeNames {
        rows = rows // {
          b = rows.b // {
            dependsOn = "Nobody";
          };
        };
      } good;
    }
    {
      name = "row missing attrs";
      run = mergeNames {
        rows = rows // {
          b = removeAttrs rows.b [ "attrs" ];
        };
      } good;
    }
    {
      name = "attrs a string, not an integer";
      run = mergeNames {
        rows = rows // {
          b = row "2";
        };
      } good;
    }
    {
      name = "empty guards sentence";
      run = mergeNames {
        rows = rows // {
          b = rows.b // {
            guards = "";
          };
        };
      } good;
    }
    {
      name = "parent file over its own budget while its nested child's budget is large";
      run =
        (mk {
          rows = rows // {
            a = row 1;
            "a/x" = row 5;
          };
          files = files ++ [ "a/x" ];
        }).checked
          "a"
          good.a;
    }
    {
      name = "extraArgs naming an argument the pool lacks";
      run =
        (mk {
          rows = rows // {
            b = rows.b // {
              extraArgs = [ "nope" ];
            };
          };
        }).extraArgsOf
          { }
          "b";
    }
    {
      name = "two files defining the same attr";
      run = mergeNames { } (
        good
        // {
          b = {
            two = "again";
          };
        }
      );
    }
  ];

  stray = builtins.filter (c: (builtins.tryEval c.run).success) cases;
in
{
  mk-check-rows-accepts =
    assert lib.assertMsg accepted "mk-check-rows: a valid table must merge to the union of its checks";
    pkgs.runCommand "mk-check-rows-accepts" { } "touch $out";

  mk-check-rows-rejects =
    assert lib.assertMsg (stray == [ ])
      "mk-check-rows: accepted a table it must reject: ${lib.concatMapStringsSep ", " (c: c.name) stray}";
    pkgs.runCommand "mk-check-rows-rejects" { } "touch $out";
}
