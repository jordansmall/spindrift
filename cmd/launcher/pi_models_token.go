package main

import (
	"fmt"
	"io"
	"os"
	"time"

	"spindrift.dev/launcher/internal/hostpaths"
	"spindrift.dev/launcher/internal/tokenfile"
)

// piModelsTokenRefresh is how often a `_CMD`-sourced PI_MODELS_TOKEN is
// re-resolved: the token lives 60 minutes, same reasoning as
// connectorCredentialRefresh.
const piModelsTokenRefresh = 30 * time.Minute

// piModelsTokenRetry is the wait after a failed refresh and the floor between
// successive failed attempts (fixed, no backoff): a failure at minute 30
// retries at about 35, 40, ... 55 (each wait runs from the end of the previous
// attempt), so the last attempt still lands before a 60-minute token expires.
const piModelsTokenRetry = 5 * time.Minute

// piModelsTokenFile is the file name inside the mounted credentials dir.
const piModelsTokenFile = "pi-models-token"

// startPiModelsToken keeps value (PI_MODELS_TOKEN, refreshed by cmd when set)
// current in a per-process dir under pwd's .spindrift/credentials, which every
// Box mounts at /credentials. With no value it does nothing and returns an
// empty dir. The returned release stops the refresher and removes the dir; it
// is always safe to call.
//
// The dir is per process so concurrent daemon children in one pwd do not
// collide. It is 0755 inside a 0700 root: rootless podman remaps the Box uid
// and needs o+rx, while the root keeps other host users out.
func startPiModelsToken(pwd, value, cmd string, every, retry time.Duration, stderr io.Writer) (dir string, release func(), err error) {
	const env = "PI_MODELS_TOKEN"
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
	stop, err := tokenfile.Start(tokenfile.Options{
		Dir:   dir,
		Name:  piModelsTokenFile,
		Value: value,
		Env:   env,
		Cmd:   cmd,
		Run:   secretCmdRunner,
		Every: every,
		Retry: retry,
		OnRefreshError: func(err error) {
			fmt.Fprintf(stderr, "warning: refreshing %s failed, keeping the last value: %v\n", env, err)
		},
	})
	if err != nil {
		_ = os.RemoveAll(dir)
		return "", nil, err
	}
	return dir, func() {
		stop()
		_ = os.RemoveAll(dir)
	}, nil
}
