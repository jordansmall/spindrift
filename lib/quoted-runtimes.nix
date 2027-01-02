# The runner rows' runtimes as backtick-quoted cells for docs/flake-options.md.
# A standalone file because lib/structural-options-doc.nix is iterated as a set
# of knobs, so it cannot export a non-knob attr.
map (r: "`\"${r}\"`") (import ./runners/index.nix { }).runtimes
