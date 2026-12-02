# Knobs deleted from lib/env-schema.nix whose old setting must fail loudly
# instead of vanishing into "option does not exist" or an ignored key. Keyed by
# the schema key mkHarness's `defaults` used. lib/flakeModule.nix declares each
# flakePath and legacySection option as a never-set null and throws if a
# Consumer sets it; lib/mkHarness.nix throws on the key in `defaults`. A row for
# an env-only knob (a Connector module declared it, with no flake option) omits
# flakePath and legacySection: the launcher's env/input-document check and the
# `defaults` key catch it, and `defaults` was the only Nix-side setting path
# such a knob had. The launcher's own env/settings-document check is the
# table `nix run .#regen` renders from these rows into
# cmd/launcher/removedknobs_gen.go, so `env` and `message` are the one source.
# `removedIn` is the release the removal shipped in; lib/removed-surfaces.nix
# holds the expiry rule.
{
  orchestratorEnabled = {
    env = "ORCHESTRATOR_ENABLED";
    removedIn = "0.22.0";
    # The flake-module option path under perSystem.spindrift, and the legacy
    # settings.<legacySection>.<key> alias the knob had. A knob that never had a
    # legacy alias omits legacySection.
    flakePath = [
      "dispatch"
      "orchestrator"
      "enable"
    ];
    legacySection = "promptSkillIteration";
    message = "ORCHESTRATOR_ENABLED was removed: the orchestrator is now the only Box path (issue #4291), so there is nothing to switch; delete the setting";
  };
  boxGhToken = {
    env = "BOX_GH_TOKEN";
    removedIn = "0.33.0";
    flakePath = [
      "forge"
      "boxGhToken"
    ];
    legacySection = "repository";
    message = "BOX_GH_TOKEN was removed: no Box holds a forge credential (issues #6900 and #6901), so nothing reads it; see MIGRATING.md; delete the setting";
  };
  boxForgejoToken = {
    env = "BOX_FORGEJO_TOKEN";
    removedIn = "0.33.0";
    flakePath = [
      "forge"
      "boxForgejoToken"
    ];
    legacySection = "repository";
    message = "BOX_FORGEJO_TOKEN was removed: no Box holds a forge credential (issues #6900 and #6901), so nothing reads it; see MIGRATING.md; delete the setting";
  };
  boxForgeCredential = {
    env = "BOX_FORGE_CREDENTIAL";
    removedIn = "0.33.0";
    flakePath = [
      "forge"
      "boxForgeCredential"
    ];
    legacySection = "repository";
    message = "BOX_FORGE_CREDENTIAL was removed: every Box already holds no forge credential (issue #6900), so there is nothing to opt in or out of; see MIGRATING.md; delete the setting";
  };
  connectorSandbox = {
    env = "CONNECTOR_SANDBOX";
    removedIn = "0.33.0";
    flakePath = [
      "infra"
      "connector"
      "sandbox"
    ];
    message = "CONNECTOR_SANDBOX was removed: the Connector sandbox is always on (issue #7022), so there is nothing to switch; delete the setting";
  };
  githubConnectorToken = {
    env = "SPINDRIFT_GITHUB_CONNECTOR_TOKEN";
    removedIn = "0.36.0";
    message = "SPINDRIFT_GITHUB_CONNECTOR_TOKEN was removed: the github Connector takes GH_TOKEN as its credential instead (issue #7499; see MIGRATING.md); delete the setting";
  };
  jiraConnectorToken = {
    env = "SPINDRIFT_JIRA_CONNECTOR_TOKEN";
    removedIn = "0.36.0";
    message = "SPINDRIFT_JIRA_CONNECTOR_TOKEN was removed: the jira Connector authorizes with JIRA_TOKEN instead (issue #7501); see MIGRATING.md; delete the setting";
  };
  jiraConnectorTokenCmd = {
    env = "SPINDRIFT_JIRA_CONNECTOR_TOKEN_CMD";
    removedIn = "0.36.0";
    message = "SPINDRIFT_JIRA_CONNECTOR_TOKEN_CMD was removed: the jira Connector authorizes with JIRA_TOKEN_CMD instead (issue #7501); see MIGRATING.md; delete the setting";
  };
  jiraConnectorEmail = {
    env = "SPINDRIFT_JIRA_CONNECTOR_EMAIL";
    removedIn = "0.36.0";
    message = "SPINDRIFT_JIRA_CONNECTOR_EMAIL was removed: the jira Connector takes its Basic identity from JIRA_EMAIL instead (issue #7501); see MIGRATING.md; delete the setting";
  };
  forgejoConnectorToken = {
    env = "SPINDRIFT_FORGEJO_CONNECTOR_TOKEN";
    removedIn = "0.36.0";
    message = "SPINDRIFT_FORGEJO_CONNECTOR_TOKEN was removed: FORGEJO_TOKEN now authorizes forgejo Connector requests and git alike (issue #7500); set FORGEJO_TOKEN instead; see MIGRATING.md; delete the setting";
  };
  forgejoConnectorTokenCmd = {
    env = "SPINDRIFT_FORGEJO_CONNECTOR_TOKEN_CMD";
    removedIn = "0.36.0";
    message = "SPINDRIFT_FORGEJO_CONNECTOR_TOKEN_CMD was removed: FORGEJO_TOKEN_CMD now supplies forgejo's one credential (issue #7500); set FORGEJO_TOKEN_CMD instead; see MIGRATING.md; delete the setting";
  };
}
