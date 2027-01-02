# The log Route comes first because the first match wins, and `followRedirect`
# selects tail mode for it. The repository root admits every other GET and
# declares `X-Total-Count`. `GET /orgs` cannot be pinned to the owner, since
# core substitutes only `{base}` and `{repo}` (lib/connector-routes.nix).
# Per-Route rationale: docs/reference.md, "The forgejo Connector".
[
  {
    method = "GET";
    host = "{base}";
    path = "/api/v1/version";
    exact = true;
  }
  {
    method = "GET";
    host = "{base}";
    path = "/api/v1/repos/{repo}/actions/jobs/*/logs";
    followRedirect = true;
  }
  {
    method = "GET";
    host = "{base}";
    path = "/api/v1/repos/{repo}";
    responseHeaders = [ "X-Total-Count" ];
  }
  {
    method = "POST";
    host = "{base}";
    path = "/api/v1/repos/{repo}/pulls";
    exact = true;
  }
  {
    method = "PATCH";
    host = "{base}";
    path = "/api/v1/repos/{repo}/pulls/*";
    exact = true;
  }
  {
    method = "POST";
    host = "{base}";
    path = "/api/v1/repos/{repo}/pulls/*/merge";
    exact = true;
  }
  {
    method = "POST";
    host = "{base}";
    path = "/api/v1/repos/{repo}/pulls/*/comments/*/replies";
    exact = true;
  }
  {
    method = "POST";
    host = "{base}";
    path = "/api/v1/repos/{repo}/pulls/*/reviews/*/comments";
    exact = true;
  }
  {
    method = "POST";
    host = "{base}";
    path = "/api/v1/repos/{repo}/issues";
    exact = true;
  }
  {
    method = "POST";
    host = "{base}";
    path = "/api/v1/repos/{repo}/issues/*/comments";
    exact = true;
  }
  {
    method = "PATCH";
    host = "{base}";
    path = "/api/v1/repos/{repo}/issues/*";
    exact = true;
  }
  {
    method = "PUT";
    host = "{base}";
    path = "/api/v1/repos/{repo}/issues/*/labels";
    exact = true;
  }
  {
    method = "DELETE";
    host = "{base}";
    path = "/api/v1/repos/{repo}/branches";
  }
  {
    method = "POST";
    host = "{base}";
    path = "/api/v1/repos/{repo}/labels";
  }
  {
    method = "GET";
    host = "{base}";
    path = "/api/v1/orgs";
  }
]
