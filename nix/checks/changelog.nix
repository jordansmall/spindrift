{ pkgs, ... }:
{
  # release-please never emits an `[Unreleased]` heading, so one in
  # CHANGELOG.md is a stale hand-inserted duplicate (issue #614). The
  # changelog-sections map itself is rendered by regen, not checked here.
  changelog-no-unreleased =
    let
      inherit (pkgs.lib)
        assertMsg
        any
        concatStringsSep
        splitString
        toLower
        trim
        ;
      # Checked line by line because hasInfix's `.*pattern.*` regex backtracks
      # over a 100+KB file and segfaults. This is a size limit, not an escaping
      # problem, because hasInfix already escapes its pattern.
      changelogLines = splitString "\n" (builtins.readFile ../../CHANGELOG.md);
      # Collapses internal runs of spaces and tabs so "##  [Unreleased]" and
      # "##\t[Unreleased]" compare equal to the canonical heading; trim alone
      # only strips the ends.
      collapseWs =
        s: concatStringsSep " " (builtins.filter builtins.isString (builtins.split "[ \t]+" s));
      isUnreleasedHeading = line: toLower (collapseWs (trim line)) == "## [unreleased]";
    in
    # Self-test (issue #666, extended #897) pins isUnreleasedHeading's
    # normalization before the real file below relies on it. ### never matches:
    # per CHANGELOG.md's convention (see VERSIONING.md#what-lands-in-the-changelog)
    # ## is always a release heading and ### is always a section heading.
    assert assertMsg (isUnreleasedHeading "## [Unreleased] ")
      "isUnreleasedHeading must match a heading with trailing whitespace";
    assert assertMsg (isUnreleasedHeading "## [unreleased]")
      "isUnreleasedHeading must match case-insensitively";
    assert assertMsg (isUnreleasedHeading "## [Unreleased]")
      "isUnreleasedHeading must match the canonical heading";
    assert assertMsg (!isUnreleasedHeading "### [Unreleased]")
      "isUnreleasedHeading must not match a section-level heading (### is always a section, not a release, per CHANGELOG.md's convention)";
    assert assertMsg (isUnreleasedHeading "##  [Unreleased]")
      "isUnreleasedHeading must match a heading with doubled internal whitespace";
    assert assertMsg (isUnreleasedHeading "##\t[Unreleased]")
      "isUnreleasedHeading must match a heading with a tab in place of a space";
    assert assertMsg (
      !isUnreleasedHeading "##  [1.0.0]"
    ) "isUnreleasedHeading must not match a versioned heading even with doubled internal whitespace";
    assert assertMsg (!any isUnreleasedHeading changelogLines)
      "CHANGELOG.md contains a stale ## [Unreleased] heading; release-please never emits one, remove the hand-inserted block";
    pkgs.runCommand "changelog-no-unreleased" { } "touch $out";
}
