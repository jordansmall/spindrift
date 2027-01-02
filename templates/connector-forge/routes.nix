# Route paths are subtree roots (ADR 0047): `POST /pulls` also admits reviews.
# `{base}` is the forge's base URL and `{repo}` the repository's owner/name
# slug. List every request the Connector makes and no more.
[
  {
    method = "GET";
    host = "{base}";
    path = "/api/v1/repos/{repo}";
  }
  {
    method = "POST";
    host = "{base}";
    path = "/api/v1/repos/{repo}/pulls";
  }
  {
    method = "POST";
    host = "{base}";
    path = "/api/v1/repos/{repo}/issues";
  }
  {
    method = "PATCH";
    host = "{base}";
    path = "/api/v1/repos/{repo}/pulls";
  }
  {
    method = "DELETE";
    host = "{base}";
    path = "/api/v1/repos/{repo}/branches";
  }
]
