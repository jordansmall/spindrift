Print exactly one line as your final output — raw plain text, not wrapped in
backticks, a code fence, or any other markdown formatting:

SPINDRIFT_OUTCOME issue=${ISSUE_NUMBER} landing=${BRANCH} status=ready note=<short reason>

landing is your branch name here, not a PR URL — this Box holds no forge
credential, so you never open the PR and never learn its URL. The launcher
opens the draft PR host-side from the intent your `driver-exec signal pr-intent`
call queued and records the real PR URL as this seam's landing itself.
