# PR_REVIEW_FEEDBACK (ADR 0080, proposed in #8149) pinned at eval time through
# the real lib/mkHarness.nix entry point: the knob requires a CODE_FORGE row
# that is prReviewCapable (github only today), and is inert when off.
{
  pkgs,
  nixpkgs,
  flake-parts,
  system,
  ...
}:
let
  inherit (pkgs.lib) assertMsg hasInfix;
  prReviewFeedback = import ../../lib/pr-review-feedback.nix;

  # .drvPath walks mkHarness's assert chain without an image build.
  evaluates =
    defaults:
    (builtins.tryEval
      (import ../../lib/mkHarness.nix {
        inherit nixpkgs system defaults;
        packages = p: [ p.hello ];
      }).spindrift.drvPath
    ).success;
  # The same knob through the flake option, which is how a Consumer sets it.
  evaluatesViaFlake =
    codeForge:
    (builtins.tryEval
      (flake-parts.lib.mkFlake
        {
          inputs = {
            inherit nixpkgs;
            self.outPath = ../../.;
          };
        }
        {
          systems = [ system ];
          imports = [ ../../lib/flakeModule.nix ];
          perSystem.spindrift = {
            infra.image.packages = p: [ p.hello ];
            forge.backend = codeForge;
            forge.prReviewFeedback = true;
            issues.tracker = "local";
          };
        }
      ).packages.${system}.spindrift.drvPath
    ).success;
  withForge = codeForge: on: {
    inherit codeForge;
    issueTracker = "local";
    prReviewFeedback = on;
  };
in
{
  pr-review-feedback-requires-capable-forge =
    assert assertMsg (evaluates (
      withForge "github" true
    )) "github is prReviewCapable, so the knob must evaluate";
    assert assertMsg (!evaluates (withForge "forgejo" true)) "forgejo is not prReviewCapable";
    assert assertMsg (evaluatesViaFlake "github") "the flake option must evaluate on github";
    assert assertMsg (!evaluatesViaFlake "forgejo") "the flake option must fail on forgejo";
    assert assertMsg (!evaluates (withForge "git" true)) "git is not prReviewCapable";
    assert assertMsg (!evaluates (withForge "local" true)) "local is not prReviewCapable";
    assert assertMsg (builtins.all (f: evaluates (withForge f false)) [
      "github"
      "forgejo"
      "git"
      "local"
    ]) "the knob off must evaluate on every forge";
    # tryEval cannot read a throw's message, so the message is pinned through
    # the pure function mkHarness throws from.
    let
      msg = prReviewFeedback.capabilityError {
        enabled = true;
        codeForge = "forgejo";
        row = { };
      };
    in
    assert assertMsg (
      msg != null
      && hasInfix "PR_REVIEW_FEEDBACK" msg
      && hasInfix "CODE_FORGE=forgejo" msg
      && hasInfix "prReviewCapable" msg
    ) "the message must name the knob, the forge and the missing capability";
    pkgs.runCommand "pr-review-feedback-requires-capable-forge" { } "touch $out";
}
