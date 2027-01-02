# Derive a flakeOption knob's path under `perSystem.spindrift.*` (ADR 0037 Pass
# 2): its `group`, then its schema key unless `nixSubPath` overrides it for a
# nested or renamed leaf, such as `label` becoming `issues.labels.dispatch`.
name: entry: "${entry.group}.${entry.nixSubPath or name}"
