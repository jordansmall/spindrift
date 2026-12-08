# ANSWER THE PR REVIEW

For each open Review thread and each fresh review summary in `# PR REVIEW`,
either change the code or decline with a reason, and record one Thread
disposition: `addressed`, `declined`, or `no-response-needed`. `declined`
needs a reason, which goes in the reply body; a reply body is optional for
the other two. Signal target kind `thread` for a thread (its Thread id),
`summary` for a review summary. A thread that `# PR REVIEW` labels as awaiting
the reviewer needs no disposition.

Send each disposition in one call, the body on stdin through a quoted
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
Signalling the same target again replaces the earlier disposition (the latest
wins), so a later review round can revise one.

Also append one line per disposition to `/tmp/thread-dispositions.md`, outside
the repo — never commit it:
`<target id> (<kind>) -> <disposition>: <reason or reply summary>`. The review
pass reads that file to check each answer.

Add nothing about dispositions to `SPINDRIFT_OUTCOME`.

