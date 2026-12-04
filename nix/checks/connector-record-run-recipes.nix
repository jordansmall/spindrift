# Issue #7041: runs the "consecutive clean runs" Connector-record recipe in
# docs/reference.md, extracted as written, over small fixture log sets, so doc
# and check cannot drift.
#
# The recipe needs an audit file with at least one decision entry (the sandbox
# totals line is not one), no refusal, and an empty or absent `.log`; a live
# file-name pid is in flight and skipped, not dirty. `finished=1` (CI-fetched
# logs, all ended) counts a live pid by content instead.
{ pkgs, ... }:
{
  connector-record-run-recipes =
    pkgs.runCommand "connector-record-run-recipes"
      {
        nativeBuildInputs = [
          pkgs.gawk
          pkgs.jq
        ];
        LOCALE_ARCHIVE = "${pkgs.glibcLocales}/lib/locale/locale-archive";
        docs = ../../docs/reference.md;
      }
      ''
        # The first ```sh block whose body holds the marker; empty if none.
        extract() {
          awk -v m="$1" '
            /^```sh$/ { inb = 1; body = ""; next }
            /^```$/ { if (inb && index(body, m)) { printf "%s", body; exit } inb = 0; next }
            inb { body = body $0 "\n" }' "$docs"
        }
        extract connector=github > connector.sh
        fail=0
        for r in connector.sh; do
          if ! grep -q '^logs=\.spindrift/logs$' "$r"; then
            echo "FAIL: $r has no logs= line: no recipe extracted into it from docs/reference.md" >&2
            exit 1
          fi
          sed 's/^finished=$/finished=1/' "$r" > "''${r%.sh}-finished.sh"
          if ! grep -q '^finished=1$' "''${r%.sh}-finished.sh"; then
            echo "FAIL: $r has no 'finished=' toggle line to derive the finished=1 variant" >&2
            fail=1
          fi
        done

        run() { # <name> <recipe> <expected> <dir>
          actual=$(cd "$4" && bash "$OLDPWD/$2" 2>&1)
          if [ "$actual" = "$(printf '%s consecutive clean runs (cut-over bar: 20)' "$3")" ]; then
            echo "ok   $1: $3"
          else
            echo "FAIL $1: want $3, got: $actual"
            fail=1
          fi
        }
        mkcase() { rm -rf "case-$1"; mkdir -p "case-$1/.spindrift/logs"; echo "case-$1/.spindrift/logs"; }

        export LC_ALL=en_US.UTF-8
        probe=$(printf '2026-11-14T10:00:00+01:00\tclean\n\tdirty\n' | sort -r | head -n1)
        if [ "$probe" != "$(printf '\tdirty')" ]; then
          echo "FAIL harness: en_US.UTF-8 sort -r did not put the stamp-less line first: $probe"
          exit 1
        fi

        dead_pid=999999999 # above Linux's pid_max (4194304), so never a live process
        # Connector record pair: <dir> <stamp> <pid> then the audit lines
        conn_stem() { echo "$1/connector-github-$2-$3"; }
        conn_audit() { # <stem> <decision>...
          s=$1; shift
          : > "$s.audit.jsonl"
          for dec in "$@"; do
            printf '{"route":"GET /repos","method":"GET","status":200,"decision":"%s"}\n' "$dec" >> "$s.audit.jsonl"
          done
        }
        conn_clean() { conn_audit "$(conn_stem "$1" "$2" "$3")" allowed allowed; }
        # The sandbox totals line a process appends at exit: no decision key.
        conn_totals() {
          echo '{"sandbox_start_ns":1,"sandbox_calls":2,"sandbox_host_calls":3,"sandbox_hop_ns":4}' >> "$(conn_stem "$1" "$2" "$3").audit.jsonl"
        }


        d=$(mkcase conn1)
        conn_clean "$d" 20261114T090000Z $dead_pid
        conn_clean "$d" 20261114T100000Z $dead_pid
        : > "$(conn_stem "$d" 20261114T100000Z $dead_pid).log" # an empty log is clean
        conn_clean "$d" 20261114T110000Z $dead_pid
        run connector-all-clean connector.sh 3 case-conn1

        d=$(mkcase conn2)
        conn_clean "$d" 20261114T090000Z $dead_pid
        conn_audit "$(conn_stem "$d" 20261114T100000Z $dead_pid)" allowed refused
        conn_clean "$d" 20261114T110000Z $dead_pid
        conn_clean "$d" 20261114T120000Z $dead_pid
        run connector-refusal-ends-streak connector.sh 2 case-conn2

        d=$(mkcase conn3)
        conn_clean "$d" 20261114T090000Z $dead_pid
        conn_clean "$d" 20261114T100000Z $dead_pid
        echo '{"op":"Issue","error":"boom"}' > "$(conn_stem "$d" 20261114T100000Z $dead_pid).log"
        conn_clean "$d" 20261114T110000Z $dead_pid
        run connector-read-error-ends-streak connector.sh 1 case-conn3

        # A process that made no Connector request proves nothing.
        d=$(mkcase conn4)
        conn_clean "$d" 20261114T090000Z $dead_pid
        conn_audit "$(conn_stem "$d" 20261114T100000Z $dead_pid)"
        conn_clean "$d" 20261114T110000Z $dead_pid
        run connector-empty-audit-ends-streak connector.sh 1 case-conn4

        # The sandbox totals line is not an entry: alone it proves nothing,
        # and after real entries it leaves the run clean.
        d=$(mkcase conn4t)
        conn_clean "$d" 20261114T090000Z $dead_pid
        conn_audit "$(conn_stem "$d" 20261114T100000Z $dead_pid)"
        conn_totals "$d" 20261114T100000Z $dead_pid
        conn_clean "$d" 20261114T110000Z $dead_pid
        conn_totals "$d" 20261114T110000Z $dead_pid
        run connector-totals-only-audit-ends-streak connector.sh 1 case-conn4t
        d=$(mkcase conn4c)
        conn_clean "$d" 20261114T090000Z $dead_pid
        conn_totals "$d" 20261114T090000Z $dead_pid
        conn_clean "$d" 20261114T100000Z $dead_pid
        conn_totals "$d" 20261114T100000Z $dead_pid
        run connector-totals-after-entries-counts connector.sh 2 case-conn4c

        # A load failure leaves an error line and no audit file.
        d=$(mkcase conn5)
        conn_clean "$d" 20261114T090000Z $dead_pid
        echo '{"op":"Issue","error":"load"}' > "$(conn_stem "$d" 20261114T100000Z $dead_pid).log"
        conn_clean "$d" 20261114T110000Z $dead_pid
        run connector-log-without-audit-ends-streak connector.sh 1 case-conn5

        # A live pid is in flight on a live host, but counts by content when
        # the logs are fetched (finished=1).
        d=$(mkcase conn6)
        conn_clean "$d" 20261114T090000Z $dead_pid
        conn_clean "$d" 20261114T100000Z $dead_pid
        conn_audit "$(conn_stem "$d" 20261114T110000Z $$)" allowed refused
        run connector-in-flight-newest connector.sh 2 case-conn6
        run connector-finished-refusal-dirty connector-finished.sh 0 case-conn6

        d=$(mkcase conn7)
        conn_clean "$d" 20261114T090000Z $dead_pid
        conn_clean "$d" 20261114T100000Z $$
        run connector-finished-clean-counts connector-finished.sh 2 case-conn7

        [ "$fail" = 0 ] || exit 1
        touch "$out"
      '';
}
