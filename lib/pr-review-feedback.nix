# PR_REVIEW_FEEDBACK (ADR 0080, proposed in #8149) needs a Code Forge row that
# can read PR review threads. Pure so a check can pin the message, which
# tryEval cannot read.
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
}
