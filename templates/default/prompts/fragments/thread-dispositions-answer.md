For each open Review thread and each fresh review summary in `# PR REVIEW`,
either change the code or decline with a reason, and record one Thread
disposition: `addressed`, `declined`, or `no-response-needed`. `declined`
needs a reason, which goes in the reply body; a reply body is optional for
the other two. Signal target kind `thread` for a thread (its Thread id),
`summary` for a review summary (its Review id). Signalling the same target
again replaces the earlier disposition (the latest wins), so a later review
round can revise one. A thread that `# PR REVIEW` labels as awaiting the
reviewer needs no disposition.
