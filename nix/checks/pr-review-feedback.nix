# PR_REVIEW_FEEDBACK (ADR 0080, proposed in #8149) and PR_REVIEW_BOT_FEEDBACK
# (ADR 0082) pinned at eval time through the real lib/mkHarness.nix entry
# point: PR_REVIEW_FEEDBACK requires a CODE_FORGE row that is prReviewCapable
# (github and forgejo today), PR_REVIEW_BOT_FEEDBACK additionally requires
# PR_REVIEW_FEEDBACK and a row that is prReviewBotCapable (github only today),
# and both are inert when off.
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
    codeForge: forgeOptions:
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
            forge = {
              backend = codeForge;
              prReviewFeedback = true;
            }
            // forgeOptions;
            issues.tracker = "local";
          };
        }
      ).packages.${system}.spindrift.drvPath
    ).success;
  # Every backend row selectable as CODE_FORGE; github is the only
  # prReviewBotCapable one today.
  codeForgeRows = builtins.filter (r: r.validAsCodeForge or false) (
    import ../../lib/backends/default.nix
  );
  codeForgeNames = map (r: r.name) codeForgeRows;
  withBot =
    codeForge: feedback: bot:
    (withForge codeForge feedback) // { prReviewBotFeedback = bot; };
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
    assert assertMsg (evaluates (
      withForge "forgejo" true
    )) "forgejo is prReviewCapable, so the knob must evaluate";
    assert assertMsg (evaluatesViaFlake "github" { }) "the flake option must evaluate on github";
    assert assertMsg (evaluatesViaFlake "forgejo" { }) "the flake option must evaluate on forgejo";
    assert assertMsg (!evaluatesViaFlake "git" { }) "the flake option must fail on a non-capable forge";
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
        codeForge = "git";
        row = { };
      };
    in
    assert assertMsg (
      msg != null
      && hasInfix "PR_REVIEW_FEEDBACK" msg
      && hasInfix "CODE_FORGE=git" msg
      && hasInfix "prReviewCapable" msg
    ) "the message must name the knob, the forge and the missing capability";
    pkgs.runCommand "pr-review-feedback-requires-capable-forge" { } "touch $out";

  pr-review-bot-feedback-requires-feedback-and-capable-forge =
    assert assertMsg (evaluates (
      withBot "github" true true
    )) "github is prReviewBotCapable, so the knob must evaluate with PR_REVIEW_FEEDBACK on";
    assert assertMsg (evaluatesViaFlake "github" {
      prReviewBotFeedback = true;
    }) "the flake option must evaluate on github";
    assert assertMsg (
      !evaluates (withBot "github" false true)
    ) "the knob without PR_REVIEW_FEEDBACK must fail";
    assert assertMsg (
      !evaluatesViaFlake "github" {
        prReviewFeedback = false;
        prReviewBotFeedback = true;
      }
    ) "the flake option without prReviewFeedback must fail";
    assert assertMsg (builtins.all (f: !evaluates (withBot f true true)) (
      map (r: r.name) (builtins.filter (r: !(r.prReviewBotCapable or false)) codeForgeRows)
    )) "the knob on must fail on every forge row that is not prReviewBotCapable";
    assert assertMsg (builtins.all (
      f: evaluates (withBot f false false)
    ) codeForgeNames) "the knob off must evaluate on every forge";
    # Same as above: the messages are pinned through the pure function.
    let
      missingFeedback = prReviewFeedback.botFeedbackError {
        enabled = true;
        feedback = false;
        codeForge = "github";
        row = {
          prReviewBotCapable = true;
        };
      };
      incapable = prReviewFeedback.botFeedbackError {
        enabled = true;
        feedback = true;
        codeForge = "forgejo";
        row = { };
      };
    in
    assert assertMsg (
      missingFeedback != null
      && hasInfix "PR_REVIEW_BOT_FEEDBACK" missingFeedback
      && hasInfix "PR_REVIEW_FEEDBACK" missingFeedback
    ) "the missing-feedback message must name both knobs";
    assert assertMsg (
      incapable != null
      && hasInfix "PR_REVIEW_BOT_FEEDBACK" incapable
      && hasInfix "CODE_FORGE=forgejo" incapable
      && hasInfix "prReviewBotCapable" incapable
    ) "the capability message must name the knob, the forge and the missing capability";
    pkgs.runCommand "pr-review-bot-feedback-requires-feedback-and-capable-forge" { } "touch $out";
}
