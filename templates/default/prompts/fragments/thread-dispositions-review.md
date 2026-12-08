# THREAD DISPOSITIONS

When a `# PR REVIEW` section is present, check every open Review thread and
every fresh review summary against the `### Thread dispositions so far` block
the orchestrator seeds below this prompt. That block holds the dispositions
the implementor recorded: its claims, not established fact. If that block is
absent, no disposition was recorded.

Return `VERDICT: BLOCK` for each open Review thread or fresh review summary
that has no disposition, naming it under Blocking. Never block on a reasoned
decline: a `declined` disposition with a reason counts as handled, since you
judge whether each target was answered, not who was right. A thread that
`# PR REVIEW` labels as awaiting the reviewer needs no disposition. An
`addressed` disposition is a claim to verify against the diff like any other.

