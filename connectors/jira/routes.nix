# Every Route is a subtree root (ADR 0047), so `/search` also admits Cloud's
# `/search/jql` and `/issue` any other read under an issue. `{repo}` is the
# project key. The approximate-count POST only counts.
# Route rationale: docs/reference.md, "The jira Connector".
[
  {
    method = "GET";
    host = "{base}";
    path = "/rest/api/2/search";
  }
  {
    method = "GET";
    host = "{base}";
    path = "/rest/api/2/issue";
  }
  {
    method = "PUT";
    host = "{base}";
    path = "/rest/api/2/issue";
  }
  {
    method = "POST";
    host = "{base}";
    path = "/rest/api/2/issue";
  }
  {
    method = "GET";
    host = "{base}";
    path = "/rest/api/2/label";
  }
  {
    method = "GET";
    host = "{base}";
    path = "/rest/api/2/myself";
  }
  {
    method = "GET";
    host = "{base}";
    path = "/rest/api/2/project/{repo}/statuses";
  }
  {
    method = "POST";
    host = "{base}";
    path = "/rest/api/3/search/approximate-count";
  }
]
