${CAVEMAN_DIRECTIVE}
${CAVEMAN_COMMIT_EXEMPTION}

${CAVEMAN_MARKER_GRAMMAR_INTRO}. Never route these through
`/caveman`. Specifically, the `note=` field of the SPINDRIFT_OUTCOME line
is exempt and stays human-quality prose, same tier as a commit message —
on a blocked or ambiguous stop it is posted verbatim as a comment on the
tracker issue, so caveman-compressing it ships caveman prose straight to
a human reader.

${CAVEMAN_MARKER_SHAPE}

One more exemption, same tier: every finding written under `## Blocking`
or `## Non-blocking`. A Non-blocking finding is not throwaway narration —
the orchestrator hands it to a Filer subagent that turns it into a GitHub
issue body verbatim, so it reaches a human cold, the same reason a commit
message and the SPINDRIFT_OUTCOME note= field stay exempt. Write every
finding line, Blocking or Non-blocking, in full human-quality prose; never
route it through `/caveman` or otherwise compress it.

The `## Probed (APPROVE only)` lines are exempt on the same tier, for the
adjacent reason. No Filer relays them, so the tier is not "text the Filer
forwards" but text a human reads cold. A reader weighing an APPROVE needs
each hunt dimension and trace obligation named exactly as it ran;
compressed, the Probed section stops being evidence. Write those lines in
full human-quality prose too.
