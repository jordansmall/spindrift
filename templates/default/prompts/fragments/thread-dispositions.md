# ANSWER THE PR REVIEW

For each open Review thread and each fresh review summary in `# PR REVIEW`,
either change the code or decline with a reason, and record one Thread
disposition: `addressed`, `declined`, or `no-response-needed`. `declined`
needs a reason, which goes in the reply body; a reply body is optional for
the other two. Signal target kind `thread` for a thread (its Thread id),
`summary` for a review summary. A thread that `# PR REVIEW` labels as awaiting
the reviewer needs no disposition.

Print one `SPINDRIFT_THREAD_REPLY ${RUN_NONCE} <base64-payload>` line per
disposition, on its own line, starting in column one — the launcher finds
each line by this run's nonce, decodes it, and relays it host-side once you
exit. Build each payload by JSON-encoding `{"target_id": <id>,
"target_kind": "thread" or "summary", "disposition": <disposition>, "body":
<reply body, "" for none>}` and base64-encoding the result into one unbroken
token with no embedded newlines or spaces (e.g. `printf '%s'
'{"target_id":"...","target_kind":"thread","disposition":"addressed","body":""}'
| base64 -w0`). Signalling the same target again replaces the earlier
disposition (the latest wins), so a later review round can revise one.

Also append one line per disposition to `/tmp/thread-dispositions.md`, outside
the repo — never commit it:
`<target id> (<kind>) -> <disposition>: <reason or reply summary>`. The review
pass reads that file to check each answer.

Add nothing about dispositions to `SPINDRIFT_OUTCOME`.

