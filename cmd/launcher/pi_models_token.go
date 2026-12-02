package main

import (
	"fmt"
	"os"
	"time"

	"spindrift.dev/launcher/internal/hostpaths"
	"spindrift.dev/launcher/internal/tokenfile"
)

// piModelsTokenRefresh is how often a `_CMD`-sourced PI_MODELS_TOKEN is
// re-resolved: the token lives 60 minutes, same reasoning as
// connectorCredentialRefresh.
const piModelsTokenRefresh = 30 * time.Minute

// startPiModelsToken keeps PI_MODELS_TOKEN current in a per-process dir under
// pwd's .spindrift/credentials, which every Box mounts at /credentials. With
// no token set it does nothing and returns an empty dir. The returned release
// stops the refresher and removes the dir; it is always safe to call.
//
// The dir is per process so concurrent daemon children in one pwd do not
// collide. It is 0755 inside a 0700 root: rootless podman remaps the Box uid
// and needs o+rx, while the root keeps other host users out.
func startPiModelsToken(pwd string, every time.Duration, logf func(string, ...any)) (dir string, release func(), err error) {
	const env = "PI_MODELS_TOKEN"
	value := os.Getenv(env)
	if value == "" {
		return "", func() {}, nil
	}
	root := hostpaths.CredentialRoot(pwd)
	if err := os.MkdirAll(root, 0o700); err != nil {
		return "", nil, err
	}
	if err := os.Chmod(root, 0o700); err != nil {
		return "", nil, err
	}
	dir, err = os.MkdirTemp(root, "run-*")
	if err != nil {
		return "", nil, err
	}
	if err := os.Chmod(dir, 0o755); err != nil {
		_ = os.RemoveAll(dir)
		return "", nil, err
	}
	stop, err := tokenfile.Start(dir, "pi-models-token", value, env, secretKnobCmds[env], secretCmdRunner, every, logf)
	if err != nil {
		_ = os.RemoveAll(dir)
		return "", nil, err
	}
	return dir, func() {
		stop()
		_ = os.RemoveAll(dir)
	}, nil
}

func warnToStderr(format string, args ...any) {
	fmt.Fprintf(os.Stderr, "warning: "+format+"\n", args...)
}
