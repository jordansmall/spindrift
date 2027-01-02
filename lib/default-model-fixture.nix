# The one hand-typed source of expected default models. Not derived from
# lib/env-schema.nix, so a schema-default bump fails the checks that import it
# instead of validating against itself; nix/checks/schema-drift.nix guards
# drift.
{
  # Keys match lib/env-schema.nix's attrset keys 1:1, so a check can zip the
  # two key-for-key.
  schemaDefaults = {
    model = "claude-sonnet-5-5";
    scoutModel = "claude-haiku-5-5";
    reviewModel = "claude-opus-5-5";
    filerModel = "";
    workerModel = "claude-sonnet-5-5";
  };
  # Not merged into schemaDefaults: nix/dogfood-defaults.nix pins these and
  # leaves scout on the schema default, so a consumer can tell per key whether a
  # value is a local pin. `model` is the coordinator; the rest are roster names.
  dogfoodPins = {
    model = "claude-opus-5-5";
    filer = "claude-haiku-5-5";
    reviewer = "claude-opus-5-5";
    worker = "claude-sonnet-5-5";
  };
}
