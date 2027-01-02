1. This Box holds no tracker credential — you cannot create labels yourself.
   The launcher applies the `agent-security-finding` label itself when it files
   each issue host-side; skip this step.

   Carry the finding's class, and its concurrence when you were handed one,
   verbatim into the filing call — never invent either. On the log carrier,
   add `"class"` and (when present) `"concurrence"` keys to the
   `SPINDRIFT_ISSUE_INTENT` JSON payload; on the socket carrier, add
   `-class '<class>'` and (when present) `-concurrence '<text>'` to the
   `driver-exec signal issue-intent` call. Omit the concurrence entirely
   when you were not handed one. On the socket carrier, if `driver-exec
   signal issue-intent` rejects the class as off the class list, do not
   pick a class yourself — this overrides the base step's "fix it and send
   again": report the rejection, with the valid classes it names, back as
   your result.

