# The jira Connector as data: core turns it into the `spindrift.connectors.jira`
# row, confined to ./routes.nix. Auth is Basic from JIRA_EMAIL and JIRA_TOKEN; a
# Server/Data Center PAT is Bearer, which the row cannot express.
{ core }:
{
  name = "jira";
  module = pkgs: "${import ./package.nix { inherit pkgs core; }}/jira.wasm";
  routes = import ./routes.nix;
  # Core's JIRA_TOKEN: the host attaches it, so the untrusted wasm never holds
  # it.
  credential = "jiraToken";
  scheme = "basic";
  identity = "jiraEmail";
  # The site URL is core's JIRA_BASE_URL; the base is not a secret, so a core
  # knob may carry it.
  base = "jiraBaseURL";
  # The tracker-axis prompt fragments.
  fragments = import ./fragments.nix;
}
