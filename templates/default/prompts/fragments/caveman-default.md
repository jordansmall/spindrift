${CAVEMAN_DIRECTIVE}
${CAVEMAN_COMMIT_EXEMPTION}

${CAVEMAN_MARKER_GRAMMAR_INTRO}, `SPINDRIFT_ISSUE_INTENT`, or `SPINDRIFT_THREAD_REPLY`.
Never route these through `/caveman`. Specifically, the `note=` field of
the SPINDRIFT_OUTCOME line is exempt and stays human-quality prose, same
tier as a commit message — on a blocked or ambiguous stop it is posted
verbatim as a comment on the tracker issue, so caveman-compressing it
ships caveman prose straight to a human reader.

The payload those signals carry is exempt on that same tier, whichever
carrier takes it: the draft PR's title and body, and a filed issue's title
and body, stay full human-quality prose — as the base64 payload of a
marker line under the `log` carrier, and as the text you hand
`driver-exec signal pr-intent` or `driver-exec signal issue-intent` under
the `socket` carrier, where no marker line renders at all. A human reads
the PR and the filed issue cold, the same reason the `note=` field above
is exempt. A Thread disposition's reply body is exempt the same way: the
reviewer reads it cold.

${CAVEMAN_MARKER_SHAPE}
