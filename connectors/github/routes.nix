# `GET /search/issues` and `POST /graphql` cannot be pinned to `{repo}`; graphql
# admits only a body whose `query` is byte-identical to a declared document
# (routes_test.go pins them to the Go `documents` map). `DELETE /git/refs/heads`
# stays a subtree root because a branch name spans segments.
# Per-Route rationale: docs/reference.md, "The github Connector".
let
  apiVersion = [ "X-GitHub-Api-Version" ];
  rateLimit = [ "X-RateLimit-Remaining" ];
in
[
  {
    method = "GET";
    host = "api.github.com";
    path = "/repos/{repo}/issues";
    requestHeaders = apiVersion;
    responseHeaders = rateLimit;
  }
  {
    method = "GET";
    host = "api.github.com";
    path = "/repos/{repo}/pulls";
    requestHeaders = apiVersion;
    responseHeaders = rateLimit;
  }
  {
    method = "POST";
    host = "api.github.com";
    path = "/graphql";
    requestHeaders = apiVersion;
    responseHeaders = [ "X-OAuth-Scopes" ] ++ rateLimit;
    documents = {
      rollup = "query($owner:String!,$repo:String!,$number:Int!){repository(owner:$owner,name:$repo){pullRequest(number:$number){url commits(last:1){nodes{commit{statusCheckRollup{state contexts(first:50){nodes{__typename ... on CheckRun{name conclusion status summary detailsUrl steps(first:1){totalCount}} ... on StatusContext{context state description}}}}}}}}}}";
      comments = "query($owner:String!,$repo:String!,$number:Int!,$after:String){repository(owner:$owner,name:$repo){issue(number:$number){comments(first:100,after:$after){pageInfo{hasNextPage endCursor} nodes{author{login} createdAt body isMinimized minimizedReason authorAssociation}}}}}";
      repository = "query($owner:String!,$repo:String!){repository(owner:$owner,name:$repo){nameWithOwner autoMergeAllowed}}";
      viewer = "{viewer{login}}";
      markReadyForReview = "mutation($id:ID!){markPullRequestReadyForReview(input:{pullRequestId:$id}){clientMutationId}}";
      convertToDraft = "mutation($id:ID!){convertPullRequestToDraft(input:{pullRequestId:$id}){clientMutationId}}";
      enableAutoMerge = "mutation($id:ID!){enablePullRequestAutoMerge(input:{pullRequestId:$id,mergeMethod:REBASE}){clientMutationId}}";
      issueID = "query($owner:String!,$repo:String!,$number:Int!){repository(owner:$owner,name:$repo){issue(number:$number){id}}}";
      labelID = "query($owner:String!,$repo:String!,$number:Int!,$name:String!){repository(owner:$owner,name:$repo){issue(number:$number){id} label(name:$name){id}}}";
      removeLabels = "mutation($id:ID!,$ids:[ID!]!){removeLabelsFromLabelable(input:{labelableId:$id,labelIds:$ids}){clientMutationId}}";
      closeIssue = "mutation($id:ID!){closeIssue(input:{issueId:$id,stateReason:COMPLETED}){clientMutationId}}";
      reviewThreads = "query($owner:String!,$repo:String!,$number:Int!,$after:String){repository(owner:$owner,name:$repo){pullRequest(number:$number){reviewThreads(first:100,after:$after){pageInfo{hasNextPage endCursor} nodes{id path line originalLine isResolved isOutdated comments(first:100){pageInfo{hasNextPage endCursor} nodes{author{__typename login} createdAt body isMinimized minimizedReason authorAssociation diffHunk}}}}}}}";
      reviewThreadComments = "query($id:ID!,$after:String){node(id:$id){... on PullRequestReviewThread{comments(first:100,after:$after){pageInfo{hasNextPage endCursor} nodes{author{__typename login} createdAt body isMinimized minimizedReason authorAssociation diffHunk}}}}}";
      reviews = "query($owner:String!,$repo:String!,$number:Int!,$after:String){repository(owner:$owner,name:$repo){pullRequest(number:$number){reviews(first:100,after:$after){pageInfo{hasNextPage endCursor} nodes{id author{__typename login} state body isMinimized minimizedReason submittedAt commit{oid}}}}}}";
      threadReply = "mutation($thread:ID!,$body:String!){addPullRequestReviewThreadReply(input:{pullRequestReviewThreadId:$thread,body:$body}){comment{id}}}";
    };
  }
  {
    method = "GET";
    host = "api.github.com";
    path = "/repos/{repo}/actions/jobs/*/logs";
    followRedirect = true;
    requestHeaders = apiVersion;
    responseHeaders = rateLimit;
  }
  {
    method = "POST";
    host = "api.github.com";
    path = "/repos/{repo}/actions/runs/*/rerun-failed-jobs";
    exact = true;
    requestHeaders = apiVersion;
    responseHeaders = rateLimit;
  }
  {
    method = "POST";
    host = "api.github.com";
    path = "/repos/{repo}/pulls";
    exact = true;
    requestHeaders = apiVersion;
    responseHeaders = rateLimit;
  }
  {
    method = "PUT";
    host = "api.github.com";
    path = "/repos/{repo}/pulls/*/merge";
    exact = true;
    requestHeaders = apiVersion;
    responseHeaders = rateLimit;
  }
  {
    method = "POST";
    host = "api.github.com";
    path = "/repos/{repo}/issues";
    exact = true;
    requestHeaders = apiVersion;
    responseHeaders = rateLimit;
  }
  {
    method = "POST";
    host = "api.github.com";
    path = "/repos/{repo}/issues/*/comments";
    exact = true;
    requestHeaders = apiVersion;
    responseHeaders = rateLimit;
  }
  {
    method = "POST";
    host = "api.github.com";
    path = "/repos/{repo}/issues/*/labels";
    exact = true;
    requestHeaders = apiVersion;
    responseHeaders = rateLimit;
  }
  {
    method = "GET";
    host = "api.github.com";
    path = "/repos/{repo}/compare";
    requestHeaders = apiVersion;
    responseHeaders = rateLimit;
  }
  {
    method = "GET";
    host = "api.github.com";
    path = "/repos/{repo}/git/matching-refs/heads";
    requestHeaders = apiVersion;
    responseHeaders = rateLimit;
  }
  {
    method = "DELETE";
    host = "api.github.com";
    path = "/repos/{repo}/git/refs/heads";
    requestHeaders = apiVersion;
    responseHeaders = rateLimit;
  }
  {
    method = "GET";
    host = "api.github.com";
    path = "/repos/{repo}/branches";
    requestHeaders = apiVersion;
    responseHeaders = rateLimit;
  }
  {
    method = "GET";
    host = "api.github.com";
    path = "/repos/{repo}/rules/branches";
    requestHeaders = apiVersion;
    responseHeaders = rateLimit;
  }
  {
    method = "GET";
    host = "api.github.com";
    path = "/repos/{repo}/labels";
    requestHeaders = apiVersion;
    responseHeaders = rateLimit;
  }
  {
    method = "POST";
    host = "api.github.com";
    path = "/repos/{repo}/labels";
    exact = true;
    requestHeaders = apiVersion;
    responseHeaders = rateLimit;
  }
  {
    method = "GET";
    host = "api.github.com";
    path = "/search/issues";
    requestHeaders = apiVersion;
    responseHeaders = rateLimit;
  }
  {
    method = "GET";
    host = "api.github.com";
    path = "/repos/{repo}/dependabot/alerts";
    exact = true;
    requestHeaders = apiVersion;
    responseHeaders = rateLimit;
  }
  {
    method = "GET";
    host = "api.github.com";
    path = "/repos/{repo}/code-scanning/alerts";
    exact = true;
    requestHeaders = apiVersion;
    responseHeaders = rateLimit;
  }
]
