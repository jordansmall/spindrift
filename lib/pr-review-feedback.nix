# PR_REVIEW_FEEDBACK (ADR 0080, proposed in #8149) needs a Code Forge row that
# can read PR review threads; PR_REVIEW_BOT_FEEDBACK (ADR 0082) additionally
# needs PR_REVIEW_FEEDBACK and a row that can tell automated reviewers apart.
# Pure so a check can pin the messages, which tryEval cannot read.
{
  # null when the knob is off or the row is prReviewCapable, else the error message.
  capabilityError =
    {
      enabled,
      codeForge,
      row,
    }:
    if !enabled || (row.prReviewCapable or false) then
      null
    else
      "mkHarness: PR_REVIEW_FEEDBACK=true: the selected CODE_FORGE=${codeForge} cannot read PR review threads (prReviewCapable)";

  # null when the knob is off or both requirements hold, else the error message.
  botFeedbackError =
    {
      enabled,
      feedback,
      codeForge,
      row,
    }:
    if !enabled then
      null
    else if !feedback then
      "mkHarness: PR_REVIEW_BOT_FEEDBACK=true requires PR_REVIEW_FEEDBACK=true: bot-only threads are read through PR review feedback"
    else if !(row.prReviewBotCapable or false) then
      "mkHarness: PR_REVIEW_BOT_FEEDBACK=true: the selected CODE_FORGE=${codeForge} cannot tell automated reviewers apart (prReviewBotCapable)"
    else
      null;
}
