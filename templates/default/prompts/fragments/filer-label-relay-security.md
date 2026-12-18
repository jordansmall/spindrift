1. Your token is read-only — you cannot create labels yourself. The launcher
   applies the `agent-security-finding` label itself when it files each issue
   host-side; skip this step.

   Carry the finding's class verbatim into the filing call — never invent
   one. On the log carrier, add a `"class"` key to the
   `SPINDRIFT_ISSUE_INTENT` JSON payload; on the socket carrier, add
   `-class '<class>'` to the `driver-exec signal issue-intent` call. On the
   socket carrier, if `driver-exec signal issue-intent` rejects the class as
   off the class list, do not pick a class yourself — this overrides the
   base step's "fix it and send again": report the rejection, with the valid
   classes it names, back as your result.

