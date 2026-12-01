# Drift parity between the check-hygiene skill's timing-failure section and
# templates/default/prompts/fragments/check-hygiene-unbaked.md (issue #7699).
# Unlike the tdd/commit/code-review pairs, the skill is harness-owned and
# vendored, so the check is a byte comparison rather than mkFragmentParity's
# shared-clause match against an upstream copy.
{ pkgs, ... }:
let
  checkHygieneSkill = ../../templates/default/skills/check-hygiene/SKILL.md;
  checkHygieneUnbaked = ../../templates/default/prompts/fragments/check-hygiene-unbaked.md;
in
{
  # The unbaked arm restates the skill's timing-failure section so a Box
  # without the skill still gets it in CHECK: the fragment must equal the
  # section body, heading excluded, so the two cannot drift.
  check-hygiene-unbaked-parity = pkgs.runCommand "check-hygiene-unbaked-parity" { } ''
    awk '/^## A check that fails intermittently or on time$/{f=1; getline; next} /^## /{f=0} f' \
      ${checkHygieneSkill} > section.txt
    [ -s section.txt ]
    cmp section.txt ${checkHygieneUnbaked}
    touch $out
  '';
}
