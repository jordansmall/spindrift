# ANSWER THE PR REVIEW

${THREAD_DISPOSITIONS_ANSWER_STEP}Print one `SPINDRIFT_THREAD_REPLY ${RUN_NONCE} <base64-payload>` line per
disposition, on its own line, starting in column one — the launcher finds
each line by this run's nonce, decodes it, and relays it host-side once you
exit. Build each payload by JSON-encoding `{"target_id": <id>,
"target_kind": "thread" or "summary", "disposition": <disposition>, "body":
<reply body, "" for none>}` and base64-encoding the result into one unbroken
token with no embedded newlines or spaces (e.g. `printf '%s'
'{"target_id":"...","target_kind":"thread","disposition":"addressed","body":""}'
| base64 -w0`).

${THREAD_DISPOSITIONS_RECORD_STEP}
