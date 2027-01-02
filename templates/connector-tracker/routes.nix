# Route paths are subtree roots (ADR 0047). `{base}` is the tracker's base URL
# and `{repo}` its project. List every request the Connector makes and no more:
# this table is the whole of its network authority.
[
  {
    method = "GET";
    host = "{base}";
    path = "/api/v1/repos/{repo}";
  }
]
