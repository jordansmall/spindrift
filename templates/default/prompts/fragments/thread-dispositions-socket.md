# ANSWER THE PR REVIEW

${THREAD_DISPOSITIONS_ANSWER_STEP}Send each disposition in one call, the body on stdin through a quoted
`SPINDRIFT_SIGNAL_EOF` heredoc (empty when there is no reply body):

```sh
driver-exec signal thread-reply -target '<id>' -kind thread -disposition declined <<'SPINDRIFT_SIGNAL_EOF'
<reason or reply>
SPINDRIFT_SIGNAL_EOF
```

The closing `SPINDRIFT_SIGNAL_EOF` must sit alone at column one — an indented
copy never ends the heredoc. The flags are exactly `driver-exec signal
thread-reply -target <id> -kind thread|summary -disposition
addressed|declined|no-response-needed`, plus `-body-file` (optional fallback
for a body already in a file). Run it bare — never through `tail`, `head`, or
`2>&1 |` — because the exit code is the acceptance: a non-zero exit means the
disposition was NOT taken, so read the reason, fix it, and send it again.
Append the record line below only after the call exits zero, so the record
never claims a disposition the host did not take.

${THREAD_DISPOSITIONS_RECORD_STEP}
