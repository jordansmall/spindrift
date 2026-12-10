# AUTOMATED REVIEWER THREADS

For a thread `# PR REVIEW` labels `bot-only` that carries an `addressed`
disposition, judge whether the change was warranted: does the automated
reviewer's claim hold against the code, the issue and the project's recorded
decisions, and is the change within this issue's scope? Return `VERDICT: BLOCK`
naming the thread under Blocking when either answer is no.

Never block on a reasoned decline, whether the reviewer was a bot or a human.
A `bot-only` thread with no disposition still blocks, as any thread does,
unless `# PR REVIEW` also labels it as awaiting the reviewer.
