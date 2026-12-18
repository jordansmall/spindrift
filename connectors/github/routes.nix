# Read Route paths are subtree roots (ADR 0047), except the two alert
# reads; the REST write Routes are exact (ADR 0073's issue #8180 amendment),
# except `DELETE /git/refs/heads`.
# `{repo}` stands for the repository's owner/name slug, which core's
# `connectortracker.Routes` substitutes before the table reaches
# `connectorhost.LoadNetwork`. Every REST write is pinned to `{repo}`.
#
# `GET /search/issues` is not pinned to the repository: a Route restricts no
# query string, so the path cannot name `{repo}`. It is read-only, and the
# Connector always sends a `repo:` qualifier, quoting the caller's text so it
# cannot add one. The App token-grant read, `GET /installation/repositories`,
# is unpinned too (see tokengrant.go).
# The alert reads, `GET /dependabot/alerts` and `GET /code-scanning/alerts`,
# are exact and pinned to `{repo}`; no secret-scanning Route exists.
#
# An exact write Route admits only the path the Connector sends, so `POST
# /pulls` refuses REST review creation and `PUT /pulls/*/merge` refuses
# update-branch. `DELETE /git/refs/heads` stays a subtree root: a branch such
# as `agent/issue-N` spans two segments and `*` matches one. A read root admits
# more than the Connector reads: `GET /issues` also admits `/issues/comments/*`
# and `/issues/events`.
# `POST /graphql` admits only the `documents` it declares: the host refuses a
# body whose `query` is not byte-identical to one of them. Variables stay free,
# so e.g. the close mutation still reaches any issue the token can, and the
# Route cannot be pinned to the repository. The Connector sends its rollup,
# comment, identity, token-grant, draft-flip, auto-merge, label-removal,
# thread-reply and close documents there (issues #6808, #6881, #6882, #6887,
# #7566, #8155);
# routes_test.go pins the texts to the Go `documents` map. Label removal cannot
# be a REST `DELETE`: the host refuses the escaped `/` in a name such as
# `agent/ready`. The thread reply is the only review-thread write a document
# admits: resolving a thread (`resolveReviewThread`) and submitting a review
# (`addPullRequestReview`, `submitPullRequestReview`) match none.
#
# The job-log Route follows one redirect hop (issue #6893): GitHub answers
# with a 302 to a pre-signed blob URL on a varying host, so no host can be
# pinned. The second request carries no credential and none of the guest's
# headers. A log over the response cap arrives as its tail. The hop must dial a
# public address. The Route is `/actions/jobs/*/logs`, so only a job's log gets
# the hop and tail mode; the job JSON at `/actions/jobs/{id}` is admitted by no
# Route.
#
# Every Route declares `requestHeaders = apiVersion` (`[ "X-GitHub-Api-Version" ]`): the request
# helper pins the API version on each request, and the host refuses a header
# outside its fixed set unless the Route names it. Every Route also declares
# `responseHeaders = rateLimit` (`[ "X-RateLimit-Remaining" ]`), which the
# Connector reads to class a GitHub 403 as rate-limited rather than an auth
# failure; `POST /graphql` adds `X-OAuth-Scopes`, which the token-grant read
# takes from its answer. routes_test.go pins both lists to what the Connector
# sends and reads.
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
    path = "/installation/repositories";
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
