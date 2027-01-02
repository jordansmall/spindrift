# Claude Code's BASH_MAX_OUTPUT_LENGTH, baked into the image's config.Env by
# lib/image.nix. Here so the research-verdict prompt budget and the docs prose
# derive the payload size from the value the image bakes.
{
  bashMaxOutputLength = 8192;
}
