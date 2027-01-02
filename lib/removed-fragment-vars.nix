# Fragment variables the prompt assembler has stopped substituting (severity
# "removed", the default) or is retiring ("deprecated", which only warns). An
# unknown ${...} token passes through verbatim, so a stale override would ship
# the literal token to the model. A targeted list on purpose: legitimate
# pass-through text must keep rendering.
{
  ISSUE_READ_GITHUB_STEP = {
    issue = 5646;
    removedIn = "0.36.2";
  };
  ISSUE_READ_LOCAL_STEP = {
    issue = 5646;
    removedIn = "0.36.2";
  };
  ISSUE_READ_FORGEJO_STEP = {
    issue = 5646;
    removedIn = "0.36.2";
  };
  RESEARCH_ISSUE_READ_GITHUB_STEP = {
    issue = 5647;
    removedIn = "0.36.2";
  };
  RESEARCH_ISSUE_READ_LOCAL_STEP = {
    issue = 5647;
    removedIn = "0.36.2";
  };
  RESEARCH_ISSUE_READ_FORGEJO_STEP = {
    issue = 5647;
    removedIn = "0.36.2";
  };
  SCOUT_ISSUE_READ_GITHUB_STEP = {
    issue = 5647;
    removedIn = "0.36.2";
  };
  SCOUT_ISSUE_READ_FORGEJO_STEP = {
    issue = 5647;
    removedIn = "0.36.2";
  };
  FILER_DEDUP_SEARCH_STEP = {
    issue = 5647;
    removedIn = "0.36.2";
  };
  FILER_DEDUP_SEARCH_FORGEJO_STEP = {
    issue = 5647;
    removedIn = "0.36.2";
  };
  FILER_DEDUP_SEARCH_LOCAL_STEP = {
    issue = 5647;
    removedIn = "0.36.2";
  };
  RESEARCH_VERDICT_GITHUB_STEP = {
    issue = 6901;
    removedIn = "0.33.0";
  };
  RESEARCH_VERDICT_GITHUB_READONLY_STEP = {
    issue = 5647;
    removedIn = "0.36.2";
  };
  RESEARCH_VERDICT_GITHUB_READONLY_SOCKET_STEP = {
    issue = 5647;
    removedIn = "0.36.2";
  };
  RESEARCH_VERDICT_LOCAL_STEP = {
    issue = 5647;
    removedIn = "0.36.2";
  };
  RESEARCH_VERDICT_LOCAL_SOCKET_STEP = {
    issue = 5647;
    removedIn = "0.36.2";
  };
  RESEARCH_VERDICT_FORGEJO_STEP = {
    issue = 6901;
    removedIn = "0.33.0";
  };
  RESEARCH_VERDICT_FORGEJO_READONLY_STEP = {
    issue = 5647;
    removedIn = "0.36.2";
  };
  RESEARCH_VERDICT_FORGEJO_READONLY_SOCKET_STEP = {
    issue = 5647;
    removedIn = "0.36.2";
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
    removedIn = "0.36.2";
  };
  ISSUE_BLOCKED_COMMENT_LOCAL_STEP = {
    issue = 5647;
    removedIn = "0.36.2";
  };
  ISSUE_BLOCKED_COMMENT_FORGEJO_STEP = {
    issue = 6901;
    removedIn = "0.33.0";
  };
  ISSUE_BLOCKED_COMMENT_FORGEJO_READONLY_STEP = {
    issue = 5647;
    removedIn = "0.36.2";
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
    removedIn = "0.36.2";
  };
  FIX_CI_READ_FORGEJO_STEP = {
    issue = 5647;
    removedIn = "0.36.2";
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
    removedIn = "0.36.2";
  };
  IF_BLOCKED_TRIAGE_LOCAL_STEP = {
    issue = 5647;
    removedIn = "0.36.2";
  };
  IF_BLOCKED_PUSH_LOCAL_STEP = {
    issue = 5647;
    removedIn = "0.36.2";
  };
  PR_BODY_LOCAL_REF_STEP = {
    issue = 5647;
    removedIn = "0.36.2";
  };
  PR_BODY_LOCAL_NOREF_STEP = {
    issue = 5647;
    removedIn = "0.36.2";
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
