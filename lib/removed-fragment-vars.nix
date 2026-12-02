# Fragment variables the prompt assembler no longer substitutes, or is retiring,
# keyed by bare name, with the issue that did so. The launcher's substitute
# passes an unknown ${...} token through verbatim, so a Consumer prompt override
# still writing a removed one would ship the literal token to the model.
#
# `severity` is "removed" (the default) or "deprecated". A removed var is no
# longer in lib/fragments.nix and makes the build and the launcher reject the
# prompt. A deprecated var is still a live fragments.nix var; it only warns,
# naming `replacement` (a bare var name, required for a deprecated row), at
# eval time and again at run time.
#
# A removed row carries `removedIn`, a deprecated one `deprecatedIn`, the release
# it shipped in; lib/removed-surfaces.nix holds the expiry rule.
#
# Eval-time scan coverage: see removedFragmentVarHits in lib/mkHarness.nix.
# The launcher's runtime check is the table `nix run .#regen` renders from this
# file into cmd/launcher/internal/promptassembly/removed_vars_gen.go. A targeted
# list on purpose, never a reject of every unknown token: legitimate
# pass-through ${...} text must keep rendering.
{
  # The six removedIn = "0.23.0" rows predate this table: 0.23.0 is the latest
  # release they could have shipped in, so their expiry is an upper bound.
  CAVEMAN_STEP_WORKER = {
    issue = 4562;
    removedIn = "0.23.0";
  };
  REVIEW_LOOP_INLINE_STEP = {
    issue = 4291;
    removedIn = "0.23.0";
  };
  CODE_COMMENTS_STEP = {
    issue = 3505;
    removedIn = "0.23.0";
  };
  COMMIT_STEP = {
    issue = 3222;
    removedIn = "0.23.0";
  };
  CODE_REVIEW_STEP = {
    issue = 3222;
    removedIn = "0.23.0";
  };
  TDD_STEP = {
    issue = 3219;
    removedIn = "0.23.0";
  };
  ISSUE_READ_GITHUB_STEP = {
    issue = 5646;
    severity = "deprecated";
    deprecatedIn = "0.29.0";
    replacement = "ISSUE_READ_STEP";
  };
  ISSUE_READ_LOCAL_STEP = {
    issue = 5646;
    severity = "deprecated";
    deprecatedIn = "0.29.0";
    replacement = "ISSUE_READ_STEP";
  };
  ISSUE_READ_FORGEJO_STEP = {
    issue = 5646;
    severity = "deprecated";
    deprecatedIn = "0.29.0";
    replacement = "ISSUE_READ_STEP";
  };
  RESEARCH_ISSUE_READ_GITHUB_STEP = {
    issue = 5647;
    severity = "deprecated";
    deprecatedIn = "0.29.0";
    replacement = "RESEARCH_ISSUE_READ_STEP";
  };
  RESEARCH_ISSUE_READ_LOCAL_STEP = {
    issue = 5647;
    severity = "deprecated";
    deprecatedIn = "0.29.0";
    replacement = "RESEARCH_ISSUE_READ_STEP";
  };
  RESEARCH_ISSUE_READ_FORGEJO_STEP = {
    issue = 5647;
    severity = "deprecated";
    deprecatedIn = "0.29.0";
    replacement = "RESEARCH_ISSUE_READ_STEP";
  };
  SCOUT_ISSUE_READ_GITHUB_STEP = {
    issue = 5647;
    severity = "deprecated";
    deprecatedIn = "0.29.0";
    replacement = "SCOUT_ISSUE_READ_STEP";
  };
  SCOUT_ISSUE_READ_FORGEJO_STEP = {
    issue = 5647;
    severity = "deprecated";
    deprecatedIn = "0.29.0";
    replacement = "SCOUT_ISSUE_READ_STEP";
  };
  FILER_DEDUP_SEARCH_STEP = {
    issue = 5647;
    severity = "deprecated";
    deprecatedIn = "0.29.0";
    replacement = "FILER_DEDUP_STEP";
  };
  FILER_DEDUP_SEARCH_FORGEJO_STEP = {
    issue = 5647;
    severity = "deprecated";
    deprecatedIn = "0.29.0";
    replacement = "FILER_DEDUP_STEP";
  };
  FILER_DEDUP_SEARCH_LOCAL_STEP = {
    issue = 5647;
    severity = "deprecated";
    deprecatedIn = "0.29.0";
    replacement = "FILER_DEDUP_STEP";
  };
  RESEARCH_VERDICT_GITHUB_STEP = {
    issue = 6901;
    removedIn = "0.33.0";
  };
  RESEARCH_VERDICT_GITHUB_READONLY_STEP = {
    issue = 5647;
    severity = "deprecated";
    deprecatedIn = "0.29.0";
    replacement = "RESEARCH_VERDICT_RELAY_STEP";
  };
  RESEARCH_VERDICT_GITHUB_READONLY_SOCKET_STEP = {
    issue = 5647;
    severity = "deprecated";
    deprecatedIn = "0.29.0";
    replacement = "RESEARCH_VERDICT_RELAY_SOCKET_STEP";
  };
  RESEARCH_VERDICT_LOCAL_STEP = {
    issue = 5647;
    severity = "deprecated";
    deprecatedIn = "0.29.0";
    replacement = "RESEARCH_VERDICT_RELAY_STEP";
  };
  RESEARCH_VERDICT_LOCAL_SOCKET_STEP = {
    issue = 5647;
    severity = "deprecated";
    deprecatedIn = "0.29.0";
    replacement = "RESEARCH_VERDICT_RELAY_SOCKET_STEP";
  };
  RESEARCH_VERDICT_FORGEJO_STEP = {
    issue = 6901;
    removedIn = "0.33.0";
  };
  RESEARCH_VERDICT_FORGEJO_READONLY_STEP = {
    issue = 5647;
    severity = "deprecated";
    deprecatedIn = "0.29.0";
    replacement = "RESEARCH_VERDICT_RELAY_STEP";
  };
  RESEARCH_VERDICT_FORGEJO_READONLY_SOCKET_STEP = {
    issue = 5647;
    severity = "deprecated";
    deprecatedIn = "0.29.0";
    replacement = "RESEARCH_VERDICT_RELAY_SOCKET_STEP";
  };
  RESEARCH_OUTCOME_LANDING_GITHUB_STEP = {
    issue = 6901;
    removedIn = "0.33.0";
  };
  RESEARCH_OUTCOME_LANDING_FORGEJO_STEP = {
    issue = 6901;
    removedIn = "0.33.0";
  };
  ISSUE_BLOCKED_COMMENT_GITHUB_STEP = {
    issue = 6901;
    removedIn = "0.33.0";
  };
  ISSUE_BLOCKED_COMMENT_GITHUB_READONLY_STEP = {
    issue = 5647;
    severity = "deprecated";
    deprecatedIn = "0.29.0";
    replacement = "ISSUE_BLOCKED_COMMENT_RELAY_STEP";
  };
  ISSUE_BLOCKED_COMMENT_LOCAL_STEP = {
    issue = 5647;
    severity = "deprecated";
    deprecatedIn = "0.29.0";
    replacement = "ISSUE_BLOCKED_COMMENT_RELAY_STEP";
  };
  ISSUE_BLOCKED_COMMENT_FORGEJO_STEP = {
    issue = 6901;
    removedIn = "0.33.0";
  };
  ISSUE_BLOCKED_COMMENT_FORGEJO_READONLY_STEP = {
    issue = 5647;
    severity = "deprecated";
    deprecatedIn = "0.29.0";
    replacement = "ISSUE_BLOCKED_COMMENT_RELAY_STEP";
  };
  FILER_FILE_DIRECT_STEP = {
    issue = 6901;
    removedIn = "0.33.0";
  };
  FILER_FILE_DIRECT_FORGEJO_STEP = {
    issue = 6901;
    removedIn = "0.33.0";
  };
  FILER_LABEL_DIRECT_STEP = {
    issue = 6901;
    removedIn = "0.33.0";
  };
  FILER_LABEL_DIRECT_FORGEJO_STEP = {
    issue = 6901;
    removedIn = "0.33.0";
  };
  FIX_CI_READ_GITHUB_STEP = {
    issue = 5647;
    severity = "deprecated";
    deprecatedIn = "0.29.0";
    replacement = "FIX_CI_READ_STEP";
  };
  FIX_CI_READ_FORGEJO_STEP = {
    issue = 5647;
    severity = "deprecated";
    deprecatedIn = "0.29.0";
    replacement = "FIX_CI_READ_STEP";
  };
  OPEN_PR_CREATE_READ_WRITE_STEP = {
    issue = 6901;
    removedIn = "0.33.0";
  };
  OPEN_PR_CREATE_READ_WRITE_FORGEJO_STEP = {
    issue = 6901;
    removedIn = "0.33.0";
  };
  IF_BLOCKED_PR_READ_WRITE_STEP = {
    issue = 6901;
    removedIn = "0.33.0";
  };
  IF_BLOCKED_PR_READ_WRITE_FORGEJO_STEP = {
    issue = 6901;
    removedIn = "0.33.0";
  };
  COMMIT_PUSH_LOCAL_STEP = {
    issue = 5647;
    severity = "deprecated";
    deprecatedIn = "0.29.0";
    replacement = "COMMIT_PUSH_HOST_MEDIATED_STEP";
  };
  IF_BLOCKED_TRIAGE_LOCAL_STEP = {
    issue = 5647;
    severity = "deprecated";
    deprecatedIn = "0.29.0";
    replacement = "IF_BLOCKED_TRIAGE_HOST_MEDIATED_STEP";
  };
  IF_BLOCKED_PUSH_LOCAL_STEP = {
    issue = 5647;
    severity = "deprecated";
    deprecatedIn = "0.29.0";
    replacement = "IF_BLOCKED_PUSH_HOST_MEDIATED_STEP";
  };
  PR_BODY_LOCAL_REF_STEP = {
    issue = 5647;
    severity = "deprecated";
    deprecatedIn = "0.29.0";
    replacement = "PR_BODY_ISSUE_REF_STEP";
  };
  PR_BODY_LOCAL_NOREF_STEP = {
    issue = 5647;
    severity = "deprecated";
    deprecatedIn = "0.29.0";
    replacement = "PR_BODY_NO_ISSUE_REF_STEP";
  };
  COMMIT_PUSH_READ_WRITE_STEP = {
    issue = 6901;
    removedIn = "0.33.0";
  };
  LAND_GIT_PUSH_READ_WRITE_STEP = {
    issue = 6901;
    removedIn = "0.33.0";
  };
  LAND_GIT_STOP_READ_WRITE_STEP = {
    issue = 6901;
    removedIn = "0.33.0";
  };
  OPEN_PR_PUSH_READ_WRITE_STEP = {
    issue = 6901;
    removedIn = "0.33.0";
  };
  OPEN_PR_CREATE_DIRECT_STEP = {
    issue = 6901;
    removedIn = "0.33.0";
  };
  OUTCOME_LANDING_READ_WRITE_STEP = {
    issue = 6901;
    removedIn = "0.33.0";
  };
  OUTCOME_READY_MEANS_READ_WRITE_STEP = {
    issue = 6901;
    removedIn = "0.33.0";
  };
  IF_BLOCKED_TRIAGE_READ_WRITE_STEP = {
    issue = 6901;
    removedIn = "0.33.0";
  };
  IF_BLOCKED_PUSH_READ_WRITE_STEP = {
    issue = 6901;
    removedIn = "0.33.0";
  };
  IF_BLOCKED_PR_DIRECT_STEP = {
    issue = 6901;
    removedIn = "0.33.0";
  };
  IF_BLOCKED_OUTCOME_LANDING_READ_WRITE_STEP = {
    issue = 6901;
    removedIn = "0.33.0";
  };
  RESEARCH_VERDICT_STEP = {
    issue = 6901;
    removedIn = "0.33.0";
  };
  RESEARCH_OUTCOME_LANDING_STEP = {
    issue = 6901;
    removedIn = "0.33.0";
  };
  ISSUE_BLOCKED_COMMENT_STEP = {
    issue = 6901;
    removedIn = "0.33.0";
  };
  ISSUE_BLOCKED_COMMENT_UNWRITABLE_STEP = {
    issue = 6901;
    removedIn = "0.33.0";
  };
  FILE_ISSUES_DIRECT_STEP = {
    issue = 6901;
    removedIn = "0.33.0";
  };
  FILER_DIRECT_FILE_STEP = {
    issue = 6901;
    removedIn = "0.33.0";
  };
  FILER_DIRECT_LABEL_STEP = {
    issue = 6901;
    removedIn = "0.33.0";
  };
}
